package config

import (
	"log/slog"
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	for _, test := range []struct {
		name, url, addr, level, wantAddr, wantError string
		wantLevel                                   slog.Level
	}{
		{name: "defaults", url: " postgres://db ", wantAddr: ":8080"},
		{name: "custom", url: "postgres://db", addr: "[::1]:9000", level: "debug", wantAddr: "[::1]:9000", wantLevel: slog.LevelDebug},
		{name: "missing database", url: " ", wantError: "DATABASE_URL"},
		{name: "missing port", url: "postgres://db", addr: "localhost", wantError: "host:port"},
		{name: "invalid port", url: "postgres://db", addr: ":65536", wantError: "numeric port"},
		{name: "invalid log level", url: "postgres://db", level: "verbose", wantError: "LOG_LEVEL"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", test.url)
			t.Setenv("HTTP_ADDR", test.addr)
			t.Setenv("LOG_LEVEL", test.level)
			got, err := Load()
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("expected %q error, got %v", test.wantError, err)
				}
				return
			}
			want := Config{HTTPAddr: test.wantAddr, DatabaseURL: "postgres://db", LogLevel: test.wantLevel}
			if err != nil || got != want {
				t.Fatalf("Load() = %+v, %v, want %+v", got, err, want)
			}
		})
	}
}
