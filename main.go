// Command iplist is an HTTP service skeleton: logfmt logs, traces,
// metrics, health endpoints and a graceful shutdown.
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

	"git.stellar.study/stellar-study/iplist/internal/server"
	"git.stellar.study/stellar-study/iplist/internal/telemetry"
)

type config struct {
	httpAddr        string
	metricsAddr     string
	logLevel        slog.Level
	shutdownTimeout time.Duration
}

// loadConfig reads the environment, with defaults that suit local runs.
func loadConfig(getenv func(string) string) (config, error) {
	cfg := config{
		httpAddr:        ":8080",
		metricsAddr:     ":9090",
		logLevel:        slog.LevelInfo,
		shutdownTimeout: 10 * time.Second,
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
	if value := getenv("SHUTDOWN_TIMEOUT"); value != "" {
		parsed, err := time.ParseDuration(value)
		if err != nil || parsed <= 0 {
			return cfg, fmt.Errorf("SHUTDOWN_TIMEOUT %q: want a positive duration such as 10s", value)
		}
		cfg.shutdownTimeout = parsed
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
	})
	err = errors.Join(svc.Run(ctx, cfg.httpAddr, cfg.metricsAddr), stopTracing(context.WithoutCancel(ctx)))
	if err != nil {
		logger.Error("service stopped with an error", slog.Any("error", err))
	}
	return err
}
