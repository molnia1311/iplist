package telemetry

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"go.opentelemetry.io/otel"
)

func TestNewLoggerWritesLogfmtToStdout(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("create a pipe: %v", err)
	}
	stdout := os.Stdout
	os.Stdout = writer
	t.Cleanup(func() { os.Stdout = stdout })

	logger := NewLogger(slog.LevelWarn)
	logger.Info("below the level")
	logger.Warn("written", slog.String("key", "value"))
	if err := writer.Close(); err != nil {
		t.Fatalf("close the pipe: %v", err)
	}
	out, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read stdout: %v", err)
	}

	if got := string(out); !strings.HasSuffix(got, "level=WARN msg=written key=value\n") || strings.Contains(got, "below the level") {
		t.Errorf("logger wrote %q, want one logfmt line", got)
	}
}

func TestNewRegistryCollectsRuntimeAndProcessMetrics(t *testing.T) {
	t.Parallel()
	n := testutil.CollectAndCount(NewRegistry())
	if n < 2 {
		t.Errorf("registry exposes %d collectors, want the Go runtime and process collectors at least", n)
	}
}

func TestSetupTracingIsOffWithoutACollector(t *testing.T) {
	for _, name := range []string{"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"} {
		t.Setenv(name, "")
	}
	shutdown, err := SetupTracing(context.Background())
	if err != nil {
		t.Fatalf("SetupTracing: %v", err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Errorf("shutdown with tracing off: %v", err)
	}
}

func TestSetupTracingExportsSpansToTheCollector(t *testing.T) {
	var received atomic.Int64
	// A loopback listener, not httptest.NewTestServer: the exporter is not a
	// client of this test and cannot reach the in-memory network.
	collector := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		received.Add(1)
	}))
	collector.Start()
	t.Cleanup(collector.Close)
	// The signal-specific variable wins over the base one, and the ambient
	// sampler may drop every span; a test controls both.
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", collector.URL)
	t.Setenv("OTEL_SERVICE_NAME", "telemetry-test")
	t.Setenv("OTEL_TRACES_SAMPLER", "always_on")
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) { t.Errorf("exporter: %v", err) }))

	shutdown, err := SetupTracing(context.Background())
	if err != nil {
		t.Fatalf("SetupTracing: %v", err)
	}
	_, span := otel.Tracer("test").Start(context.Background(), "work")
	span.End()
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if got := received.Load(); got == 0 {
		t.Fatal("the collector received no spans")
	}
}
