package main

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net/http"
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

func TestRunClosesActiveEventStreamOnShutdown(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	lifecycle, stop := context.WithCancel(ctx)
	defer stop()

	address := make(chan string, 1)
	logger := slog.New(listenLogger{Handler: slog.NewTextHandler(io.Discard, nil), address: address})
	cfg := config.Config{
		DatabaseURL: "postgres://localhost/devices_test",
		HTTPAddr:    "127.0.0.1:0",
	}
	result := make(chan error, 1)
	go func() { result <- run(lifecycle, cfg, logger, nil) }()

	var addr string
	select {
	case addr = <-address:
	case err := <-result:
		t.Fatalf("server exited before listening: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/devices/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			t.Errorf("close event stream: %v", err)
		}
	}()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("event stream response = %s (%s)", resp.Status, resp.Header.Get("Content-Type"))
	}
	reader := bufio.NewReader(resp.Body)
	for _, want := range []string{": connected\n", "\n"} {
		if got, err := reader.ReadString('\n'); err != nil || got != want {
			t.Fatalf("stream line = %q (%v), want %q", got, err, want)
		}
	}

	stop()
	if tail, err := io.ReadAll(reader); err != nil || len(tail) != 0 {
		t.Fatalf("stream after shutdown = %q (%v), want clean EOF", tail, err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

type listenLogger struct {
	slog.Handler
	address chan<- string
}

func (l listenLogger) Handle(ctx context.Context, record slog.Record) error {
	if record.Message == "listening" {
		record.Attrs(func(attr slog.Attr) bool {
			if attr.Key == "address" {
				l.address <- attr.Value.String()
			}
			return true
		})
	}
	return l.Handler.Handle(ctx, record)
}
