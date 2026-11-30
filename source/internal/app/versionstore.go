package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"example.edu/6cc545/cw1/internal/syncstate"
)

// versionStore is the durable per-name (Version, WriterID) record of every
// file this node holds — the local side of every comparison. It lives in
// the .sync dot-directory inside the data root: as node-local state it is
// not file content, so Recover skips it and a writer-token PUT can never
// corrupt it. A local write commits the NEXT version above the current one
// with this node as writer; a synced commit records the winner's own
// (Version, WriterID) unchanged.
type versionStore struct {
	path string

	mu     sync.Mutex
	byName map[string]syncstate.Versioned
}

func newVersionStore(dataDir string) *versionStore {
	return &versionStore{path: filepath.Join(dataDir, ".sync", "versions.json"),
		byName: make(map[string]syncstate.Versioned)}
}

// load restores the persisted records; anything invalid fails closed.
func (v *versionStore) load() error {
	b, err := os.ReadFile(v.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // first run
		}
		return fmt.Errorf("version store: %w", err)
	}
	var saved map[string]syncstate.Versioned
	if err := json.Unmarshal(b, &saved); err != nil {
		return fmt.Errorf("version store: %w", err)
	}
	if len(saved) > syncstate.MaxRecords {
		return fmt.Errorf("version store: %d records exceeds the %d bound", len(saved), syncstate.MaxRecords)
	}
	for name, r := range saved {
		if r.Name != name {
			return fmt.Errorf("version store: record %q keyed as %q", r.Name, name)
		}
		if err := r.Validate(); err != nil {
			return fmt.Errorf("version store: %w", err)
		}
	}
	v.mu.Lock()
	v.byName = saved
	v.mu.Unlock()
	return nil
}

// get returns the committed record for one name.
func (v *versionStore) get(name string) (syncstate.Versioned, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	r, ok := v.byName[name]
	return r, ok
}

// commit records one name's version and persists the whole store
// atomically (staging file, then rename), so a crash never leaves a
// half-updated map on disk.
func (v *versionStore) commit(name string, r syncstate.Versioned) error {
	if err := r.Validate(); err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.byName[name] = r
	b, err := json.Marshal(v.byName)
	if err != nil {
		return fmt.Errorf("version store: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(v.path), 0o700); err != nil {
		return fmt.Errorf("version store: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(v.path), "versions-*.json")
	if err != nil {
		return fmt.Errorf("version store: %w", err)
	}
	name2 := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		_ = os.Remove(name2)
		return fmt.Errorf("version store: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name2)
		return fmt.Errorf("version store: %w", err)
	}
	if err := os.Rename(name2, v.path); err != nil {
		_ = os.Remove(name2)
		return fmt.Errorf("version store: %w", err)
	}
	return nil
}

// snapshot returns a detached, name-sorted copy — the local side of a
// comparison — bounded like any catalogue exchange.
func (v *versionStore) snapshot() []syncstate.Versioned {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make([]syncstate.Versioned, 0, len(v.byName))
	for _, r := range v.byName {
		out = append(out, r)
		if len(out) >= syncstate.MaxRecords {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// nextLocal is the version a NEW local write of this name should carry:
// strictly above every version observed for it, with this node as writer.
func (v *versionStore) nextLocal(name string) (uint64, error) {
	cur, ok := v.get(name)
	if !ok {
		return 1, nil
	}
	n, err := syncstate.NextVersion(cur.Version)
	if err != nil {
		return 0, fmt.Errorf("name %q: %w", name, err)
	}
	return n, nil
}
