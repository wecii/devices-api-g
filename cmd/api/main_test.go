package main

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"devices-api/internal/config"
	"devices-api/internal/testdb"
)

func TestRunRejectsInvalidInputs(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, test := range []struct {
		url  string
		args []string
		want string
	}{
		{"postgres://%", nil, "invalid DATABASE_URL"},
		{"postgres://localhost/devices_test", []string{"unknown"}, "usage:"},
		{"postgres://localhost/devices_test", nil, "listen:"},
	} {
		t.Run(test.want, func(t *testing.T) {
			err := run(context.Background(), config.Config{DatabaseURL: test.url, HTTPAddr: "invalid"}, logger, test.args)
			if err == nil || !strings.HasPrefix(err.Error(), test.want) {
				t.Fatalf("run error = %v, want prefix %q", err, test.want)
			}
		})
	}
}

func TestRunMigrateAndShutdown(t *testing.T) {
	pool := testdb.Open(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Config{DatabaseURL: pool.Config().ConnConfig.ConnString(), HTTPAddr: "127.0.0.1:0"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := migrate(ctx, pool.Config().ConnConfig, logger); err != nil {
		t.Fatal(err)
	}
	shutdown, stop := context.WithCancel(ctx)
	stop()
	if err := run(shutdown, cfg, logger, nil); err != nil {
		t.Fatal(err)
	}
}
