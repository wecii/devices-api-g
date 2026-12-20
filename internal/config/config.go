package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	DatabaseDemo bool
	HTTPAddr     string
	DatabaseURL  string
	LogLevel     slog.Level
}

func Load() (Config, error) {
	config := Config{
		DatabaseDemo: os.Getenv("ENABLE_DATABASE_DEMO") == "true",
		HTTPAddr:     os.Getenv("HTTP_ADDR"),
		DatabaseURL:  strings.TrimSpace(os.Getenv("DATABASE_URL")),
	}
	if config.DatabaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is required")
	}
	if config.HTTPAddr == "" {
		config.HTTPAddr = ":8080"
	}
	_, port, err := net.SplitHostPort(config.HTTPAddr)
	if err != nil {
		return Config{}, errors.New("HTTP_ADDR must have host:port format")
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return Config{}, errors.New("HTTP_ADDR must have a numeric port between 1 and 65535")
	}
	if level := os.Getenv("LOG_LEVEL"); level != "" {
		if err := config.LogLevel.UnmarshalText([]byte(level)); err != nil {
			return Config{}, fmt.Errorf("invalid LOG_LEVEL: %w", err)
		}
	}
	return config, nil
}
