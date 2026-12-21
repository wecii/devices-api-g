package device

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type controlledRepo struct {
	Repository
	current Device
	pending chan<- struct{}
	commit  <-chan error
}

func (r *controlledRepo) Update(ctx context.Context, _ string, change func(Device) (Device, error)) (Device, bool, error) {
	next, err := change(r.current)
	if err != nil {
		return Device{}, false, err
	}
	select {
	case r.pending <- struct{}{}:
	case <-ctx.Done():
		return Device{}, false, ctx.Err()
	}
	select {
	case err := <-r.commit:
		if err != nil {
			return Device{}, false, err
		}
		r.current = next
		return next, false, nil
	case <-ctx.Done():
		return Device{}, false, ctx.Err()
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
			_, _, err := service.Update(ctx, "id", Changes{State: &state})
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

// gateRepo blocks every mutation inside the repository until release is closed.
type gateRepo struct {
	Repository
	entered chan struct{}
	release chan struct{}
	calls   atomic.Int32
}

func newGateRepo() *gateRepo {
	return &gateRepo{entered: make(chan struct{}, 16), release: make(chan struct{})}
}

func (r *gateRepo) wait() {
	r.calls.Add(1)
	r.entered <- struct{}{}
	<-r.release
}

func (r *gateRepo) Update(_ context.Context, id string, change func(Device) (Device, error)) (Device, bool, error) {
	r.wait()
	updated, err := change(Device{ID: id, Name: "Router", Brand: "Acme", State: Available})
	return updated, false, err
}

func (r *gateRepo) Delete(_ context.Context, id string, check func(Device) error) error {
	r.wait()
	return check(Device{ID: id, Name: "Router", Brand: "Acme", State: Available})
}

func TestStripeLockHonorsContext(t *testing.T) {
	state := InUse
	operations := map[string]func(*Service, context.Context) error{
		"update": func(s *Service, ctx context.Context) error {
			_, _, err := s.Update(ctx, "id", Changes{State: &state})
			return err
		},
		"delete": func(s *Service, ctx context.Context) error { return s.Delete(ctx, "id") },
	}
	contexts := map[string]struct {
		make func() (context.Context, context.CancelFunc)
		want error
	}{
		"canceled": {func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(20*time.Millisecond, cancel)
			return ctx, cancel
		}, context.Canceled},
		"deadline": {func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 20*time.Millisecond)
		}, context.DeadlineExceeded},
	}
	for opName, op := range operations {
		for ctxName, tc := range contexts {
			t.Run(opName+"/"+ctxName, func(t *testing.T) {
				repo := newGateRepo()
				service := NewService(repo, nil)
				holder := make(chan error, 1)
				go func() { holder <- op(service, context.Background()) }()
				<-repo.entered

				ctx, cancel := tc.make()
				defer cancel()
				waiter := make(chan error, 1)
				go func() { waiter <- op(service, ctx) }()
				select {
				case err := <-waiter:
					if !errors.Is(err, tc.want) {
						t.Fatalf("waiter error = %v, want %v", err, tc.want)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("waiter did not return while the stripe was held")
				}
				if got := repo.calls.Load(); got != 1 {
					t.Fatalf("repository calls = %d after canceled waiter, want 1", got)
				}

				// Lock tokens must be neither leaked nor released twice.
				close(repo.release)
				if err := <-holder; err != nil && !errors.Is(err, ErrInUseDelete) {
					t.Fatalf("holder error = %v", err)
				}
				if err := op(service, context.Background()); err != nil && !errors.Is(err, ErrInUseDelete) {
					t.Fatalf("request after release: %v", err)
				}
				for i, stripe := range service.stripes {
					if len(stripe) != 0 {
						t.Fatalf("stripe %d still locked", i)
					}
				}
			})
		}
	}
}

func TestStripeLockRejectsCanceledContextBeforeRepository(t *testing.T) {
	repo := newGateRepo()
	close(repo.release)
	service := NewService(repo, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	state := InUse
	if _, _, err := service.Update(ctx, "id", Changes{State: &state}); !errors.Is(err, context.Canceled) {
		t.Fatalf("update error = %v", err)
	}
	if err := service.Delete(ctx, "id"); !errors.Is(err, context.Canceled) {
		t.Fatalf("delete error = %v", err)
	}
	if got := repo.calls.Load(); got != 0 {
		t.Fatalf("repository calls = %d, want 0", got)
	}
}

type cancelOnDoneContext struct {
	context.Context
	cancel context.CancelFunc
}

func (ctx cancelOnDoneContext) Done() <-chan struct{} {
	ctx.cancel()
	return ctx.Context.Done()
}

func TestStripeLockRejectsCancellationDuringAcquisition(t *testing.T) {
	repo := newGateRepo()
	close(repo.release)
	service := NewService(repo, nil)

	// Both select cases are ready. Exercise selection of the free stripe too.
	for range 64 {
		ctx, cancel := context.WithCancel(t.Context())
		err := service.Delete(cancelOnDoneContext{ctx, cancel}, "id")
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("delete error = %v, want context.Canceled", err)
		}
	}
	if got := repo.calls.Load(); got != 0 {
		t.Fatalf("repository calls = %d, want 0", got)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := service.Delete(ctx, "id"); err != nil {
		t.Fatalf("delete after cancellation: %v", err)
	}
}

func TestCanceledWaiterDoesNotBreakQueuedPublicationOrder(t *testing.T) {
	repo := newGateRepo()
	events := make(chan StateChange, 4)
	service := NewService(repo, func(change StateChange) { events <- change })
	start := func(ctx context.Context, state State) <-chan error {
		result := make(chan error, 1)
		go func() {
			_, _, err := service.Update(ctx, "id", Changes{State: &state})
			result <- err
		}()
		return result
	}
	holder := start(context.Background(), InUse)
	<-repo.entered
	canceledCtx, cancel := context.WithCancel(context.Background())
	canceled := start(canceledCtx, Inactive)
	cancel()
	if err := <-canceled; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled waiter error = %v", err)
	}
	queued := start(context.Background(), Inactive)
	close(repo.release)
	if err := <-holder; err != nil {
		t.Fatal(err)
	}
	if err := <-queued; err != nil {
		t.Fatal(err)
	}
	// The stub repository always starts from available, so both updates publish a change.
	for i, want := range []State{InUse, Inactive} {
		if got := <-events; got.NewState != want {
			t.Fatalf("event %d = %+v, want new state %s", i, got, want)
		}
	}
	if len(events) != 0 {
		t.Fatalf("unexpected extra events: %d", len(events))
	}
}
