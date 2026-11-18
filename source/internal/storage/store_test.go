package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// testSHA is the digest of b as Put expects it: 64 lowercase hex characters.
// (The acceptance file has its own digest helper; this one keeps the ordinary
// suite independent of the acceptance build tag.)
func testSHA(b []byte) string {
	x := sha256.Sum256(b)
	return hex.EncodeToString(x[:])
}

func TestValidateNameAcceptsPortableNames(t *testing.T) {
	for _, n := range []string{"notes.txt", "A_1-b.csv", "x", "0", "v1_2.2026-11-18.log", strings.Repeat("a", 128)} {
		if e := ValidateName(n); e != nil {
			t.Errorf("valid %q: %v", n, e)
		}
	}
}

func TestValidateNameRejectsUnsafeNames(t *testing.T) {
	for _, n := range []string{
		"",                       // empty
		" ",                      // not in the grammar
		".hidden",                // first character not alphanumeric
		"..",                     // same, and traversal
		"../x",                   // separator
		"/etc/passwd",            // absolute path
		"a/b",                    // forward separator
		`a\b`,                    // back separator
		"a..b",                   // ".." inside
		"x.",                     // trailing dot
		"CON",                    // reserved, exact
		"con",                    // reserved, lower case
		"PRN",                    // reserved, upper case
		"prn.dat",                // reserved with extension
		"nul.txt",                // reserved with extension
		"COM0",                   // reserved (current Microsoft list)
		"LPT0",                   // reserved (current Microsoft list)
		"com0",                   // same, lower case
		"lpt0",                   // same, lower case
		"COM1.csv",               // device with extension
		"lpt9",                   // last device name
		"aux.dat",                // reserved with extension
		"x:y",                    // colon is not portable
		"x y",                    // space is not in the grammar
		"café.txt",               // non-ASCII
		"-x",                     // leading hyphen
		"_x",                     // leading underscore
		"x\ty",                   // control character
		strings.Repeat("a", 129), // over the length bound
	} {
		if e := ValidateName(n); e == nil {
			t.Errorf("unsafe %q accepted", n)
		}
	}
}

func TestPutRejectsInvalidClaimsBeforeAnyWork(t *testing.T) {
	dir := t.TempDir()
	s, e := New(dir, 16)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	good := testSHA([]byte("abc"))
	for _, tc := range []struct {
		name string
		size int64
		sha  string
		want error
	}{
		{"bad/name", 1, good, ErrInvalidName},
		{"", 1, good, ErrInvalidName},
		{"ok.txt", -1, good, ErrInvalidClaim},
		{"ok.txt", 17, good, ErrTooLarge},
		{"ok.txt", 3, "zz", ErrInvalidClaim},                    // too short
		{"ok.txt", 3, strings.ToUpper(good), ErrInvalidClaim},   // upper case
		{"ok.txt", 3, strings.Repeat("g", 64), ErrInvalidClaim}, // not hexadecimal
	} {
		_, e := s.Put(ctx, tc.name, strings.NewReader("abc"), tc.size, tc.sha)
		if !errors.Is(e, tc.want) {
			t.Errorf("%q/%d: want %v, got %v", tc.name, tc.size, tc.want, e)
		}
	}

	// A nil reader is a malformed request, not a read failure: it is rejected
	// with the other claims, before any work.
	if _, e := s.Put(ctx, "ok.txt", nil, 3, good); !errors.Is(e, ErrInvalidClaim) {
		t.Errorf("nil reader: want ErrInvalidClaim, got %v", e)
	}

	// A cancelled context is reported before any work starts.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := s.Put(cctx, "ok.txt", strings.NewReader("abc"), 3, good); !errors.Is(e, context.Canceled) {
		t.Errorf("want context.Canceled, got %v", e)
	}

	// None of the rejected requests created anything: every check runs before
	// the first byte is written, so the root is still empty.
	entries, e := os.ReadDir(dir)
	if e != nil {
		t.Fatal(e)
	}
	if len(entries) != 0 {
		t.Fatalf("rejected claims left files behind: %v", entries)
	}
}

// failingReader returns its data once, then fails: a source that breaks part
// way through the body.
type failingReader struct {
	data []byte
	sent bool
}

func (f *failingReader) Read(p []byte) (int, error) {
	if !f.sent {
		f.sent = true
		return copy(p, f.data), nil
	}
	return 0, errors.New("source failed part way through")
}

// cancellingReader returns its data once, then cancels the context and returns
// no data and no error, so the store can only notice the cancellation between
// reads.
type cancellingReader struct {
	data  []byte
	sent  bool
	ctx   context.Context
	reset context.CancelFunc
}

func (c *cancellingReader) Read(p []byte) (int, error) {
	if !c.sent {
		c.sent = true
		return copy(p, c.data), nil
	}
	c.reset()
	return 0, nil
}

func TestPutCommitsVerifiedBytes(t *testing.T) {
	dir := t.TempDir()
	s, e := New(dir, 1024)
	if e != nil {
		t.Fatal(e)
	}
	body := []byte("temperature=18.5\n")
	m, e := s.Put(context.Background(), "notes.txt", bytes.NewReader(body), int64(len(body)), testSHA(body))
	if e != nil {
		t.Fatal(e)
	}
	if m.Name != "notes.txt" || m.Size != int64(len(body)) || m.SHA256 != testSHA(body) {
		t.Fatalf("returned metadata %+v", m)
	}
	got, e := os.ReadFile(filepath.Join(dir, "notes.txt"))
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("stored %q, want %q", got, body)
	}
	// No temporary file is left behind by a successful commit.
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("unexpected files in the root: %v", entries)
	}
}

func TestPutZeroByteFileCommits(t *testing.T) {
	dir := t.TempDir()
	s, e := New(dir, 1024)
	if e != nil {
		t.Fatal(e)
	}
	// A zero-byte claim is valid: its digest is the digest of no bytes, not
	// an empty string.
	empty := testSHA(nil)
	m, e := s.Put(context.Background(), "empty.txt", strings.NewReader(""), 0, empty)
	if e != nil {
		t.Fatal(e)
	}
	if m.Size != 0 || m.SHA256 != empty {
		t.Fatalf("returned metadata %+v", m)
	}
	got, e := os.ReadFile(filepath.Join(dir, "empty.txt"))
	if e != nil {
		t.Fatal(e)
	}
	if len(got) != 0 {
		t.Fatalf("stored %d bytes, want 0", len(got))
	}
}

func TestPutAtExactLimit(t *testing.T) {
	dir := t.TempDir()
	s, e := New(dir, 16)
	if e != nil {
		t.Fatal(e)
	}
	// Size equal to the configured maximum is accepted; one byte more is
	// rejected by the claim checks (TestPutRejectsInvalidClaimsBeforeAnyWork).
	sixteen := []byte(strings.Repeat("a", 16))
	if _, e := s.Put(context.Background(), "full.txt", bytes.NewReader(sixteen), 16, testSHA(sixteen)); e != nil {
		t.Fatal(e)
	}
}

func TestPutReplacesCommittedFile(t *testing.T) {
	dir := t.TempDir()
	s, e := New(dir, 1024)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	oldBody := []byte("old")
	newBody := []byte("completely new")
	if _, e := s.Put(ctx, "same.txt", bytes.NewReader(oldBody), int64(len(oldBody)), testSHA(oldBody)); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Put(ctx, "same.txt", bytes.NewReader(newBody), int64(len(newBody)), testSHA(newBody)); e != nil {
		t.Fatal(e)
	}
	got, e := os.ReadFile(filepath.Join(dir, "same.txt"))
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(got, newBody) {
		t.Fatalf("stored %q, want %q", got, newBody)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("unexpected files in the root: %v", entries)
	}
}

func TestPutFailedVerificationPreservesCommittedFile(t *testing.T) {
	dir := t.TempDir()
	s, e := New(dir, 1024)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	old := []byte("old")
	if _, e := s.Put(ctx, "safe.txt", bytes.NewReader(old), int64(len(old)), testSHA(old)); e != nil {
		t.Fatal(e)
	}
	cases := []struct {
		name string
		r    io.Reader
		size int64
		sha  string
		want error
	}{
		// short body: 2 of 3 claimed bytes
		{"short", bytes.NewReader([]byte("ab")), 3, testSHA(old), ErrIntegrity},
		// extra byte: 4 bytes arrive against a claim of 3
		{"extra", bytes.NewReader([]byte("abcd")), 3, testSHA([]byte("abc")), ErrIntegrity},
		// well-formed claim, wrong digest for the arriving bytes
		{"digest", bytes.NewReader(old), 3, testSHA([]byte("new")), ErrIntegrity},
		// the source fails part way through
		{"reader", &failingReader{data: old}, 3, testSHA(old), nil},
	}
	for _, tc := range cases {
		_, e := s.Put(ctx, "safe.txt", tc.r, tc.size, tc.sha)
		if e == nil || (tc.want != nil && !errors.Is(e, tc.want)) {
			t.Errorf("%s: want %v, got %v", tc.name, tc.want, e)
		}
		got, e := os.ReadFile(filepath.Join(dir, "safe.txt"))
		if e != nil {
			t.Fatal(e)
		}
		if !bytes.Equal(got, old) {
			t.Fatalf("%s: failed write changed the committed file to %q", tc.name, got)
		}
	}
	// Every failed attempt removed its temporary file.
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("temporary files leaked: %v", entries)
	}
}

func TestPutCancelledDuringStreaming(t *testing.T) {
	dir := t.TempDir()
	s, e := New(dir, 1024)
	if e != nil {
		t.Fatal(e)
	}
	ctx, reset := context.WithCancel(context.Background())
	defer reset()
	body := []byte("hello")
	r := &cancellingReader{data: body, ctx: ctx, reset: reset}
	// The first read delivers all five claimed bytes; the second read cancels
	// the context, so the store must abort between reads, not commit.
	if _, e := s.Put(ctx, "x.txt", r, int64(len(body)), testSHA(body)); !errors.Is(e, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", e)
	}
	// Cancellation before the commit boundary leaves no file and no temporary.
	entries, e := os.ReadDir(dir)
	if e != nil {
		t.Fatal(e)
	}
	if len(entries) != 0 {
		t.Fatalf("cancellation left files behind: %v", entries)
	}
}

func TestOpenKeepsOneVersionAcrossReplacement(t *testing.T) {
	dir := t.TempDir()
	s, e := New(dir, 1024)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	oldBody := []byte("first version")
	if _, e := s.Put(ctx, "doc.txt", bytes.NewReader(oldBody), int64(len(oldBody)), testSHA(oldBody)); e != nil {
		t.Fatal(e)
	}

	// Open the committed version, then replace the file underneath.
	r, m, e := s.Open("doc.txt")
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	if m.Size != int64(len(oldBody)) || m.SHA256 != testSHA(oldBody) {
		t.Fatalf("metadata %+v does not describe the first version", m)
	}
	newBody := []byte("second version, longer than the first")
	if _, e := s.Put(ctx, "doc.txt", bytes.NewReader(newBody), int64(len(newBody)), testSHA(newBody)); e != nil {
		t.Fatal(e)
	}

	// The reader serves its own copy of the version it was opened against:
	// Open reads the bytes while holding the read lock and returns a bounded
	// copy, so the replacement underneath cannot change what this reader
	// serves — on any platform, since no file handle outlives the call.
	got, e := io.ReadAll(r)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(got, oldBody) {
		t.Fatalf("open handle served %q, want the first version", got)
	}
	if m.Size != int64(len(got)) || m.SHA256 != testSHA(got) {
		t.Fatal("metadata does not match the bytes the handle serves")
	}

	// A fresh open sees the replacement.
	r2, m2, e := s.Open("doc.txt")
	if e != nil {
		t.Fatal(e)
	}
	defer r2.Close()
	got2, _ := io.ReadAll(r2)
	if !bytes.Equal(got2, newBody) || m2.SHA256 != testSHA(newBody) {
		t.Fatalf("fresh open served %q, want the second version", got2)
	}
}

func TestOpenRejectsUnsafeAndMissingNames(t *testing.T) {
	dir := t.TempDir()
	s, e := New(dir, 1024)
	if e != nil {
		t.Fatal(e)
	}
	// Reading validates exactly as writing, so a temporary file can never be
	// opened, and traversal cannot escape the root.
	for _, n := range []string{"", "a/b", "../x", ".tmp-1234567"} {
		if _, _, e := s.Open(n); !errors.Is(e, ErrInvalidName) {
			t.Errorf("Open(%q): want ErrInvalidName, got %v", n, e)
		}
	}
	if _, _, e := s.Open("missing.txt"); !errors.Is(e, os.ErrNotExist) {
		t.Errorf("absent file: want os.ErrNotExist, got %v", e)
	}
}

func TestOpenDetectsOnDiskCorruption(t *testing.T) {
	dir := t.TempDir()
	s, e := New(dir, 1024)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	body := []byte("hello")
	if _, e := s.Put(ctx, "notes.txt", bytes.NewReader(body), int64(len(body)), testSHA(body)); e != nil {
		t.Fatal(e)
	}
	// Same length, different content: only the digest check catches it.
	if e := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("HELLO"), 0o600); e != nil {
		t.Fatal(e)
	}
	if _, _, e := s.Open("notes.txt"); !errors.Is(e, ErrIntegrity) {
		t.Fatalf("want ErrIntegrity for changed content, got %v", e)
	}
	// Truncation: the size check catches it.
	if e := os.WriteFile(filepath.Join(dir, "notes.txt"), body[:2], 0o600); e != nil {
		t.Fatal(e)
	}
	if _, _, e := s.Open("notes.txt"); !errors.Is(e, ErrIntegrity) {
		t.Fatalf("want ErrIntegrity for a truncated file, got %v", e)
	}
	// A committed file removed behind the store's back is an integrity error
	// too, reported without the path.
	if e := os.Remove(filepath.Join(dir, "notes.txt")); e != nil {
		t.Fatal(e)
	}
	if _, _, e := s.Open("notes.txt"); !errors.Is(e, ErrIntegrity) {
		t.Fatalf("want ErrIntegrity for a missing committed file, got %v", e)
	}
}

// TestConcurrentReadersAndWriters starts writers and dedicated readers
// together. Each writer replaces one shared name several times and writes its
// own independently-named file; the readers keep opening the shared name for
// as long as the writers run, so reads genuinely overlap renames instead of
// landing once, straight after a write. (One read per worker caught a rename
// and map update split across two locks but rarely caught the read lock
// released before the file is opened; continuous readers do, and the measured
// detection rates are in the fault-injection evidence.) Every read is checked
// at the content level: metadata must match the bytes, and the bytes must be
// one of the known complete versions — never a mix or a truncation.
func TestConcurrentReadersAndWriters(t *testing.T) {
	dir := t.TempDir()
	s, e := New(dir, 4096)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	const writers = 16
	const rounds = 32
	const readers = 64

	shared := make([][]byte, writers*rounds)
	known := make(map[string]bool, len(shared))
	for i := range shared {
		// Bodies of varying length, from a short header up to near the
		// 4096-byte store limit, so a torn version shows up as a size
		// mismatch as well as a digest mismatch.
		body := fmt.Sprintf("shared body %03d, round %02d: ", i, i%rounds)
		body += strings.Repeat("x", 100+(i*37)%3800-len(body))
		shared[i] = []byte(body)
		known[body] = true
	}

	start := make(chan struct{})
	done := make(chan struct{})
	var writerWG, readerWG sync.WaitGroup

	for r := 0; r < readers; r++ {
		readerWG.Add(1)
		go func(id int) {
			defer readerWG.Done()
			<-start
			for {
				select {
				case <-done:
					return
				default:
				}
				rc, m, e := s.Open("shared.txt")
				if e != nil {
					if errors.Is(e, os.ErrNotExist) {
						continue // before the first write lands
					}
					t.Errorf("reader %d open: %v", id, e)
					return
				}
				b, e := io.ReadAll(rc)
				rc.Close()
				if e != nil {
					t.Errorf("reader %d read: %v", id, e)
					return
				}
				if int64(len(b)) != m.Size || testSHA(b) != m.SHA256 {
					t.Errorf("reader %d: mixed or truncated content (metadata says %d bytes, read %d)", id, m.Size, len(b))
					return
				}
				if !known[string(b)] {
					t.Errorf("reader %d: unknown content %q", id, b)
					return
				}
			}
		}(r)
	}

	for i := 0; i < writers; i++ {
		writerWG.Add(1)
		go func(i int) {
			defer writerWG.Done()
			<-start
			for r := 0; r < rounds; r++ {
				body := shared[i*rounds+r]
				if _, e := s.Put(ctx, "shared.txt", bytes.NewReader(body), int64(len(body)), testSHA(body)); e != nil {
					t.Errorf("writer %d put: %v", i, e)
					return
				}
			}
			// An independently-owned name: only this goroutine writes it.
			ownName := fmt.Sprintf("own-%02d.txt", i)
			ownBody := []byte(fmt.Sprintf("own body %02d", i))
			if _, e := s.Put(ctx, ownName, bytes.NewReader(ownBody), int64(len(ownBody)), testSHA(ownBody)); e != nil {
				t.Errorf("writer %d own put: %v", i, e)
				return
			}
			rc, m, e := s.Open(ownName)
			if e != nil {
				t.Errorf("writer %d own open: %v", i, e)
				return
			}
			got, _ := io.ReadAll(rc)
			rc.Close()
			if !bytes.Equal(got, ownBody) || m.Size != int64(len(ownBody)) || m.SHA256 != testSHA(ownBody) {
				t.Errorf("writer %d: own file returned %q, want %q", i, got, ownBody)
			}
		}(i)
	}
	close(start)
	writerWG.Wait()
	close(done)
	readerWG.Wait()
}

// TestCancellationDoesNotLeaveTheLockHeld cancels a Put during streaming and
// then proves the store is still usable. In the current design the cancelled
// stream never takes the lock at all (it is only held around the rename), so
// this is a guard against future changes rather than the proof of a tricky
// path. The follow-up Put runs in a goroutine behind a short deadline, so a
// held lock fails the test quickly instead of hanging it.
func TestCancellationDoesNotLeaveTheLockHeld(t *testing.T) {
	dir := t.TempDir()
	s, e := New(dir, 1024)
	if e != nil {
		t.Fatal(e)
	}
	ctx, reset := context.WithCancel(context.Background())
	defer reset()
	body := []byte("hello")
	r := &cancellingReader{data: body, ctx: ctx, reset: reset}
	if _, e := s.Put(ctx, "cancelled.txt", r, int64(len(body)), testSHA(body)); !errors.Is(e, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", e)
	}

	// The cancelled write held no lock: ordinary work still completes, and it
	// must complete quickly, not just eventually.
	after := []byte("after")
	written := make(chan error, 1)
	go func() {
		_, e := s.Put(context.Background(), "after.txt", bytes.NewReader(after), int64(len(after)), testSHA(after))
		written <- e
	}()
	select {
	case e := <-written:
		if e != nil {
			t.Fatalf("store unusable after cancellation: %v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a cancelled operation left the lock held")
	}
	rc, m, e := s.Open("after.txt")
	if e != nil {
		t.Fatalf("store unusable after cancellation: %v", e)
	}
	rc.Close()
	if m.Size != int64(len(after)) {
		t.Fatalf("unexpected metadata %+v", m)
	}
}

// TestCommitHookRunsUnderTheLock proves, deterministically, that the commit
// hook executes inside the store's write-lock critical section: while the
// hook is blocked, a reader must not see the file. If the hook were moved
// outside the lock, Snapshot would return immediately with the committed
// entry, and this test would fail on every run rather than rarely.
func TestCommitHookRunsUnderTheLock(t *testing.T) {
	s, e := New(t.TempDir(), 1024)
	if e != nil {
		t.Fatal(e)
	}
	inside := make(chan struct{})
	release := make(chan struct{})
	s.SetCommitHook(func(m Metadata) {
		close(inside)
		<-release
	})
	committed := make(chan error, 1)
	go func() {
		body := "hello"
		_, _, e := s.PutReport(context.Background(), "locked.txt", strings.NewReader(body), 5, testSHA([]byte(body)))
		committed <- e
	}()
	<-inside
	snapDone := make(chan int, 1)
	go func() {
		list, _ := s.Snapshot()
		snapDone <- len(list)
	}()
	select {
	case n := <-snapDone:
		t.Fatalf("Snapshot returned (%d entries) while the hook was still inside the commit", n)
	case <-time.After(200 * time.Millisecond):
		// Still blocked: the hook holds the write lock.
	}
	close(release)
	if e := <-committed; e != nil {
		t.Fatal(e)
	}
	// After the commit completes, the file is visible.
	list, _ := s.Snapshot()
	if len(list) != 1 || list[0].Name != "locked.txt" {
		t.Fatalf("snapshot after commit = %+v", list)
	}
}

func TestSnapshotIsSortedDetachedCopy(t *testing.T) {
	dir := t.TempDir()
	s, e := New(dir, 1024)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	for _, n := range []string{"c.txt", "a.txt", "b.txt"} {
		body := []byte(n)
		if _, e := s.Put(ctx, n, bytes.NewReader(body), int64(len(body)), testSHA(body)); e != nil {
			t.Fatal(e)
		}
	}
	list, e := s.Snapshot()
	if e != nil {
		t.Fatal(e)
	}
	if len(list) != 3 || list[0].Name != "a.txt" || list[1].Name != "b.txt" || list[2].Name != "c.txt" {
		t.Fatalf("snapshot not sorted by name: %+v", list)
	}
	// Mutating the returned slice must not reach the store.
	list[0].Name = "changed"
	again, _ := s.Snapshot()
	if again[0].Name != "a.txt" {
		t.Fatalf("snapshot aliases internal state: %+v", again)
	}
}
