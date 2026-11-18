package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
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
		"nul.txt",                // reserved with extension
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

	// The exact limit is accepted on the claiming side: size equal to the
	// maximum passes the checks, and only the Task 7.3 TODO remains.
	sixteen := strings.Repeat("a", 16)
	if _, e := s.Put(ctx, "ok.txt", strings.NewReader(sixteen), 16, testSHA([]byte(sixteen))); !errors.Is(e, ErrNotImplemented) {
		t.Errorf("size at the limit should pass the claim checks, got %v", e)
	}

	// A zero-byte claim is valid: its digest is the digest of no bytes.
	// Task 7.3 replaces ErrNotImplemented here with a successful commit.
	if _, e := s.Put(ctx, "empty.txt", strings.NewReader(""), 0, testSHA(nil)); !errors.Is(e, ErrNotImplemented) {
		t.Errorf("zero-byte claim should pass validation, got %v", e)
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
