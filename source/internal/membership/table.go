package membership

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"example.edu/6cc545/cw1/internal/config"
)

var ErrNotImplemented = errors.New("TODO W10: membership not implemented")
var ErrReplay = errors.New("stale incarnation or sequence")
var ErrIdentity = errors.New("advertised identity differs from authenticated transport")
var ErrCapacity = errors.New("peer watermark capacity reached")
var ErrInvalidAnnouncement = errors.New("malformed announcement")

func invalidAnnouncement(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidAnnouncement, fmt.Sprintf(format, args...))
}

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

// Accept validates and applies one authenticated announcement. The fixed
// order is shape, identity binding, freshness, capacity — nothing mutates
// the table before all of it passes, so a rejected announcement cannot
// poison the replay cache or evict a valid member. The address check is
// the shared origin rule (config.ValidPeerOrigin): scheme https, host
// and port present, a routable host never unspecified, and no path,
// query, fragment or userinfo — the listener is mTLS-only, so plain http
// describes an endpoint this design does not run, and an origin is not
// a route. Only a strictly newer
// (Incarnation, Sequence) is accepted: an equal watermark is an identical
// replay and an older one is stale, both ErrReplay, refreshing nothing.
// Enrolment of the authenticated identity is the adapter's check (Task
// 10.3), done before Accept is called.
func (t *Table) Accept(a Announcement, authenticatedID string, now time.Time) error {
	if !config.ValidID(a.ID) {
		return invalidAnnouncement("ID must be 1-32 letters, digits, '-' or '_'")
	}
	if !config.ValidPeerOrigin(a.Address) {
		return invalidAnnouncement("address must be a peer https origin, e.g. https://node-b:9444")
	}
	if a.Incarnation == 0 || a.Sequence == 0 {
		return invalidAnnouncement("incarnation and sequence must be nonzero")
	}
	if a.ID != authenticatedID {
		return ErrIdentity
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	wm, known := t.watermarks[a.ID]
	newer := !known || a.Incarnation > wm[0] || (a.Incarnation == wm[0] && a.Sequence > wm[1])
	if !newer {
		// Replay or stale: the watermark and LastSeen stay where they were,
		// so an expired peer expires at its original deadline.
		return ErrReplay
	}
	if !known && len(t.watermarks) >= t.max {
		// Capacity counts stored watermarks, expired peers included: the
		// bound is on retained replay protection, not on live members.
		return ErrCapacity
	}
	// Watermark saved before success; the caller persists the detached
	// snapshot (Watermarks) and restores it across restart.
	t.watermarks[a.ID] = [2]uint64{a.Incarnation, a.Sequence}
	t.peers[a.ID] = Peer{Announcement: a, LastSeen: now}
	return nil
}

// Expire removes active entries whose now-LastSeen >= ttl, using the local
// receive clock only. Expired peers leave the live view but keep their
// watermarks: an old captured announcement must not make them look live
// again. The sorted expired IDs are returned.
func (t *Table) Expire(now time.Time) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var expired []string
	for id, p := range t.peers {
		if now.Sub(p.LastSeen) >= t.ttl {
			expired = append(expired, id)
			delete(t.peers, id)
		}
	}
	sort.Strings(expired)
	return expired
}

// Snapshot returns a detached, ID-sorted copy of the live view.
func (t *Table) Snapshot() []Peer {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make([]Peer, 0, len(t.peers))
	for _, p := range t.peers {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Watermarks returns a detached copy for durable checkpointing; the caller
// never sees the live map.
func (t *Table) Watermarks() map[string][2]uint64 {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make(map[string][2]uint64, len(t.watermarks))
	for id, wm := range t.watermarks {
		out[id] = wm
	}
	return out
}

// Restore validates a bounded watermark snapshot before any network traffic:
// at most max entries, IDs that pass ValidID, and nonzero incarnation and
// sequence, and the table must still be empty — Restore runs once at
// startup, before the first announcement is accepted, so merging into a
// table that already holds watermarks could move one backwards and reopen
// the replay hole the watermarks exist to close, or push past capacity.
// Anything else rejects the whole snapshot without accepting any of it.
// Restored watermarks never make a peer live — after a restart every peer
// must be observed again.
func (t *Table) Restore(saved map[string][2]uint64) error {
	if len(saved) > t.max {
		return errors.New("watermark snapshot exceeds capacity")
	}
	for id, wm := range saved {
		if !config.ValidID(id) || wm[0] == 0 || wm[1] == 0 {
			return errors.New("watermark snapshot has an invalid entry")
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.watermarks) != 0 || len(t.peers) != 0 {
		return errors.New("restore requires an empty table; it runs before accepting network traffic")
	}
	if t.watermarks == nil {
		t.watermarks = make(map[string][2]uint64, len(saved))
	}
	for id, wm := range saved {
		t.watermarks[id] = wm
	}
	return nil
}
