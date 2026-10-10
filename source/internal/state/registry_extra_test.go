package state

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/model"
)

func TestRegistryEmptySnapshotIsNotNil(t *testing.T) {
	if snap := NewRegistry().Snapshot(); snap == nil || len(snap) != 0 {
		t.Fatalf("empty registry snapshot = %#v", snap)
	}
}

func TestRegistryDuplicateKeepsOriginal(t *testing.T) {
	r := NewRegistry()
	first := model.Peer{ID: "node-b", HTTPAddress: "127.0.0.1:8082", Status: model.PeerUnknown}
	if err := r.Add(first); err != nil {
		t.Fatal(err)
	}
	second := first
	second.HTTPAddress = "127.0.0.1:9999"
	if err := r.Add(second); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate: got %v, want ErrDuplicate", err)
	}
	if got, _ := r.Get("node-b"); got.HTTPAddress != "127.0.0.1:8082" {
		t.Fatalf("duplicate overwrote the original: %+v", got)
	}
}

func TestRegistryRejectsSelf(t *testing.T) {
	r := NewRegistry()
	r.SetSelf("node-a")
	p := model.Peer{ID: "node-a", HTTPAddress: "127.0.0.1:8081", Status: model.PeerUnknown}
	if err := r.Add(p); !errors.Is(err, ErrSelf) {
		t.Fatalf("self-reference: got %v, want ErrSelf", err)
	}
	if len(r.Snapshot()) != 0 {
		t.Fatal("rejected self-reference was stored")
	}
}

func TestRegistrySetsRecordedTime(t *testing.T) {
	r := NewRegistry()
	r.now = func() time.Time { return time.Unix(1700000000, 0) }
	if err := r.Add(model.Peer{ID: "node-b", HTTPAddress: "127.0.0.1:8082", Status: model.PeerUnknown, RecordedUnix: 42}); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.Get("node-b"); got.RecordedUnix != 1700000000 {
		t.Fatalf("recorded_unix = %d, want the registry's clock, not the caller's value", got.RecordedUnix)
	}
}

// The supplied concurrent test uses different IDs. Here every writer races
// for the same ID: exactly one may win, and every other must see a duplicate.
func TestRegistryConcurrentAddSameID(t *testing.T) {
	r := NewRegistry()
	var wg sync.WaitGroup
	// Atomic: with a broken Add several goroutines win at once, and a plain
	// counter would race and could lose the extra wins it exists to count.
	var wins, dups atomic.Int32
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := model.Peer{ID: "node-b", HTTPAddress: "127.0.0.1:8082", Status: model.PeerUnknown}
			switch err := r.Add(p); {
			case err == nil:
				wins.Add(1)
			case errors.Is(err, ErrDuplicate):
				dups.Add(1)
			}
		}()
	}
	wg.Wait()
	if w, d := wins.Load(), dups.Load(); w != 1 || d != 63 {
		t.Errorf("wins=%d duplicates=%d, want 1 and 63", w, d)
	}
}
