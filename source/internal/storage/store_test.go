package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
