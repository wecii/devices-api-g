package event

import (
	"errors"
	"sync"

	"devices-api/internal/device"
)

var ErrUnavailable = errors.New("subscriptions are unavailable")

type Subscription struct {
	Events <-chan device.StateChange
	Done   <-chan struct{}
	cancel func()
}

func (s Subscription) Cancel() { s.cancel() }

type subscriber struct {
	events chan device.StateChange
	done   chan struct{}
}

type Hub struct {
	mu          sync.Mutex
	subscribers map[*subscriber]struct{}
	closed      bool
	limit       int
	buffer      int
}

func NewHub(limit, buffer int) *Hub {
	return &Hub{subscribers: make(map[*subscriber]struct{}), limit: limit, buffer: buffer}
}

func (h *Hub) Subscribe() (Subscription, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || len(h.subscribers) >= h.limit {
		return Subscription{}, ErrUnavailable
	}
	s := &subscriber{make(chan device.StateChange, h.buffer), make(chan struct{})}
	h.subscribers[s] = struct{}{}
	return Subscription{s.events, s.done, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if _, exists := h.subscribers[s]; exists {
			h.remove(s)
		}
	}}, nil
}

func (h *Hub) Publish(change device.StateChange) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subscribers {
		select {
		case s.events <- change:
		default:
			h.remove(s)
		}
	}
}

func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for s := range h.subscribers {
		h.remove(s)
	}
}

func (h *Hub) remove(s *subscriber) {
	delete(h.subscribers, s)
	close(s.done)
	close(s.events)
}
