package state

import (
	"errors"
	"example.edu/6cc545/cw1/internal/model"
	"fmt"
	"sort"
	"sync"
)

var ErrDuplicateName = errors.New("duplicate file name")

// Catalog contains metadata, not mutable file contents. File I/O belongs in CW2.
type Catalog struct {
	mu    sync.RWMutex
	files []model.FileMetadata
}

func NewCatalog() *Catalog { return &Catalog{files: []model.FileMetadata{}} }

// Replace swaps in a new list only if every record is valid and names are
// unique. The candidate is copied first so the caller can't reach the
// catalogue by changing its slice later; a rejected candidate changes nothing.
func (c *Catalog) Replace(input []model.FileMetadata) error {
	next := make([]model.FileMetadata, len(input))
	copy(next, input)
	seen := make(map[string]bool, len(next))
	for i, f := range next {
		if err := f.Validate(); err != nil {
			return fmt.Errorf("file %d: %w", i, err)
		}
		if seen[f.Name] {
			return fmt.Errorf("%w: %q", ErrDuplicateName, f.Name)
		}
		seen[f.Name] = true
	}
	sort.Slice(next, func(i, j int) bool { return next[i].Name < next[j].Name })
	c.mu.Lock()
	c.files = next
	c.mu.Unlock()
	return nil
}

// Add stores one new record if it is valid and its name is not already used.
// The duplicate check and the insert happen under one lock, so two concurrent
// adds of the same name cannot both succeed.
func (c *Catalog) Add(f model.FileMetadata) error {
	if err := f.Validate(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, existing := range c.files {
		if existing.Name == f.Name {
			return fmt.Errorf("%w: %q", ErrDuplicateName, f.Name)
		}
	}
	c.files = append(c.files, f)
	sort.Slice(c.files, func(i, j int) bool { return c.files[i].Name < c.files[j].Name })
	return nil
}

// Set upserts one validated record, replacing any earlier record with the
// same name. Week 7: this is the only way a committed file replaces its
// catalogue entry, inside the same request as the storage commit, so the
// catalogue never advertises a version the store has not accepted.
func (c *Catalog) Set(f model.FileMetadata) error {
	if err := f.Validate(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	replaced := false
	for i := range c.files {
		if c.files[i].Name == f.Name {
			c.files[i] = f
			replaced = true
			break
		}
	}
	if !replaced {
		c.files = append(c.files, f)
	}
	sort.Slice(c.files, func(i, j int) bool { return c.files[i].Name < c.files[j].Name })
	return nil
}

// Get returns the record for one name, if the catalogue holds one.
func (c *Catalog) Get(name string) (model.FileMetadata, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, f := range c.files {
		if f.Name == name {
			return f, true
		}
	}
	return model.FileMetadata{}, false
}

// Snapshot returns a copy the caller may change freely. Never nil.
func (c *Catalog) Snapshot() []model.FileMetadata {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]model.FileMetadata, len(c.files))
	copy(out, c.files)
	return out
}
