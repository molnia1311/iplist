package server

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// listMetrics are the metrics about the allowlists, one series per list.
type listMetrics struct {
	// prefixes is how many prefixes each allowlist holds.
	prefixes *prometheus.GaugeVec
	// fetches counts the fetches of each allowlist by outcome.
	fetches *prometheus.CounterVec
	// lastSuccess is when each allowlist was last fetched successfully, as a
	// Unix timestamp.
	lastSuccess *prometheus.GaugeVec
}

// newListMetrics registers the allowlist metrics on reg.
func newListMetrics(reg prometheus.Registerer, lists *store) *listMetrics {
	factory := promauto.With(reg)
	reg.MustRegister(staleness{lists: lists})
	return &listMetrics{
		prefixes: factory.NewGaugeVec(prometheus.GaugeOpts{
			Name: "iplist_prefixes_total",
			Help: "Number of IPv4 prefixes cached for each allowlist.",
		}, []string{"list"}),
		fetches: factory.NewCounterVec(prometheus.CounterOpts{
			Name: "iplist_fetch_total",
			Help: "Total number of fetch attempts per allowlist and outcome.",
		}, []string{"list", "status"}),
		lastSuccess: factory.NewGaugeVec(prometheus.GaugeOpts{
			Name: "iplist_last_success_timestamp",
			Help: "Unix timestamp of the last successful fetch for each allowlist.",
		}, []string{"list"}),
	}
}

var stalenessDesc = prometheus.NewDesc(
	"iplist_staleness_seconds",
	"Seconds since the last successful fetch for each allowlist.",
	[]string{"list"}, nil,
)

// staleness reports how long ago each allowlist was last fetched
// successfully. It is a collector, so that the value is computed at each
// scrape instead of being kept up to date in between.
type staleness struct {
	lists *store
}

func (s staleness) Describe(ch chan<- *prometheus.Desc) { ch <- stalenessDesc }

func (s staleness) Collect(ch chan<- prometheus.Metric) {
	for key, age := range s.lists.ages(time.Now()) {
		ch <- prometheus.MustNewConstMetric(stalenessDesc, prometheus.GaugeValue, age.Seconds(), key)
	}
}

// refresh fetches every source, first at once and then every
// RefreshInterval, until ctx is done. Run starts it in a goroutine.
func (s *Server) refresh(ctx context.Context) {
	s.refreshAll(ctx)
	s.ready.Store(true)
	ticker := time.NewTicker(s.opts.RefreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.refreshAll(ctx)
		}
	}
}

// refreshAll fetches every source at once, and returns once they all finished.
func (s *Server) refreshAll(ctx context.Context) {
	var wg sync.WaitGroup
	for _, src := range s.opts.Sources {
		wg.Go(func() {
			s.refreshOne(ctx, src)
		})
	}
	wg.Wait()
}

// refreshOne fetches one source and keeps what it returned. A failed fetch
// leaves the allowlists as they were, and is counted against each of them.
func (s *Server) refreshOne(ctx context.Context, src Source) {
	fetched, err := src.Fetch(ctx)
	if err != nil {
		s.opts.Logger.Warn("fetch failed", slog.String("source", src.Name()), slog.Any("error", err))
		for _, key := range s.lists.failed(src.Name(), err) {
			s.listMetrics.fetches.WithLabelValues(key, "failure").Inc()
		}
		return
	}
	now := time.Now()
	var total int
	for _, list := range s.lists.replace(src.Name(), fetched, now) {
		s.listMetrics.fetches.WithLabelValues(list.key, "success").Inc()
		s.listMetrics.prefixes.WithLabelValues(list.key).Set(float64(list.prefixes))
		s.listMetrics.lastSuccess.WithLabelValues(list.key).Set(float64(now.Unix()))
		total += list.prefixes
	}
	s.opts.Logger.Info("refreshed",
		slog.String("source", src.Name()),
		slog.Int("lists", len(fetched)),
		slog.Int("prefixes", total),
	)
}
