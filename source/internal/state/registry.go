package state

import (
	"errors"
	"example.edu/6cc545/cw1/internal/model"
	"sort"
	"sync"
	"time"
)

var ErrDuplicate = errors.New("duplicate peer ID")
var ErrMissing = errors.New("peer not found")
var ErrSelf = errors.New("a node cannot record itself as a peer")

// Registry is one node's record of peers it has been told about. Rule: mu
// guards peers; writers take the write lock, readers copy under the read
// lock. No network I/O happens while the lock is held.
type Registry struct {
	mu    sync.RWMutex
	peers map[string]model.Peer
	self  string           // this node's ID, refused as a peer; set once at startup
	now   func() time.Time // nil means time.Now; tests may replace it
}

func NewRegistry() *Registry { return &Registry{peers: make(map[string]model.Peer)} }

// SetSelf records this node's own ID so Add can refuse it. Call it during
// wiring, before the registry is shared.
func (s *Registry) SetSelf(id string) { s.self = id }

// Add validates outside the lock, then checks for a duplicate and inserts
// under one write lock, so two concurrent writers cannot both see an ID as
// free. An existing peer is never overwritten.
func (s *Registry) Add(p model.Peer) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if s.self != "" && p.ID == s.self {
		return ErrSelf
	}
	now := time.Now
	if s.now != nil {
		now = s.now
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.peers[p.ID]; ok {
		return ErrDuplicate
	}
	p.RecordedUnix = now().Unix()
	s.peers[p.ID] = p
	return nil
}

// Snapshot copies under the read lock and sorts the copy by ID after
// releasing it. The result is never nil and never aliases the map.
func (s *Registry) Snapshot() []model.Peer {
	s.mu.RLock()
	out := make([]model.Peer, 0, len(s.peers))
	for _, p := range s.peers {
		out = append(out, p)
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
func (s *Registry) Get(id string) (model.Peer, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.peers[id]
	if !ok {
		return p, ErrMissing
	}
	return p, nil
}
