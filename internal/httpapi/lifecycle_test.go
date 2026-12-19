package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"testing"
)

func TestReadinessAndLiveness(t *testing.T) {
	var pingError error
	calls := 0
	h := New(nil, nil, func(ctx context.Context) error {
		calls++
		if _, ok := ctx.Deadline(); !ok {
			t.Error("readiness ping had no deadline")
		}
		return pingError
	}, slog.Default()).Handler()
	if res := request(h, "GET", "/health/ready", "", ""); res.Code != 200 || res.Header().Get("X-Request-ID") == "" {
		t.Fatalf("ready response: %d %v", res.Code, res.Header())
	}
	pingError = errors.New("database offline")
	if res := request(h, "GET", "/health/live", "", ""); res.Code != 200 || calls != 1 {
		t.Fatalf("liveness depended on database: %d, %d calls", res.Code, calls)
	}
	if res := request(h, "GET", "/health/ready", "", ""); res.Code != 503 || calls != 2 {
		t.Fatalf("offline readiness: %d, %d calls", res.Code, calls)
	}
}
