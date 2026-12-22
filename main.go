// Command iplist serves line-delimited IPv4 allowlists over HTTP, refreshed
// from their sources: logfmt logs, traces, metrics, health endpoints and a
// graceful shutdown.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"git.stellar.study/stellar-study/iplist/internal/azure"
	"git.stellar.study/stellar-study/iplist/internal/github"
	"git.stellar.study/stellar-study/iplist/internal/m365"
	"git.stellar.study/stellar-study/iplist/internal/server"
	"git.stellar.study/stellar-study/iplist/internal/telemetry"
)

type config struct {
	httpAddr        string
	metricsAddr     string
	logLevel        slog.Level
	shutdownTimeout time.Duration
	refreshInterval time.Duration
	fetchTimeout    time.Duration
}

// loadConfig reads the environment, with defaults that suit local runs.
func loadConfig(getenv func(string) string) (config, error) {
	cfg := config{
		httpAddr:        ":8080",
		metricsAddr:     ":9090",
		logLevel:        slog.LevelInfo,
		shutdownTimeout: 10 * time.Second,
		refreshInterval: time.Hour,
		fetchTimeout:    30 * time.Second,
	}
	for name, dst := range map[string]*string{"HTTP_ADDR": &cfg.httpAddr, "METRICS_ADDR": &cfg.metricsAddr} {
		if value := getenv(name); value != "" {
			*dst = value
		}
	}
	switch strings.ToLower(getenv("LOG_LEVEL")) {
	case "", "info":
	case "debug":
		cfg.logLevel = slog.LevelDebug
	case "warn":
		cfg.logLevel = slog.LevelWarn
	case "error":
		cfg.logLevel = slog.LevelError
	default:
		return cfg, fmt.Errorf("LOG_LEVEL %q: want debug, info, warn or error", getenv("LOG_LEVEL"))
	}
	for _, setting := range []struct {
		name    string
		dst     *time.Duration
		example string
	}{
		{"SHUTDOWN_TIMEOUT", &cfg.shutdownTimeout, "10s"},
		{"REFRESH_INTERVAL", &cfg.refreshInterval, "1h"},
		{"FETCH_TIMEOUT", &cfg.fetchTimeout, "30s"},
	} {
		value := getenv(setting.name)
		if value == "" {
			continue
		}
		parsed, err := time.ParseDuration(value)
		if err != nil || parsed <= 0 {
			return cfg, fmt.Errorf("%s %q: want a positive duration such as %s", setting.name, value, setting.example)
		}
		*setting.dst = parsed
	}
	return cfg, nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Getenv)
	stop()
	if err != nil {
		slog.Error(err.Error())
		os.Exit(1)
	}
}

func run(ctx context.Context, getenv func(string) string) error {
	cfg, err := loadConfig(getenv)
	if err != nil {
		return err
	}
	logger := telemetry.NewLogger(cfg.logLevel)
	stopTracing, err := telemetry.SetupTracing(ctx)
	if err != nil {
		return err
	}
	svc := server.New(server.Options{
		Logger:          logger,
		Registry:        telemetry.NewRegistry(),
		HandlerTimeout:  10 * time.Second,
		ShutdownTimeout: cfg.shutdownTimeout,
		Sources: []server.Source{
			azure.NewSource(cfg.fetchTimeout),
			github.NewSource(cfg.fetchTimeout),
			m365.NewSource(cfg.fetchTimeout),
		},
		RefreshInterval: cfg.refreshInterval,
	})
	err = errors.Join(svc.Run(ctx, cfg.httpAddr, cfg.metricsAddr), stopTracing(context.WithoutCancel(ctx)))
	if err != nil {
		logger.Error("service stopped with an error", slog.Any("error", err))
	}
	return err
}
