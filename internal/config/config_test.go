package config

import (
	"log/slog"
	"testing"
)

func envOf(m map[string]string) Lookup {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func TestLoadServer(t *testing.T) {
	tests := []struct {
		name      string
		env       map[string]string
		wantAddr  string
		wantLevel slog.Level
	}{
		{"defaults", nil, ":8080", slog.LevelInfo},
		{"settings are read", map[string]string{
			"SUIRO_HTTP_ADDR": "127.0.0.1:9000",
			"SUIRO_LOG_LEVEL": "debug",
		}, "127.0.0.1:9000", slog.LevelDebug},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := LoadServer(envOf(tt.env))
			if err != nil {
				t.Fatalf("LoadServer: %v", err)
			}
			if got.HTTPAddr != tt.wantAddr || got.LogLevel != tt.wantLevel {
				t.Fatalf("got %+v, want %s and %v", got, tt.wantAddr, tt.wantLevel)
			}
		})
	}
}

func TestLoadGitCollector(t *testing.T) {
	tests := []struct {
		name     string
		env      map[string]string
		wantGRPC string
	}{
		{"blank value falls back to the default", map[string]string{
			"SUIRO_GRPC_ADDR":           "  ",
			"SUIRO_RENDERER_ADDR":       "renderer:9090",
			"SUIRO_GITHUB_APP_ID":       "12345",
			"SUIRO_GITHUB_APP_KEY_FILE": "app-key.pem",
		}, ":9090"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := LoadGitCollector(envOf(tt.env))
			if err != nil {
				t.Fatalf("LoadGitCollector: %v", err)
			}
			if got.GRPCAddr != tt.wantGRPC {
				t.Fatalf("GRPCAddr = %q, want %s", got.GRPCAddr, tt.wantGRPC)
			}
		})
	}
}

func TestLoadCommonErrors(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
	}{
		{"unknown log level", map[string]string{"SUIRO_LOG_LEVEL": "loud"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := LoadCommon(envOf(tt.env)); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}
