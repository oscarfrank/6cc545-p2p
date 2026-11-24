package membership

import (
	"errors"
	"sync"
	"time"
)

var ErrNotImplemented = errors.New("TODO W10: membership not implemented")
var ErrReplay = errors.New("stale incarnation or sequence")
var ErrIdentity = errors.New("advertised identity differs from authenticated transport")
var ErrCapacity = errors.New("peer watermark capacity reached")

type Announcement struct {
	ID          string `json:"id"`
	Address     string `json:"address"`
	Incarnation uint64 `json:"incarnation"`
	Sequence    uint64 `json:"sequence"`
}
type Peer struct {
	Announcement
	LastSeen time.Time `json:"-"`
}
type Table struct {
	mu         sync.RWMutex
	max        int
	ttl        time.Duration
	peers      map[string]Peer
	watermarks map[string][2]uint64
}

func New(max int, ttl time.Duration) (*Table, error) {
	if max < 1 || max > 128 || ttl <= 0 {
		return nil, errors.New("max 1..128 and positive TTL required")
	}
	return &Table{max: max, ttl: ttl, peers: make(map[string]Peer), watermarks: make(map[string][2]uint64)}, nil
}
func (t *Table) Accept(a Announcement, authenticatedID string, now time.Time) error {
	// TODO 10.2: transport authenticates peer first. Bind ID to certificate SAN
	// or an explicit certificate identity allow-list. Validate approved address
	// and nonzero incarnation/sequence; bound peer count. Compare persistent
	// watermarks lexicographically; rejected replay MUST NOT refresh LastSeen.
	// Save watermark before success; caller persists/restores it across restart.
	// Third-party gossip entries are candidates only, not authenticated members.
	return ErrNotImplemented
}
func (t *Table) Expire(now time.Time) []string {
	// TODO 10.2: remove active entries whose now-LastSeen >= ttl. Retain replay
	// watermarks. Return sorted expired IDs; use local receive time, no remote clock.
	return nil
}
func (t *Table) Snapshot() []Peer {
	// TODO 10.2: detached ID-sorted active peer snapshot.
	return nil
}
func (t *Table) Watermarks() map[string][2]uint64 {
	// TODO 10.2: detached copy for durable checkpointing; never expose map.
	return nil
}
func (t *Table) Restore(saved map[string][2]uint64) error {
	// TODO 10.2: validate bounded durable high-water marks before networking.
	// Do not restore peers as live solely because they existed before restart.
	return ErrNotImplemented
}
