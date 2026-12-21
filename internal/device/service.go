package device

import (
	"context"
	"fmt"
	"hash/fnv"
	"sync"

	"github.com/google/uuid"
)

// Repository applies mutation callbacks to a locked row and returns only after commit.
type Repository interface {
	// Create inserts the device, creating its active brand in the same transaction when
	// absent. The boolean reports whether a new brand was committed.
	Create(context.Context, Device) (Device, bool, error)
	Get(context.Context, string) (Device, error)
	List(context.Context, ListOptions) ([]Device, error)
	// Update reports whether a new brand was committed with the device update.
	Update(context.Context, string, func(Device) (Device, error)) (Device, bool, error)
	Delete(context.Context, string, func(Device) error) error
}

type StateChange struct {
	DeviceID      string
	PreviousState State
	NewState      State
}

type Service struct {
	repo    Repository
	publish func(StateChange)
	// Each stripe is a binary semaphore: a buffered channel holding one token while locked.
	stripes [64]chan struct{}
}

func NewService(repo Repository, publish func(StateChange)) *Service {
	s := &Service{repo: repo, publish: publish}
	for i := range s.stripes {
		s.stripes[i] = make(chan struct{}, 1)
	}
	return s
}

// lock waits for the device's stripe until ctx ends. The returned release function is
// idempotent, and it is nil exactly when lock returns an error.
func (s *Service) lock(ctx context.Context, id string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(id))
	stripe := s.stripes[hash.Sum32()%uint32(len(s.stripes))]
	select {
	case stripe <- struct{}{}:
		// A free stripe and cancellation can both be ready.
		if err := ctx.Err(); err != nil {
			<-stripe
			return nil, err
		}
		var once sync.Once
		return func() { once.Do(func() { <-stripe }) }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Create validates the request before any database access. The boolean reports whether
// a new brand was created and committed with the device.
func (s *Service) Create(ctx context.Context, changes Changes) (Device, bool, error) {
	candidate, err := changes.apply(Device{})
	if err != nil {
		return Device{}, false, err
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return Device{}, false, fmt.Errorf("generate device ID: %w", err)
	}
	candidate.ID = id.String()
	return s.repo.Create(ctx, candidate)
}

func (s *Service) Get(ctx context.Context, id string) (Device, error) {
	return s.repo.Get(ctx, id)
}

func (s *Service) List(ctx context.Context, options ListOptions) ([]Device, error) {
	return s.repo.List(ctx, options)
}

func (s *Service) Update(ctx context.Context, id string, changes Changes) (Device, bool, error) {
	unlock, err := s.lock(ctx, id)
	if err != nil {
		return Device{}, false, err
	}
	defer unlock()
	var previous State
	updated, brandCreated, err := s.repo.Update(ctx, id, func(current Device) (Device, error) {
		previous = current.State
		return changes.apply(current)
	})
	if err == nil && previous != updated.State && s.publish != nil {
		// Keep the stripe through enqueue so consecutive commits publish in order.
		s.publish(StateChange{id, previous, updated.State})
	}
	return updated, brandCreated, err
}

func (s *Service) Delete(ctx context.Context, id string) error {
	unlock, err := s.lock(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	return s.repo.Delete(ctx, id, func(current Device) error {
		if current.State == InUse {
			return ErrInUseDelete
		}
		return nil
	})
}
