package device

import (
	"context"
	"errors"
	"testing"
	"time"
)

type controlledRepo struct {
	Repository
	current Device
	pending chan<- struct{}
	commit  <-chan error
}

func (r *controlledRepo) Update(ctx context.Context, _ string, change func(Device) (Device, error)) (Device, error) {
	next, err := change(r.current)
	if err != nil {
		return Device{}, err
	}
	select {
	case r.pending <- struct{}{}:
	case <-ctx.Done():
		return Device{}, ctx.Err()
	}
	select {
	case err := <-r.commit:
		if err != nil {
			return Device{}, err
		}
		r.current = next
		return next, nil
	case <-ctx.Done():
		return Device{}, ctx.Err()
	}
}

func TestPublishOnlyAfterCommitInDeviceOrder(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pending, commit := make(chan struct{}), make(chan error)
	repo := &controlledRepo{current: Device{ID: "id", Name: "Router", Brand: "Acme", State: Available}, pending: pending, commit: commit}
	events := make(chan StateChange, 3)
	service := NewService(repo, func(change StateChange) { events <- change })
	start := func(state State) <-chan error {
		result := make(chan error, 1)
		go func() {
			_, err := service.Update(ctx, "id", Changes{State: &state})
			result <- err
		}()
		return result
	}
	waitForCommit := func() {
		t.Helper()
		select {
		case <-pending:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		select {
		case change := <-events:
			t.Fatalf("premature event: %+v", change)
		default:
		}
	}
	failed := start(Inactive)
	waitForCommit()
	commitFailure := errors.New("failed commit")
	commit <- commitFailure
	if err := <-failed; !errors.Is(err, commitFailure) {
		t.Fatalf("update error = %v", err)
	}

	first := start(InUse)
	waitForCommit()
	second := start(Inactive)
	commit <- nil
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if got := <-events; got != (StateChange{"id", Available, InUse}) {
		t.Fatalf("first change: %+v", got)
	}
	waitForCommit()
	commit <- nil
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if got := <-events; got != (StateChange{"id", InUse, Inactive}) {
		t.Fatalf("second change: %+v", got)
	}
}
