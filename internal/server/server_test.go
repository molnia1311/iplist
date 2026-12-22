package server

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"git.stellar.study/stellar-study/iplist/internal/telemetry"
)

func newTestServer(t *testing.T, logger *slog.Logger, sources ...Source) (*Server, *prometheus.Registry) {
	t.Helper()
	registry := telemetry.NewRegistry()
	return New(Options{
		Logger:          logger,
		Registry:        registry,
		HandlerTimeout:  time.Second,
		ShutdownTimeout: time.Second,
		Sources:         sources,
		RefreshInterval: time.Hour,
	}), registry
}

func TestRoutes(t *testing.T) {
	t.Parallel()
	svc, _ := newTestServer(t, quietLogger(),
		&fakeSource{name: "github", lists: []string{"github"}, fetched: map[string][]string{"github": {"1.2.3.4/32"}}})
	tests := []struct {
		method, target string
		wantCode       int
		wantBody       string
	}{
		{method: http.MethodGet, target: "/healthz", wantCode: http.StatusOK, wantBody: "ok\n"},
		// Nothing was fetched yet: a list that is known answers 503, and a tag 404.
		{
			method: http.MethodGet, target: "/github",
			wantCode: http.StatusServiceUnavailable, wantBody: "allowlist not yet available\n",
		},
		{
			method: http.MethodGet, target: "/readyz",
			wantCode: http.StatusServiceUnavailable, wantBody: "allowlists are being fetched\n",
		},
		{method: http.MethodGet, target: "/azure/AzureBotService", wantCode: http.StatusNotFound, wantBody: "404 page not found\n"},
		{method: http.MethodPost, target: "/github", wantCode: http.StatusMethodNotAllowed, wantBody: "Method Not Allowed\n"},
		// Metrics are on their own port, not among the routes.
		{method: http.MethodGet, target: "/metrics", wantCode: http.StatusNotFound, wantBody: "404 page not found\n"},
		// A path nobody serves answers 404.
		{method: http.MethodGet, target: "/nowhere", wantCode: http.StatusNotFound, wantBody: "404 page not found\n"},
		// Every route is a GET route, so the mux itself answers another method.
		{method: http.MethodPost, target: "/nowhere", wantCode: http.StatusMethodNotAllowed, wantBody: "Method Not Allowed\n"},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.target, func(t *testing.T) {
			t.Parallel()
			got := serve(svc, tt.method, tt.target)
			if got.Code != tt.wantCode || got.Body.String() != tt.wantBody {
				t.Errorf("got %d %q, want %d %q", got.Code, got.Body.String(), tt.wantCode, tt.wantBody)
			}
		})
	}
}

func TestObserveRecordsMetricsAndLogsTheRequest(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	svc, registry := newTestServer(t, slog.New(slog.NewTextHandler(&logs, nil)))

	serve(svc, http.MethodGet, "/azure/AzureBotService")

	// The route is the pattern the mux matched, so all the tags of a source
	// share one series instead of adding one per tag.
	if requests := testutil.ToFloat64(svc.metrics.requests.WithLabelValues("GET", "/azure/{tag}", "404")); requests != 1 {
		t.Errorf("http_requests_total is %v, want 1", requests)
	}
	if n := testutil.CollectAndCount(registry, "http_request_duration_seconds"); n == 0 {
		t.Error("http_request_duration_seconds was not recorded")
	}
	for _, want := range []string{`msg=request`, `method=GET`, `route=/azure/{tag}`, `code=404`} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("request log lacks %q: %s", want, logs.String())
		}
	}
}

func TestMetricsPortServesOnlyMetrics(t *testing.T) {
	t.Parallel()
	svc, _ := newTestServer(t, quietLogger())

	metrics := httptest.NewRecorder()
	svc.metricsHTTP.Handler.ServeHTTP(metrics, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	other := httptest.NewRecorder()
	svc.metricsHTTP.Handler.ServeHTTP(other, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	if metrics.Code != http.StatusOK || !strings.Contains(metrics.Body.String(), "go_goroutines") {
		t.Errorf("GET /metrics on the metrics port answered %d, want 200 with the Go collector", metrics.Code)
	}
	if other.Code != http.StatusNotFound {
		t.Errorf("GET /healthz on the metrics port answered %d, want 404: the port serves metrics only", other.Code)
	}
}

func TestTimeoutAnswers503AtTheDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		handler := timeout(2*time.Second, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))
		recorder := httptest.NewRecorder()
		start := time.Now()

		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))

		if elapsed := time.Since(start); elapsed != 2*time.Second {
			t.Errorf("the request ended after %v, want it to end at the 2s deadline", elapsed)
		}
		if recorder.Code != http.StatusServiceUnavailable {
			t.Errorf("got status %d, want 503", recorder.Code)
		}
	})
}

func TestCloseGivesUpDrainingAtTheShutdownTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hanging := httptest.NewTestServer(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))
		idle := httptest.NewTestServer(t, http.NotFoundHandler())
		svc := &Server{
			app:         hanging.Config,
			metricsHTTP: idle.Config,
			opts:        Options{ShutdownTimeout: 5 * time.Second},
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			response, err := hanging.Client().Get(hanging.URL)
			if err == nil {
				_ = response.Body.Close()
			}
		}()
		synctest.Wait()
		start := time.Now()

		err := svc.Close()

		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Close returned %v, want it to stop at the deadline with %v", err, context.DeadlineExceeded)
		}
		if elapsed := time.Since(start); elapsed != 5*time.Second {
			t.Errorf("Close took %v, want the 5s shutdown timeout", elapsed)
		}
		hanging.CloseClientConnections()
		<-done
		idle.Close()
		hanging.Close()
	})
}
