package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"devices-api/internal/config"
	"devices-api/internal/device"
	"devices-api/internal/event"
	"devices-api/internal/httpapi"
	"devices-api/internal/postgres"
	"devices-api/migrations"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("configuration failed", "error", err)
		os.Exit(1)
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg, logger, os.Args[1:]); err != nil {
		logger.Error("process failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, cfg config.Config, logger *slog.Logger, args []string) error {
	poolConfig, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		return errors.New("invalid DATABASE_URL")
	}
	poolConfig.MaxConns = 10
	poolConfig.ConnConfig.ConnectTimeout = 5 * time.Second
	if len(args) == 1 && args[0] == "migrate" {
		return migrate(ctx, poolConfig.ConnConfig, logger)
	}
	if len(args) != 0 {
		return errors.New("usage: devices-api [migrate]")
	}
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return fmt.Errorf("initialize database pool: %T", err)
	}
	defer pool.Close()
	hub := event.NewHub(128, 32)
	defer hub.Close()
	repo := postgres.New(pool)
	service := device.NewService(repo, hub.Publish)
	api := httpapi.New(service, hub, pool.Ping, logger).WithBrands(repo)
	if cfg.DatabaseDemo {
		api.WithDatabaseDemo(repo.ReadDemoTable)
	}
	server := &http.Server{
		Handler:           api.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	server.RegisterOnShutdown(hub.Close)
	listener, err := net.Listen("tcp", cfg.HTTPAddr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	logger.Info("listening", "address", listener.Addr())
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(listener) }()

	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
			return fmt.Errorf("HTTP shutdown: %w", err)
		}
		return nil
	}
}

func migrate(ctx context.Context, config *pgx.ConnConfig, logger *slog.Logger) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return fmt.Errorf("connect for migration: %T", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = conn.Close(ctx)
	}()
	if err := migrations.Apply(ctx, conn); err != nil {
		if errors.Is(err, migrations.ErrSchemaMismatch) {
			return err
		}
		return fmt.Errorf("apply schema migration: %T", err)
	}
	logger.Info("database schema is up to date")
	return nil
}
