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
	Create(context.Context, Device) (Device, error)
	Get(context.Context, string) (Device, error)
	List(context.Context, ListOptions) ([]Device, error)
	Update(context.Context, string, func(Device) (Device, error)) (Device, error)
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
	stripes [64]sync.Mutex
}

func NewService(repo Repository, publish func(StateChange)) *Service {
	return &Service{repo: repo, publish: publish}
}

func (s *Service) lock(id string) func() {
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(id))
	stripe := &s.stripes[hash.Sum32()%uint32(len(s.stripes))]
	stripe.Lock()
	return stripe.Unlock
}

func (s *Service) Create(ctx context.Context, changes Changes) (Device, error) {
	candidate, err := changes.apply(Device{})
	if err != nil {
		return Device{}, err
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return Device{}, fmt.Errorf("generate device ID: %w", err)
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

func (s *Service) Update(ctx context.Context, id string, changes Changes) (Device, error) {
	unlock := s.lock(id)
	defer unlock()
	if err := ctx.Err(); err != nil {
		return Device{}, err
	}
	var previous State
	updated, err := s.repo.Update(ctx, id, func(current Device) (Device, error) {
		previous = current.State
		return changes.apply(current)
	})
	if err == nil && previous != updated.State && s.publish != nil {
		// Keep the stripe through enqueue so consecutive commits publish in order.
		s.publish(StateChange{id, previous, updated.State})
	}
	return updated, err
}

func (s *Service) Delete(ctx context.Context, id string) error {
	unlock := s.lock(id)
	defer unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.repo.Delete(ctx, id, func(current Device) error {
		if current.State == InUse {
			return ErrInUseDelete
		}
		return nil
	})
}
