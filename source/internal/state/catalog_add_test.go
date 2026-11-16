package state

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"example.edu/6cc545/cw1/internal/model"
)

func fileMeta(name string, size int64) model.FileMetadata {
	return model.FileMetadata{
		Name:         name,
		Size:         size,
		SHA256:       strings.Repeat("a", 64),
		ModifiedUnix: 1700000000,
	}
}

func TestCatalogAddKeepsSortedOrder(t *testing.T) {
	c := NewCatalog()
	if err := c.Add(fileMeta("b.txt", 2)); err != nil {
		t.Fatal(err)
	}
	if err := c.Add(fileMeta("a.txt", 1)); err != nil {
		t.Fatal(err)
	}
	snap := c.Snapshot()
	if len(snap) != 2 || snap[0].Name != "a.txt" || snap[1].Name != "b.txt" {
		t.Fatalf("snapshot = %+v", snap)
	}
}

func TestCatalogAddRejectsDuplicateName(t *testing.T) {
	c := NewCatalog()
	first := fileMeta("a.txt", 1)
	if err := c.Add(first); err != nil {
		t.Fatal(err)
	}
	second := fileMeta("a.txt", 2)
	if err := c.Add(second); !errors.Is(err, ErrDuplicateName) {
		t.Fatalf("second add = %v", err)
	}
	snap := c.Snapshot()
	if len(snap) != 1 || snap[0] != first {
		t.Fatalf("catalogue = %+v, want the first record only", snap)
	}
}

func TestCatalogAddRejectsInvalidRecord(t *testing.T) {
	c := NewCatalog()
	bad := fileMeta("a.txt", 1)
	bad.SHA256 = "not-a-hash"
	err := c.Add(bad)
	var ve *model.ValidationError
	if !errors.As(err, &ve) || ve.Field != "sha256" {
		t.Fatalf("add = %v", err)
	}
	if snap := c.Snapshot(); len(snap) != 0 {
		t.Fatalf("catalogue = %+v, want empty", snap)
	}
}

func TestCatalogConcurrentAddSameName(t *testing.T) {
	c := NewCatalog()
	var wg sync.WaitGroup
	var wins, dups atomic.Int32
	record := fileMeta("a.txt", 1)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch err := c.Add(record); {
			case err == nil:
				wins.Add(1)
			case errors.Is(err, ErrDuplicateName):
				dups.Add(1)
			default:
				t.Errorf("add: %v", err)
			}
		}()
	}
	wg.Wait()
	if w, d := wins.Load(), dups.Load(); w != 1 || d != 31 {
		t.Fatalf("wins=%d duplicates=%d, want 1 and 31", w, d)
	}
	if snap := c.Snapshot(); len(snap) != 1 || snap[0] != record {
		t.Fatalf("catalogue = %+v", snap)
	}
}
