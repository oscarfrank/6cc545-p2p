package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// shaOf is a local digest helper with a name that cannot collide with the
// acceptance-tagged files' digest, so the plain and acceptance builds never
// redeclare it.
func shaOf(b []byte) string {
	x := sha256.Sum256(b)
	return hex.EncodeToString(x[:])
}

// A second Store over the same root is what a restart looks like to the
// store: the index starts empty and Recover rebuilds it from disk.
func TestRecoverServesCommittedFilesAfterRestart(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir, 1024)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte("persist")
	if _, e := s.Put(context.Background(), "keep.txt", bytes.NewReader(body), int64(len(body)), shaOf(body)); e != nil {
		t.Fatal(e)
	}
	s2, err := New(dir, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if e := s2.Recover(context.Background()); e != nil {
		t.Fatal(e)
	}
	r, m, e := s2.Open("keep.txt")
	if e != nil {
		t.Fatalf("recovered file not served: %v", e)
	}
	defer r.Close()
	got, _ := io.ReadAll(r)
	if !bytes.Equal(got, body) || m.SHA256 != shaOf(body) || m.Size != int64(len(body)) {
		t.Fatalf("recovery changed the committed file: %q %v", got, m)
	}
	// The 201/200 fact is part of what a restart must not lose: the name
	// existed before, so uploading it again is a replacement.
	next := []byte("persist twice")
	_, created, e := s2.PutReport(context.Background(), "keep.txt", bytes.NewReader(next), int64(len(next)), shaOf(next))
	if e != nil {
		t.Fatal(e)
	}
	if created {
		t.Fatal("re-upload after recovery answered created, not replaced")
	}
}

func TestRecoverTwiceIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir, 1024)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"a.txt", "b.txt"} {
		if _, e := s.Put(context.Background(), n, bytes.NewReader([]byte(n)), int64(len(n)), shaOf([]byte(n))); e != nil {
			t.Fatal(e)
		}
	}
	s2, err := New(dir, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if e := s2.Recover(context.Background()); e != nil {
		t.Fatal(e)
	}
	if e := s2.Recover(context.Background()); e != nil {
		t.Fatal(e)
	}
	snap, e := s2.Snapshot()
	if e != nil {
		t.Fatal(e)
	}
	if len(snap) != 2 {
		t.Fatalf("second recover changed the index: %v", snap)
	}
}

func TestRecoverRemovesAbandonedTemporaries(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if _, e := s.Put(context.Background(), "keep.txt", bytes.NewReader([]byte("x")), 1, shaOf([]byte("x"))); e != nil {
		t.Fatal(e)
	}
	// What a crash mid-write leaves behind: a private temporary.
	if e := os.WriteFile(filepath.Join(dir, ".tmp-abandoned"), []byte("half"), 0o600); e != nil {
		t.Fatal(e)
	}
	s2, err := New(dir, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if e := s2.Recover(context.Background()); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(filepath.Join(dir, ".tmp-abandoned")); !os.IsNotExist(e) {
		t.Fatalf("abandoned temporary still present: %v", e)
	}
	if _, _, e := s2.Open("keep.txt"); e != nil {
		t.Fatalf("committed file lost: %v", e)
	}
}

// The store root is t.TempDir() exactly as the node will see a volume: no
// EvalSymlinks, so the store's own path form is what error checks see.
// The symlink points at a committed file inside the same root — a
// traversal-free link — and recovery must still skip it rather than serve
// the target under two names.
func TestRecoverRejectsSymlinks(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if _, e := s.Put(context.Background(), "real.txt", bytes.NewReader([]byte("real")), 4, shaOf([]byte("real"))); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink("real.txt", filepath.Join(dir, "link.txt")); e != nil {
		t.Fatal(e)
	}
	s2, err := New(dir, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if e := s2.Recover(context.Background()); e != nil {
		t.Fatal(e)
	}
	if _, _, e := s2.Open("link.txt"); e == nil {
		t.Fatal("recovery served a symlinked name")
	}
	snap, e := s2.Snapshot()
	if e != nil {
		t.Fatal(e)
	}
	if len(snap) != 1 || snap[0].Name != "real.txt" {
		t.Fatalf("symlink changed the index: %v", snap)
	}
	if _, _, e := s2.Open("real.txt"); e != nil {
		t.Fatalf("real file lost behind the symlink: %v", e)
	}
}

func TestRecoverSkipsOversizedAndForeignEntries(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if _, e := s.Put(context.Background(), "ok.txt", bytes.NewReader([]byte("hello")), 5, shaOf([]byte("hello"))); e != nil {
		t.Fatal(e)
	}
	// Changed on disk behind the store: same length, different bytes.
	// After a restart the bytes on disk are the only truth — the old
	// metadata map lived in memory — so recovery serves what is there,
	// with the digest measured from those bytes.
	if e := os.WriteFile(filepath.Join(dir, "ok.txt"), []byte("HELLO"), 0o600); e != nil {
		t.Fatal(e)
	}
	// A foreign file over the store limit.
	if e := os.WriteFile(filepath.Join(dir, "big.txt"), make([]byte, 2048), 0o600); e != nil {
		t.Fatal(e)
	}
	// A name Put would never have accepted.
	if e := os.WriteFile(filepath.Join(dir, "bad name.txt"), []byte("x"), 0o600); e != nil {
		t.Fatal(e)
	}
	// A directory inside the root.
	if e := os.Mkdir(filepath.Join(dir, "subdir"), 0o700); e != nil {
		t.Fatal(e)
	}
	s2, err := New(dir, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if e := s2.Recover(context.Background()); e != nil {
		t.Fatal(e)
	}
	snap, e := s2.Snapshot()
	if e != nil {
		t.Fatal(e)
	}
	if len(snap) != 1 || snap[0].Name != "ok.txt" {
		t.Fatalf("recovery kept the wrong entries: %v", snap)
	}
	if snap[0].SHA256 != shaOf([]byte("HELLO")) {
		t.Fatalf("recovery did not measure the digest from disk: %v", snap[0])
	}
	for _, n := range []string{"big.txt", "bad name.txt", "subdir"} {
		if _, _, e := s2.Open(n); e == nil {
			t.Fatalf("%s served after being skipped", n)
		}
	}
}

func TestRecoverRespectsContext(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir, 1024)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if e := s.Recover(ctx); e == nil {
		t.Fatal("cancelled context: recover should report it")
	}
}
