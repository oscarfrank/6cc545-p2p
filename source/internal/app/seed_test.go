package app

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"example.edu/6cc545/cw1/internal/state"
)

// The seed fixtures claim to describe the synthetic files under testdata.
// Check the claim through the real loader, so the metadata can't drift from
// the bytes.
func TestSeedFixturesMatchFiles(t *testing.T) {
	for node, want := range map[string][]string{
		"node-a": {"alpha.txt"},
		"node-b": {"diagram.txt", "notes.txt"},
	} {
		c := state.NewCatalog()
		if err := loadSeed(c, filepath.Join("../../testdata", node+"-files.json")); err != nil {
			t.Fatalf("%s: %v", node, err)
		}
		got := c.Snapshot()
		if len(got) != len(want) {
			t.Fatalf("%s: %d files, want %d", node, len(got), len(want))
		}
		for i, f := range got {
			if f.Name != want[i] {
				t.Errorf("%s: file %d is %q, want %q (sorted by name)", node, i, f.Name, want[i])
			}
			data, err := os.ReadFile(filepath.Join("../../testdata", node, f.Name))
			if err != nil {
				t.Errorf("%s: %s has no file: %v", node, f.Name, err)
				continue
			}
			sum := sha256.Sum256(data)
			if f.Size != int64(len(data)) || f.SHA256 != hex.EncodeToString(sum[:]) {
				t.Errorf("%s: %s metadata does not match its bytes", node, f.Name)
			}
		}
	}
}

func TestBadSeedLeavesCatalogueEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seed.json")
	bad := `[{"name":"ok.txt","size":1,"sha256":"` + hex.EncodeToString(make([]byte, 32)) + `"},{"name":"../escape","size":1,"sha256":"x"}]`
	if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	c := state.NewCatalog()
	if err := loadSeed(c, path); err == nil {
		t.Fatal("invalid seed accepted")
	}
	if n := len(c.Snapshot()); n != 0 {
		t.Fatalf("rejected seed left %d records", n)
	}
}
