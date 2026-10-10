package state

import (
	"testing"

	"example.edu/6cc545/cw1/internal/model"
)

func TestCatalogReplaceAndSnapshot(t *testing.T) {
	c := NewCatalog()
	files := []model.FileMetadata{
		{Name: "beta.txt", Size: 10, SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", ModifiedUnix: 1},
		{Name: "alpha.txt", Size: 20, SHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", ModifiedUnix: 2},
	}
	if err := c.Replace(files); err != nil {
		t.Fatal(err)
	}
	snap := c.Snapshot()
	if snap[0].Name != "alpha.txt" || snap[1].Name != "beta.txt" {
		t.Errorf("not sorted by name: %v", snap)
	}
	// Mutating the snapshot must not affect the catalog
	snap[0] = model.FileMetadata{Name: "bad"}
	snap2 := c.Snapshot()
	if snap2[0].Name != "alpha.txt" {
		t.Error("catalog mutated through snapshot")
	}
}

func TestCatalogRejectsDuplicateNames(t *testing.T) {
	c := NewCatalog()
	files := []model.FileMetadata{
		{Name: "a.txt", Size: 1, SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", ModifiedUnix: 0},
		{Name: "a.txt", Size: 2, SHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", ModifiedUnix: 0},
	}
	if err := c.Replace(files); err == nil {
		t.Fatal("duplicate names accepted")
	}
}

func TestCatalogPreservesOldDataOnBadReplace(t *testing.T) {
	c := NewCatalog()
	good := []model.FileMetadata{
		{Name: "keep.txt", Size: 1, SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", ModifiedUnix: 0},
	}
	c.Replace(good)
	bad := []model.FileMetadata{
		{Name: "bad.txt", Size: -1, SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", ModifiedUnix: 0},
	}
	if err := c.Replace(bad); err == nil {
		t.Fatal("bad replace should have failed")
	}
	snap := c.Snapshot()
	if len(snap) != 1 || snap[0].Name != "keep.txt" {
		t.Error("old data was lost after rejected replace")
	}
}
