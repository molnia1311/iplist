package main

import (
	"log/slog"
	"testing"
	"time"
)

func TestLoadConfig(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		env     map[string]string
		want    config
		wantErr bool
	}{
		{
			name: "defaults",
			want: config{
				httpAddr: ":8080", metricsAddr: ":9090", logLevel: slog.LevelInfo,
				shutdownTimeout: 10 * time.Second, refreshInterval: time.Hour, fetchTimeout: 30 * time.Second,
			},
		},
		{
			name: "overrides",
			env: map[string]string{
				"HTTP_ADDR": ":9000", "METRICS_ADDR": ":9001", "LOG_LEVEL": "WARN", "SHUTDOWN_TIMEOUT": "3s",
				"REFRESH_INTERVAL": "90s", "FETCH_TIMEOUT": "5s",
			},
			want: config{
				httpAddr: ":9000", metricsAddr: ":9001", logLevel: slog.LevelWarn,
				shutdownTimeout: 3 * time.Second, refreshInterval: 90 * time.Second, fetchTimeout: 5 * time.Second,
			},
		},
		{name: "unknown log level", env: map[string]string{"LOG_LEVEL": "verbose"}, wantErr: true},
		{name: "negative shutdown timeout", env: map[string]string{"SHUTDOWN_TIMEOUT": "-1s"}, wantErr: true},
		{name: "shutdown timeout is not a duration", env: map[string]string{"SHUTDOWN_TIMEOUT": "soon"}, wantErr: true},
		{name: "zero refresh interval", env: map[string]string{"REFRESH_INTERVAL": "0"}, wantErr: true},
		{name: "fetch timeout is not a duration", env: map[string]string{"FETCH_TIMEOUT": "later"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := loadConfig(func(key string) string { return tt.env[key] })
			if tt.wantErr {
				if err == nil {
					t.Fatalf("loadConfig succeeded with %+v, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("loadConfig: %v", err)
			}
			if got != tt.want {
				t.Errorf("loadConfig returned %+v, want %+v", got, tt.want)
			}
		})
	}
}
