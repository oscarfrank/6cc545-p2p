// Package events is an assessed process-local publish/subscribe wireframe.
package events

import (
	"errors"
	"sync"
)

var ErrNotImplemented = errors.New("TODO W06: event bus not implemented")
var ErrClosed = errors.New("event bus closed")

const MaxTopicBytes = 64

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
	if topic == "" || len(topic) > MaxTopicBytes {
		return nil, errors.New("topic must be 1-64 bytes")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, ErrClosed
	}
	id := b.next
	b.next++
	ch := make(chan Event, b.capacity)
	b.subscribers[id] = subscriber{topic: topic, ch: ch}
	return &Subscription{C: ch, cancel: func() { b.remove(id) }}, nil
}

// remove drops one subscription and closes its channel. The entry is deleted
// before the close, so a second Cancel finds nothing and Close will not close
// the same channel again. The close is under b.mu, the same lock Publish will
// hold while sending, so a send and a close cannot overlap.
func (b *Bus) remove(id uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	sub, ok := b.subscribers[id]
	if !ok {
		return
	}
	delete(b.subscribers, id)
	close(sub.ch)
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
