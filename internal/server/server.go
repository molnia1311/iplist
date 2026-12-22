// Package server serves the HTTP routes of the service and shuts down cleanly.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

// Options configures a Server. Logger and Registry come from the telemetry
// package.
type Options struct {
	Logger   *slog.Logger
	Registry *prometheus.Registry
	// HandlerTimeout bounds each request. A handler ends at the deadline only
	// if it watches r.Context().
	HandlerTimeout time.Duration
	// ShutdownTimeout bounds the drain of in-flight requests on shutdown.
	ShutdownTimeout time.Duration
}

// Server runs two listeners: the app routes, and metrics on their own port.
type Server struct {
	app         *http.Server
	metricsHTTP *http.Server
	metrics     *metrics
	opts        Options
}

// New builds the server around the routes.
func New(opts Options) *Server {
	m := newMetrics(opts.Registry)
	app := withRoute(routes())
	app = timeout(opts.HandlerTimeout, app)
	app = observe(opts.Logger, m, app)
	app = otelhttp.NewHandler(app, "http.server")
	metricsMux := http.NewServeMux()
	metricsMux.Handle("GET /metrics", promhttp.HandlerFor(opts.Registry, promhttp.HandlerOpts{}))
	return &Server{
		metrics: m,
		app: &http.Server{
			Handler:           app,
			ReadHeaderTimeout: 5 * time.Second,
			IdleTimeout:       65 * time.Second,
		},
		metricsHTTP: &http.Server{
			Handler:           metricsMux,
			ReadHeaderTimeout: 5 * time.Second,
		},
		opts: opts,
	}
}

// Handler serves the app routes. It is what the http listener serves, and what
// tests call.
func (s *Server) Handler() http.Handler { return s.app.Handler }

// Run serves on the two listeners until ctx is done, then drains in-flight
// requests for at most ShutdownTimeout.
func (s *Server) Run(ctx context.Context, httpAddr, metricsAddr string) error {
	appListener, err := net.Listen("tcp", httpAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", httpAddr, err)
	}
	metricsListener, err := net.Listen("tcp", metricsAddr)
	if err != nil {
		_ = appListener.Close()
		return fmt.Errorf("listen on %s: %w", metricsAddr, err)
	}
	serveErr := make(chan error, 2)
	go func() { serveErr <- s.app.Serve(appListener) }()
	go func() { serveErr <- s.metricsHTTP.Serve(metricsListener) }()
	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return errors.Join(fmt.Errorf("serve: %w", err), s.Close())
	case <-ctx.Done():
		return s.Close()
	}
}

// Close stops both listeners and waits for in-flight requests, for at most
// ShutdownTimeout.
func (s *Server) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), s.opts.ShutdownTimeout)
	defer cancel()
	return errors.Join(s.app.Shutdown(ctx), s.metricsHTTP.Shutdown(ctx))
}

// routes holds the service's routes. Replace /hello with the real ones; keep
// the health endpoints, the probes in manifests/ use them.
func routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeText(w, "ok\n")
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		writeText(w, "ready\n")
	})
	mux.HandleFunc("GET /hello", hello)
	return mux
}

func hello(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		http.Error(w, "name must not be blank", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(greeting{Message: "hello, " + name + "!"})
}

type greeting struct {
	Message string `json:"message"`
}

// writeText sends a plain-text body. The content type and nosniff stop a
// browser from treating request data that reached the body as markup.
func writeText(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.WriteString(w, body)
}
