package server

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

// fakeSource is a Source that returns what it was given and counts its
// fetches. While block is open, a fetch waits on it.
type fakeSource struct {
	name    string
	lists   []string
	fetched map[string][]string
	err     error
	block   chan struct{}
	calls   atomic.Int64
}

func (f *fakeSource) Name() string    { return f.name }
func (f *fakeSource) Lists() []string { return f.lists }

func (f *fakeSource) Fetch(context.Context) (map[string][]string, error) {
	f.calls.Add(1)
	if f.block != nil {
		<-f.block
	}
	if f.err != nil {
		return nil, f.err
	}
	return f.fetched, nil
}

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)) }

// oneOfEachSource is a source of each kind, in the order main wires them.
func oneOfEachSource() []Source {
	return []Source{
		&fakeSource{name: "azure", fetched: map[string][]string{
			"AzureBotService": {"13.107.42.0/24"},
			"MicrosoftTeams":  {"52.113.74.0/24"},
		}},
		&fakeSource{name: "github", lists: []string{"github"}, fetched: map[string][]string{
			"github": {"1.2.3.4/32", "5.6.7.0/24"},
		}},
		&fakeSource{name: "m365", lists: []string{"common", "exchange", "microsoftteams", "sharepoint"}, fetched: map[string][]string{
			"microsoftteams": {"52.112.0.0/14", "52.122.0.0/15"},
		}},
	}
}

// serve answers what the app routes answer to a request.
func serve(svc *Server, method, target string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	svc.Handler().ServeHTTP(recorder, httptest.NewRequest(method, target, nil))
	return recorder
}

// scrape returns what the metrics port answers.
func scrape(svc *Server) string {
	recorder := httptest.NewRecorder()
	svc.metricsHTTP.Handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	return recorder.Body.String()
}

func TestRefreshServesTheLists(t *testing.T) {
	t.Parallel()
	svc, _ := newTestServer(t, quietLogger(), oneOfEachSource()...)
	svc.refreshAll(context.Background())

	tests := []struct {
		target   string
		wantCode int
		wantBody string
	}{
		{target: "/github", wantCode: http.StatusOK, wantBody: "1.2.3.4/32\n5.6.7.0/24\n"},
		// A tag is found whatever its case.
		{target: "/azure/AzureBotService", wantCode: http.StatusOK, wantBody: "13.107.42.0/24\n"},
		{target: "/azure/azurebotservice", wantCode: http.StatusOK, wantBody: "13.107.42.0/24\n"},
		{target: "/azure/azureBotService", wantCode: http.StatusOK, wantBody: "13.107.42.0/24\n"},
		{target: "/azure/MicrosoftTeams", wantCode: http.StatusOK, wantBody: "52.113.74.0/24\n"},
		{target: "/m365/microsoftteams", wantCode: http.StatusOK, wantBody: "52.112.0.0/14\n52.122.0.0/15\n"},
		{target: "/m365/MicrosoftTeams", wantCode: http.StatusOK, wantBody: "52.112.0.0/14\n52.122.0.0/15\n"},
		// A service area the source did not return was never fetched.
		{target: "/m365/exchange", wantCode: http.StatusServiceUnavailable, wantBody: "allowlist not yet available\n"},
		// A tag that is not one, or a path under one, answers 404.
		{target: "/azure/NoSuchTag", wantCode: http.StatusNotFound, wantBody: "404 page not found\n"},
		{target: "/azure/AzureBotService/extra", wantCode: http.StatusNotFound, wantBody: "404 page not found\n"},
		{target: "/azure", wantCode: http.StatusNotFound, wantBody: "404 page not found\n"},
	}
	for _, tt := range tests {
		t.Run(tt.target, func(t *testing.T) {
			t.Parallel()
			got := serve(svc, http.MethodGet, tt.target)
			if got.Code != tt.wantCode || got.Body.String() != tt.wantBody {
				t.Errorf("got %d %q, want %d %q", got.Code, got.Body.String(), tt.wantCode, tt.wantBody)
			}
		})
	}

	// The index lists every list there is a path for.
	want := "iplist allowlist server\n\nendpoints:\n" +
		"  GET /azure/azurebotservice\n" +
		"  GET /azure/microsoftteams\n" +
		"  GET /github\n" +
		"  GET /healthz\n" +
		"  GET /m365/common\n" +
		"  GET /m365/exchange\n" +
		"  GET /m365/microsoftteams\n" +
		"  GET /m365/sharepoint\n" +
		"  GET /readyz\n"
	if got := serve(svc, http.MethodGet, "/"); got.Code != http.StatusOK || got.Body.String() != want {
		t.Errorf("GET / answered %d %q, want 200 %q", got.Code, got.Body.String(), want)
	}
}

func TestAFailedFetchKeepsTheLastGoodList(t *testing.T) {
	t.Parallel()
	github := &fakeSource{name: "github", lists: []string{"github"}, fetched: map[string][]string{"github": {"1.2.3.4/32"}}}
	m365 := &fakeSource{name: "m365", lists: []string{"microsoftteams", "exchange"}, fetched: map[string][]string{"microsoftteams": {"52.112.0.0/14"}}}
	svc, _ := newTestServer(t, quietLogger(), github, m365)
	svc.refreshAll(context.Background())

	github.err = errors.New("upstream is down")
	m365.err = errors.New("too many requests")
	svc.refreshAll(context.Background())

	for target, want := range map[string]struct {
		code int
		body string
	}{
		"/github":              {http.StatusOK, "1.2.3.4/32\n"},
		"/m365/microsoftteams": {http.StatusOK, "52.112.0.0/14\n"},
		"/m365/exchange":       {http.StatusServiceUnavailable, "allowlist unavailable: too many requests\n"},
	} {
		if got := serve(svc, http.MethodGet, target); got.Code != want.code || got.Body.String() != want.body {
			t.Errorf("GET %s answered %d %q, want %d %q", target, got.Code, got.Body.String(), want.code, want.body)
		}
	}
	for _, tt := range []struct{ key, status string }{
		{"github:github", "success"}, {"github:github", "failure"},
		{"m365:microsoftteams", "success"}, {"m365:microsoftteams", "failure"}, {"m365:exchange", "failure"},
	} {
		if got := testutil.ToFloat64(svc.listMetrics.fetches.WithLabelValues(tt.key, tt.status)); got != 1 {
			t.Errorf("iplist_fetch_total{list=%q,status=%q} is %v, want 1", tt.key, tt.status, got)
		}
	}
}

func TestRefreshesAtTheIntervalUntilCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fakeSource{name: "github", lists: []string{"github"}, fetched: map[string][]string{"github": {"1.2.3.4/32"}}}
		svc, _ := newTestServer(t, quietLogger(), src)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			svc.refresh(ctx)
		}()

		synctest.Wait() // returns once the first fetch is over
		if got := src.calls.Load(); got != 1 {
			t.Errorf("the source was fetched %d times, want 1", got)
		}
		if got := serve(svc, http.MethodGet, "/readyz"); got.Code != http.StatusOK {
			t.Errorf("GET /readyz answered %d after the first fetch, want 200", got.Code)
		}

		// The clock moves only while every goroutine in the bubble is blocked,
		// so the test waits on a timer too. Then it waits for the tick to be
		// handled: nothing says which of the two timers is served first.
		<-time.After(svc.opts.RefreshInterval)
		synctest.Wait()
		if got := src.calls.Load(); got != 2 {
			t.Errorf("the source was fetched %d times after an interval, want 2", got)
		}

		cancel()
		<-done
		if got := src.calls.Load(); got != 2 {
			t.Errorf("the source was fetched %d times after cancel, want it to stay at 2", got)
		}
	})
}

func TestAListIsServedWhileAFetchIsInProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fakeSource{
			name: "github", lists: []string{"github"},
			fetched: map[string][]string{"github": {"1.2.3.4/32"}},
			block:   make(chan struct{}),
		}
		svc, _ := newTestServer(t, quietLogger(), src)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go svc.refresh(ctx)
		synctest.Wait() // the first fetch is in progress, waiting on block

		// The request is answered now: serving does not wait for the fetch.
		if got := serve(svc, http.MethodGet, "/github"); got.Code != http.StatusServiceUnavailable {
			t.Errorf("GET /github answered %d during a fetch, want 503", got.Code)
		}

		close(src.block)
		synctest.Wait() // the fetch is over
		if got := serve(svc, http.MethodGet, "/github"); got.Code != http.StatusOK || got.Body.String() != "1.2.3.4/32\n" {
			t.Errorf("GET /github answered %d %q after the fetch, want 200 with the list", got.Code, got.Body.String())
		}
	})
}

func TestStalenessCountsFromTheLastSuccessfulFetch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fakeSource{name: "github", lists: []string{"github"}, fetched: map[string][]string{"github": {"1.2.3.4/32"}}}
		svc, _ := newTestServer(t, quietLogger(), src)
		svc.refreshAll(context.Background())
		<-time.After(30 * time.Second)

		src.err = errors.New("upstream is down")
		svc.refreshAll(context.Background())
		<-time.After(30 * time.Second)

		body := scrape(svc)
		for _, want := range []string{
			`# HELP iplist_staleness_seconds Seconds since the last successful fetch for each allowlist.`,
			`# TYPE iplist_staleness_seconds gauge`,
			`iplist_staleness_seconds{list="github:github"} 60`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("/metrics lacks %q:\n%s", want, body)
			}
		}
	})
}

func TestMetricsPortReportsEachAllowlist(t *testing.T) {
	t.Parallel()
	svc, _ := newTestServer(t, quietLogger(), oneOfEachSource()...)
	before := time.Now().Unix()
	svc.refreshAll(context.Background())
	after := time.Now().Unix()

	body := scrape(svc)
	for _, want := range []string{
		`# TYPE iplist_prefixes_total gauge`,
		`iplist_prefixes_total{list="github:github"} 2`,
		`iplist_prefixes_total{list="azure:azurebotservice"} 1`,
		`iplist_prefixes_total{list="m365:microsoftteams"} 2`,
		`# TYPE iplist_fetch_total counter`,
		`iplist_fetch_total{list="m365:microsoftteams",status="success"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/metrics lacks %q", want)
		}
	}

	// last success is a Unix timestamp, set by the fetch.
	prefix := `iplist_last_success_timestamp{list="azure:microsoftteams"} `
	stamp, err := strconv.ParseFloat(strings.TrimSpace(nextLine(body, prefix)), 64)
	if err != nil || int64(stamp) < before || int64(stamp) > after {
		t.Errorf("iplist_last_success_timestamp is %v (%v), want one set between %d and %d:\n%s", stamp, err, before, after, body)
	}
}

// nextLine returns what follows prefix on the line it starts, or "".
func nextLine(body, prefix string) string {
	_, rest, found := strings.Cut(body, prefix)
	if !found {
		return ""
	}
	line, _, _ := strings.Cut(rest, "\n")
	return line
}
