package server

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"go.opentelemetry.io/otel/trace"
)

type metrics struct {
	requests *prometheus.CounterVec
	duration *prometheus.HistogramVec
	inFlight prometheus.Gauge
}

func newMetrics(reg prometheus.Registerer) *metrics {
	factory := promauto.With(reg)
	return &metrics{
		requests: factory.NewCounterVec(prometheus.CounterOpts{
			Name: "http_requests_total",
			Help: "Requests served, by method, route and status code.",
		}, []string{"method", "route", "code"}),
		duration: factory.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "http_request_duration_seconds",
			Help:    "Request duration, by method and route.",
			Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
		}, []string{"method", "route"}),
		inFlight: factory.NewGauge(prometheus.GaugeOpts{
			Name: "http_requests_in_flight",
			Help: "Requests currently being served.",
		}),
	}
}

// withRoute records on the response writer the route the mux matched, without
// the method the pattern starts with. The mux sets it on the request it
// serves, which the outer handlers do not see.
func withRoute(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r)
		if recorder, ok := w.(*statusWriter); ok {
			recorder.route = strings.TrimSpace(strings.TrimPrefix(r.Pattern, r.Method))
		}
	})
}

// observe logs each request and records its metrics. It wraps the handler, so
// the route is the pattern the mux matched, not the client's path.
func observe(logger *slog.Logger, m *metrics, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		m.inFlight.Inc()
		defer m.inFlight.Dec()

		recorder := &statusWriter{ResponseWriter: w, code: http.StatusOK}
		next.ServeHTTP(recorder, r)

		elapsed := time.Since(start)
		code := strconv.Itoa(recorder.code)
		m.requests.WithLabelValues(r.Method, recorder.route, code).Inc()
		m.duration.WithLabelValues(r.Method, recorder.route).Observe(elapsed.Seconds())

		attrs := []slog.Attr{
			slog.String("method", r.Method),
			slog.String("route", recorder.route),
			slog.String("code", code),
			slog.Duration("duration", elapsed),
		}
		if traceID := trace.SpanContextFromContext(r.Context()).TraceID(); traceID.IsValid() {
			attrs = append(attrs, slog.String("trace_id", traceID.String()))
		}
		logger.LogAttrs(r.Context(), slog.LevelInfo, "request", attrs...)
	})
}

// timeout cancels the request context after d and answers 503 when the
// deadline ends the request.
func timeout(d time.Duration, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), d)
		defer cancel()
		recorder, ok := w.(*statusWriter)
		if !ok {
			recorder = &statusWriter{ResponseWriter: w, code: http.StatusOK}
		}
		next.ServeHTTP(recorder, r.WithContext(ctx))
		if ctx.Err() == context.DeadlineExceeded && !recorder.written {
			http.Error(recorder, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
		}
	})
}

// statusWriter records the status code and the route of a request. Every layer
// of the handler shares the one that observe creates.
type statusWriter struct {
	http.ResponseWriter
	code    int
	route   string
	written bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.written {
		w.code = code
		w.written = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	w.written = true
	return w.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
