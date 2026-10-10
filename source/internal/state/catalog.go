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

// Snapshot returns a copy the caller may change freely. Never nil.
func (c *Catalog) Snapshot() []model.FileMetadata {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]model.FileMetadata, len(c.files))
	copy(out, c.files)
	return out
}
