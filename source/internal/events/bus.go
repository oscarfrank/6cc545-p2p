// Package events is an assessed process-local publish/subscribe wireframe.
package events

import (
	"errors"
	"sync"
)

var ErrNotImplemented = errors.New("TODO W06: event bus not implemented")
var ErrClosed = errors.New("event bus closed")

// Kind is the topic. ID is unique within the origin node's event history.
// Only publish metadata; never put file bodies, tokens or keys in an event.
type Event struct{ ID, Kind, Origin, Name string }
type Delivery struct{ Delivered, Dropped int }
type subscriber struct {
	topic string
	ch    chan Event
}
type Bus struct {
	mu          sync.Mutex
	capacity    int
	next        uint64
	closed      bool
	subscribers map[uint64]subscriber
}
type Subscription struct {
	C      <-chan Event
	cancel func()
}

func (s *Subscription) Cancel() {
	if s != nil && s.cancel != nil {
		s.cancel()
	}
}

// New is supplied allocation infrastructure. A bounded queue is mandatory.
func New(capacity int) (*Bus, error) {
	if capacity < 1 || capacity > 1024 {
		return nil, errors.New("capacity must be 1..1024")
	}
	return &Bus{capacity: capacity, subscribers: make(map[uint64]subscriber)}, nil
}

func (b *Bus) Subscribe(topic string) (*Subscription, error) {
	// TODO 6.2: reject empty/oversize topics and closed bus; allocate an owned
	// bounded channel and a unique subscription ID. Cancel must be idempotent.
	// Bus owns channel closure. Never expose a writable channel.
	return nil, ErrNotImplemented
}
func (b *Bus) Publish(e Event) (Delivery, error) {
	// TODO 6.3: validate e. Deliver a copy to each matching active subscriber.
	// Use nonblocking queue sends with drop-newest on a full queue. Return
	// exact Delivered/Dropped counts. Coordinate sends and closure with mu.
	// Do not spawn an unbounded goroutine per subscriber or block on a reader.
	return Delivery{}, ErrNotImplemented
}
func (b *Bus) Close() error {
	// TODO 6.4: atomically mark closed, close each queue once, empty the map.
	// Repeated Close returns nil. A later Publish/Subscribe returns ErrClosed.
	return ErrNotImplemented
}
