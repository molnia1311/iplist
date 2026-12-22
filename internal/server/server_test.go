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

func newTestServer(t *testing.T, logger *slog.Logger) (*Server, *prometheus.Registry) {
	t.Helper()
	registry := telemetry.NewRegistry()
	return New(Options{
		Logger:          logger,
		Registry:        registry,
		HandlerTimeout:  time.Second,
		ShutdownTimeout: time.Second,
	}), registry
}

func TestRoutes(t *testing.T) {
	t.Parallel()
	svc, _ := newTestServer(t, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	tests := []struct {
		method, target string
		wantCode       int
		wantBody       string
	}{
		{method: http.MethodGet, target: "/healthz", wantCode: http.StatusOK, wantBody: "ok\n"},
		{method: http.MethodGet, target: "/readyz", wantCode: http.StatusOK, wantBody: "ready\n"},
		{method: http.MethodGet, target: "/hello?name=Go", wantCode: http.StatusOK, wantBody: "{\"message\":\"hello, Go!\"}\n"},
		{method: http.MethodGet, target: "/hello?name=%20%20", wantCode: http.StatusBadRequest, wantBody: "name must not be blank\n"},
		{method: http.MethodPost, target: "/hello", wantCode: http.StatusMethodNotAllowed, wantBody: "Method Not Allowed\n"},
		{method: http.MethodGet, target: "/nowhere", wantCode: http.StatusNotFound, wantBody: "404 page not found\n"},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.target, func(t *testing.T) {
			t.Parallel()
			recorder := httptest.NewRecorder()
			svc.Handler().ServeHTTP(recorder, httptest.NewRequest(tt.method, tt.target, nil))
			if recorder.Code != tt.wantCode || recorder.Body.String() != tt.wantBody {
				t.Errorf("got %d %q, want %d %q", recorder.Code, recorder.Body.String(), tt.wantCode, tt.wantBody)
			}
		})
	}
}

func TestObserveRecordsMetricsAndLogsTheRequest(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	svc, registry := newTestServer(t, slog.New(slog.NewTextHandler(&logs, nil)))

	svc.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/hello?name=Go", nil))

	if requests := testutil.ToFloat64(svc.metrics.requests.WithLabelValues("GET", "/hello", "200")); requests != 1 {
		t.Errorf("http_requests_total is %v, want 1", requests)
	}
	if n := testutil.CollectAndCount(registry, "http_request_duration_seconds"); n == 0 {
		t.Error("http_request_duration_seconds was not recorded")
	}
	for _, want := range []string{`msg=request`, `method=GET`, `route=/hello`, `code=200`} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("request log lacks %q: %s", want, logs.String())
		}
	}
}

func TestMetricsPortServesOnlyMetrics(t *testing.T) {
	t.Parallel()
	svc, _ := newTestServer(t, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))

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
