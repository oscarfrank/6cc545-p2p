// Package events is an assessed process-local publish/subscribe wireframe.
package events

import (
	"errors"
	"fmt"
	"sync"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/model"
)

var ErrClosed = errors.New("event bus closed")

const MaxTopicBytes = 64
const MaxEventIDBytes = 64
const KindFileAdded = "file.added"

// KindPeerFileAdded is how a node re-publishes, on its own bus, a file.added
// it received from a peer. Forwarders listen only to KindFileAdded, so an
// inbound notification is never sent on again.
const KindPeerFileAdded = "peer.file.added"

// KindFileSynced is the local-only completion event of a synchronised
// transfer: the winner's bytes were verified and committed here. It has
// its own kind precisely so it cannot bounce: forwarders listen only to
// KindFileAdded, so a completion event never leaves the node that
// committed the transfer.
const KindFileSynced = "file.synced"

var ErrInvalidEvent = errors.New("invalid event")

// Kind is the topic. ID is unique within the origin node's event history.
// Only publish metadata; never put file bodies, tokens or keys in an event.
type Event struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Origin string `json:"origin"`
	Name   string `json:"name"`
}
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
func (e Event) Validate() error {
	if e.ID == "" || len(e.ID) > MaxEventIDBytes {
		return fmt.Errorf("%w: id must be 1-64 bytes", ErrInvalidEvent)
	}
	if e.Kind == "" || len(e.Kind) > MaxTopicBytes {
		return fmt.Errorf("%w: kind must be 1-64 bytes", ErrInvalidEvent)
	}
	if !config.ValidID(e.Origin) {
		return fmt.Errorf("%w: origin is not a valid node id", ErrInvalidEvent)
	}
	if !model.ValidFileName(e.Name) {
		return fmt.Errorf("%w: name is not a valid file name", ErrInvalidEvent)
	}
	return nil
}

func (b *Bus) Publish(e Event) (Delivery, error) {
	if err := e.Validate(); err != nil {
		return Delivery{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return Delivery{}, ErrClosed
	}
	var d Delivery
	for _, s := range b.subscribers {
		if s.topic != e.Kind {
			continue
		}
		select {
		case s.ch <- e:
			d.Delivered++
		default:
			d.Dropped++
		}
	}
	return d, nil
}
func (b *Bus) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	b.closed = true
	for _, s := range b.subscribers {
		close(s.ch)
	}
	b.subscribers = make(map[uint64]subscriber)
	return nil
}
