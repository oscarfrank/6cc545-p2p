package membership

import (
	"errors"
	"sort"
	"testing"
	"time"
)

// The workbook's cases with the injected clock: no sleeps anywhere.
func TestAcceptFreshnessAndShape(t *testing.T) {
	x, _ := New(8, 3*time.Second)
	now := time.Unix(1800000000, 0)
	a := Announcement{ID: "node-b", Address: "https://node-b:9444", Incarnation: 1, Sequence: 1}

	// first announcement
	if err := x.Accept(a, "node-b", now); err != nil {
		t.Fatalf("first: %v", err)
	}
	// newer sequence
	a.Sequence = 2
	if err := x.Accept(a, "node-b", now.Add(time.Second)); err != nil {
		t.Fatalf("newer sequence: %v", err)
	}
	// older sequence: stale, refreshes nothing
	a.Sequence = 1
	if err := x.Accept(a, "node-b", now.Add(2*time.Second)); !errors.Is(err, ErrReplay) {
		t.Fatalf("older sequence: %v", err)
	}
	// identical replay of the accepted (2): also ErrReplay
	a.Sequence = 2
	if err := x.Accept(a, "node-b", now.Add(2*time.Second)); !errors.Is(err, ErrReplay) {
		t.Fatalf("identical replay: %v", err)
	}
	// a rejected announcement must not have refreshed anything: the peer
	// expires at the FIRST accepted observation plus ttl, not later
	if expired := x.Expire(now.Add(3 * time.Second)); len(expired) != 0 {
		t.Fatalf("rejected announcements refreshed liveness: %v", expired)
	}
	if expired := x.Expire(now.Add(4 * time.Second)); len(expired) != 1 || expired[0] != "node-b" {
		t.Fatalf("expiry: %v", expired)
	}

	// shape: bad ID, wrong scheme, missing port, unspecified host,
	// path, zero counters — all ErrInvalidAnnouncement, so the adapter
	// can tell a malformed announcement from identity or replay failures
	shapeErr := func(err error) {
		t.Helper()
		if !errors.Is(err, ErrInvalidAnnouncement) {
			t.Fatalf("shape error is not named: %v", err)
		}
	}
	bad := a
	bad.ID = "node_b!"
	err := x.Accept(bad, "node_b!", now)
	if err == nil {
		t.Fatal("bad ID accepted")
	}
	shapeErr(err)
	bad = a
	bad.Address = "http://node-b:9444"
	err = x.Accept(bad, "node-b", now)
	if err == nil {
		t.Fatal("plain http accepted")
	}
	shapeErr(err)
	bad = a
	bad.Address = "https://node-b"
	err = x.Accept(bad, "node-b", now)
	if err == nil {
		t.Fatal("missing port accepted")
	}
	shapeErr(err)
	bad = a
	bad.Address = "https://0.0.0.0:9444"
	err = x.Accept(bad, "node-b", now)
	if err == nil {
		t.Fatal("unspecified host accepted")
	}
	shapeErr(err)
	bad = a
	bad.Address = "https://node-b:9444/files"
	err = x.Accept(bad, "node-b", now)
	if err == nil {
		t.Fatal("path accepted as origin")
	}
	shapeErr(err)
	bad = a
	bad.Incarnation = 0
	err = x.Accept(bad, "node-b", now)
	if err == nil {
		t.Fatal("zero incarnation accepted")
	}
	shapeErr(err)
	bad = a
	bad.Sequence = 0
	err = x.Accept(bad, "node-b", now)
	if err == nil {
		t.Fatal("zero sequence accepted")
	}
	shapeErr(err)
	// none of the rejects poisoned the table
	if got := x.Watermarks(); got["node-b"] != [2]uint64{1, 2} {
		t.Fatalf("rejects poisoned the watermark: %v", got)
	}
}

// Detachment: a caller mutating returned state must not affect the table.
// Five IDs inserted in reverse order, so an unsorted result cannot pass
// by chance.
func TestSnapshotAndWatermarksAreDetached(t *testing.T) {
	x, _ := New(8, time.Second)
	now := time.Now()
	for _, id := range []string{"node-e", "node-d", "node-c", "node-b", "node-a"} {
		if err := x.Accept(Announcement{ID: id, Address: "https://" + id + ":9444", Incarnation: 1, Sequence: 1}, id, now); err != nil {
			t.Fatal(err)
		}
	}

	snap := x.Snapshot()
	if !sort.SliceIsSorted(snap, func(i, j int) bool { return snap[i].ID < snap[j].ID }) {
		t.Fatalf("snapshot not ID-sorted: %+v", snap)
	}
	if len(snap) != 5 {
		t.Fatalf("snapshot lost peers: %+v", snap)
	}
	snap[0].LastSeen = time.Time{}
	if x.Snapshot()[0].LastSeen.Equal(time.Time{}) {
		t.Fatal("snapshot shares LastSeen with the table")
	}

	wm := x.Watermarks()
	wm["node-b"] = [2]uint64{99, 99}
	if x.Watermarks()["node-b"] != [2]uint64{1, 1} {
		t.Fatal("watermarks map is shared with the table")
	}
}

// Restore: validation rejects the whole snapshot, and restored watermarks
// count toward capacity but never make a peer live.
func TestRestoreValidationAndCapacity(t *testing.T) {
	now := time.Now()
	x, _ := New(2, time.Second)
	if err := x.Restore(map[string][2]uint64{"node-b": {1, 1}, "node-c": {1, 1}, "node-d": {1, 1}}); err == nil {
		t.Fatal("over-capacity snapshot accepted")
	}
	if err := x.Restore(map[string][2]uint64{"bad id!": {1, 1}}); err == nil {
		t.Fatal("invalid ID accepted")
	}
	if err := x.Restore(map[string][2]uint64{"node-b": {0, 1}}); err == nil {
		t.Fatal("zero incarnation accepted")
	}
	// partial poison: after a rejected snapshot nothing was applied
	if len(x.Watermarks()) != 0 {
		t.Fatal("rejected restore mutated the table")
	}
	if err := x.Restore(map[string][2]uint64{"node-b": {1, 1}, "node-c": {1, 1}}); err != nil {
		t.Fatal(err)
	}
	if len(x.Snapshot()) != 0 {
		t.Fatal("restore invented liveness")
	}
	// restored watermarks occupy capacity
	if err := x.Accept(Announcement{ID: "node-d", Address: "https://node-d:9444", Incarnation: 1, Sequence: 1}, "node-d", now); !errors.Is(err, ErrCapacity) {
		t.Fatalf("restored watermarks did not count toward capacity: %v", err)
	}
	// and a strictly newer announcement still revives the peer
	if err := x.Accept(Announcement{ID: "node-b", Address: "https://node-b:9444", Incarnation: 2, Sequence: 1}, "node-b", now); err != nil {
		t.Fatalf("revival by newer incarnation: %v", err)
	}
}

// Restore never merges into a table that already holds state: a merge
// could move a watermark backwards (reopening the replay hole) or push
// past capacity. Both are refused with the table untouched.
func TestRestoreRequiresEmptyTable(t *testing.T) {
	now := time.Now()
	// backwards merge
	x, _ := New(8, time.Second)
	if err := x.Accept(Announcement{ID: "node-b", Address: "https://node-b:9444", Incarnation: 5, Sequence: 9}, "node-b", now); err != nil {
		t.Fatal(err)
	}
	if err := x.Restore(map[string][2]uint64{"node-b": {1, 1}}); err == nil {
		t.Fatal("restore over an existing watermark accepted")
	}
	if wm := x.Watermarks(); wm["node-b"] != [2]uint64{5, 9} {
		t.Fatalf("rejected restore moved the watermark: %v", wm)
	}
	// capacity merge: table holds two of max 2, restore adds two more
	y, _ := New(2, time.Second)
	_ = y.Accept(Announcement{ID: "node-b", Address: "https://node-b:9444", Incarnation: 1, Sequence: 1}, "node-b", now)
	_ = y.Accept(Announcement{ID: "node-c", Address: "https://node-c:9444", Incarnation: 1, Sequence: 1}, "node-c", now)
	if err := y.Restore(map[string][2]uint64{"node-d": {1, 1}, "node-e": {1, 1}}); err == nil {
		t.Fatal("restore past capacity accepted")
	}
	if len(y.Watermarks()) != 2 {
		t.Fatalf("rejected restore changed capacity: %v", y.Watermarks())
	}
}

// Expiry of several peers at once: the returned IDs are sorted too.
func TestExpireReturnsSortedIDs(t *testing.T) {
	x, _ := New(8, time.Second)
	now := time.Unix(1800000000, 0)
	for _, id := range []string{"node-e", "node-b", "node-d", "node-a", "node-c"} {
		if err := x.Accept(Announcement{ID: id, Address: "https://" + id + ":9444", Incarnation: 1, Sequence: 1}, id, now); err != nil {
			t.Fatal(err)
		}
	}
	expired := x.Expire(now.Add(time.Second))
	if len(expired) != 5 || !sort.StringsAreSorted(expired) {
		t.Fatalf("expired IDs not sorted: %v", expired)
	}
	if len(x.Snapshot()) != 0 {
		t.Fatal("peers remained live")
	}
}

// An expired peer's watermark is retained: the old announcement cannot
// make it live again, only a newer one can.
func TestExpiryKeepsWatermarks(t *testing.T) {
	x, _ := New(8, time.Second)
	now := time.Unix(1800000000, 0)
	a := Announcement{ID: "node-b", Address: "https://node-b:9444", Incarnation: 1, Sequence: 5}
	if err := x.Accept(a, "node-b", now); err != nil {
		t.Fatal(err)
	}
	if expired := x.Expire(now.Add(time.Second)); len(expired) != 1 {
		t.Fatalf("expiry: %v", expired)
	}
	// the same old announcement: rejected, no revival
	if err := x.Accept(a, "node-b", now.Add(2*time.Second)); !errors.Is(err, ErrReplay) {
		t.Fatalf("expired replay revived the peer: %v", err)
	}
	if len(x.Snapshot()) != 0 {
		t.Fatal("expired peer is live again")
	}
	// but the watermark is still there
	if wm := x.Watermarks(); wm["node-b"] != [2]uint64{1, 5} {
		t.Fatalf("watermark not retained after expiry: %v", wm)
	}
	// a newer sequence revives
	a.Sequence = 6
	if err := x.Accept(a, "node-b", now.Add(3*time.Second)); err != nil {
		t.Fatalf("revival: %v", err)
	}
	if len(x.Snapshot()) != 1 {
		t.Fatal("revived peer not live")
	}
}

// Larger-incarnation restart: the watermarks survive Restore and outrank
// everything the node said before.
func TestLargerIncarnationRestart(t *testing.T) {
	x, _ := New(8, 3*time.Second)
	now := time.Unix(1800000000, 0)
	a := Announcement{ID: "node-b", Address: "https://node-b:9444", Incarnation: 4, Sequence: 9}
	if err := x.Accept(a, "node-b", now); err != nil {
		t.Fatal(err)
	}
	saved := x.Watermarks()
	y, _ := New(8, 3*time.Second)
	if err := y.Restore(saved); err != nil {
		t.Fatal(err)
	}
	// the restarted node speaks with incarnation 5: strictly newer,
	// accepted even though node-b was never observed live by y.
	restart := Announcement{ID: "node-b", Address: "https://node-b:9444", Incarnation: 5, Sequence: 1}
	if err := y.Accept(restart, "node-b", now.Add(time.Second)); err != nil {
		t.Fatalf("restarted peer: %v", err)
	}
	// anything from its old incarnation is now stale
	if err := y.Accept(a, "node-b", now.Add(2*time.Second)); !errors.Is(err, ErrReplay) {
		t.Fatalf("old incarnation accepted after restart: %v", err)
	}
}
