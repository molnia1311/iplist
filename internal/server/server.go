// Package server serves the allowlists over HTTP, keeps them fresh, and shuts
// down cleanly.
package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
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
	// Sources are fetched all at once whenever the allowlists are refreshed.
	Sources []Source
	// RefreshInterval is how often the sources are fetched. The first fetch
	// starts with Run.
	RefreshInterval time.Duration
}

// Server runs two listeners: the allowlist routes, and metrics on their own
// port.
type Server struct {
	app         *http.Server
	metricsHTTP *http.Server
	metrics     *metrics
	listMetrics *listMetrics
	lists       *store
	opts        Options
	// ready is set once every source has been fetched, successfully or not.
	// Until then /readyz answers 503. A source that is down at startup does
	// not keep the service unready: its lists answer 503, and the next
	// refresh fetches it again.
	ready atomic.Bool
}

// New builds the server around the routes.
func New(opts Options) *Server {
	s := &Server{lists: newStore(opts.Sources), opts: opts}
	s.metrics = newMetrics(opts.Registry)
	s.listMetrics = newListMetrics(opts.Registry, s.lists)
	app := withRoute(s.routes())
	app = timeout(opts.HandlerTimeout, app)
	app = observe(opts.Logger, s.metrics, app)
	app = otelhttp.NewHandler(app, "http.server")
	metricsMux := http.NewServeMux()
	metricsMux.Handle("GET /metrics", promhttp.HandlerFor(opts.Registry, promhttp.HandlerOpts{}))
	s.app = &http.Server{
		Handler:           app,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       65 * time.Second,
	}
	s.metricsHTTP = &http.Server{
		Handler:           metricsMux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	return s
}

// Handler serves the allowlist routes. It is what the http listener serves,
// and what tests call.
func (s *Server) Handler() http.Handler { return s.app.Handler }

// Run starts refreshing the allowlists, serves on the two listeners until ctx
// is done, then drains in-flight requests for at most ShutdownTimeout. A fetch
// in flight ends with ctx.
func (s *Server) Run(ctx context.Context, httpAddr, metricsAddr string) error {
	go s.refresh(ctx)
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

// routes holds the allowlist routes. Keep the health endpoints: the probes in
// manifests/ call them.
func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeText(w, "ok\n")
	})
	mux.HandleFunc("GET /readyz", s.handleReady)
	mux.HandleFunc("GET /github", func(w http.ResponseWriter, r *http.Request) {
		s.serveList(w, r, listKey("github", "github"))
	})
	mux.HandleFunc("GET /azure/{tag}", func(w http.ResponseWriter, r *http.Request) {
		s.serveList(w, r, listKey("azure", r.PathValue("tag")))
	})
	mux.HandleFunc("GET /m365/{area}", func(w http.ResponseWriter, r *http.Request) {
		s.serveList(w, r, listKey("m365", r.PathValue("area")))
	})
	// Catches every other path, so that one nobody serves answers 404.
	mux.HandleFunc("GET /", s.handleIndex)
	return mux
}

// writeText sends a plain-text body. The content type and nosniff stop a
// browser from treating request data that reached the body as markup.
func writeText(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.WriteString(w, body)
}
