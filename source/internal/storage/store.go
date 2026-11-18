// Package storage is an assessed single-process local file store wireframe.
package storage

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var ErrNotImplemented = errors.New("TODO W07: storage not implemented")
var ErrInvalidName = errors.New("invalid portable file name")
var ErrIntegrity = errors.New("size or SHA-256 mismatch")
var ErrTooLarge = errors.New("file exceeds configured limit")

// ErrInvalidClaim reports a malformed declaration (negative size, bad digest
// text, nil reader). It is kept apart from ErrIntegrity on purpose: a claim
// is what the caller says, so the HTTP route can answer 400, while
// ErrIntegrity means well-formed expectations that the arriving bytes failed
// to match.
var ErrInvalidClaim = errors.New("invalid size or SHA-256 claim")

type Metadata struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}
type Store struct {
	mu       sync.RWMutex
	root     string
	maxBytes int64
	files    map[string]Metadata
}

// New is supplied directory allocation, not a persistence/recovery implementation.
// The directory must be owned exclusively by this process and not attacker-writable.
// Task 8.6 adds recovery of committed files after a restart.
func New(root string, maxBytes int64) (*Store, error) {
	if root == "" || maxBytes < 1 {
		return nil, errors.New("root and positive maxBytes required")
	}
	abs, e := filepath.Abs(root)
	if e != nil {
		return nil, e
	}
	if e = os.MkdirAll(abs, 0700); e != nil {
		return nil, e
	}
	info, e := os.Lstat(abs)
	if e != nil {
		return nil, e
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("root must be a directory, not a symlink")
	}
	return &Store{root: abs, maxBytes: maxBytes, files: make(map[string]Metadata)}, nil
}

// reservedBasenames are names Windows refuses even with an extension, so a
// file stored under one could not be moved between platforms unchanged. The
// list follows Microsoft's "Naming Files, Paths, and Namespaces"
// (learn.microsoft.com): CON, PRN, AUX, NUL, COM0-COM9, LPT0-LPT9. The
// same page also reserves the superscript COM¹-³ and LPT¹-³, which cannot
// occur here because the grammar is ASCII-only.
var reservedBasenames = func() map[string]bool {
	m := map[string]bool{"con": true, "prn": true, "aux": true, "nul": true, "com0": true, "lpt0": true}
	for i := 1; i <= 9; i++ {
		m[fmt.Sprintf("com%d", i)] = true
		m[fmt.Sprintf("lpt%d", i)] = true
	}
	return m
}()

// ValidateName is the single gate for anything that will have bytes on disk.
// The rule is deliberately narrower than model.ValidFileName (ASCII only,
// alphanumeric first character). It does not close the catalogue yet: POST
// /v1/files and the seed files still add records under the model rule, so a
// name such as CON.txt can sit in the catalogue today; Task 7.6 restricts
// local catalogue entries to successful Puts, which is what makes every
// entry storable. A name is an identifier, never a path; nothing is
// normalised or silently corrected, because two distinct inputs must not map
// to one accepted name.
func ValidateName(name string) error {
	if len(name) < 1 || len(name) > 128 {
		return fmt.Errorf("%w: name length must be 1-128 bytes", ErrInvalidName)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
		default:
			return fmt.Errorf("%w: byte %#x is not portable ASCII", ErrInvalidName, c)
		}
	}
	first := name[0]
	if !(first >= 'a' && first <= 'z' || first >= 'A' && first <= 'Z' || first >= '0' && first <= '9') {
		return fmt.Errorf("%w: first character must be a letter or digit", ErrInvalidName)
	}
	if strings.Contains(name, "..") {
		return fmt.Errorf("%w: name contains \"..\"", ErrInvalidName)
	}
	if name[len(name)-1] == '.' {
		return fmt.Errorf("%w: name ends with a dot", ErrInvalidName)
	}
	base, _, _ := strings.Cut(name, ".")
	if reservedBasenames[strings.ToLower(base)] {
		return fmt.Errorf("%w: %q is a reserved basename", ErrInvalidName, base)
	}
	return nil
}

// validDigest enforces one spelling of a SHA-256: exactly 64 lowercase hex
// characters. The claim is checked before it is compared with the bytes that
// actually arrive, so a malformed expectation is never mistaken for content.
func validDigest(sha string) error {
	if len(sha) != 64 || strings.ToLower(sha) != sha {
		return fmt.Errorf("%w: sha256 must be 64 lowercase hex characters", ErrInvalidClaim)
	}
	if _, err := hex.DecodeString(sha); err != nil {
		return fmt.Errorf("%w: sha256 is not hexadecimal", ErrInvalidClaim)
	}
	return nil
}

func (s *Store) Put(ctx context.Context, name string, r io.Reader, size int64, sha string) (Metadata, error) {
	// Task 7.2: reject unsafe names and invalid claims before any work, so a
	// bad request never creates a temporary file. The size and digest are
	// expectations to verify, not facts to record (Task 7.3 checks the bytes):
	// a malformed claim is ErrInvalidClaim, a bad request, while ErrIntegrity
	// stays for bytes that fail to match a well-formed claim.
	if err := ValidateName(name); err != nil {
		return Metadata{}, err
	}
	if size < 0 {
		return Metadata{}, fmt.Errorf("%w: expected size is negative", ErrInvalidClaim)
	}
	if size > s.maxBytes {
		return Metadata{}, ErrTooLarge
	}
	if err := validDigest(sha); err != nil {
		return Metadata{}, err
	}
	if r == nil {
		return Metadata{}, fmt.Errorf("%w: source reader is nil", ErrInvalidClaim)
	}
	if err := ctx.Err(); err != nil {
		return Metadata{}, err
	}
	// TODO 7.3 and 7.5: stream through a bounded reader into a private temp
	// file IN this root; compute SHA-256, check exact size (including extra
	// bytes) and digest, honour cancellation, close before rename, serialize
	// commit with readers. Only then atomically replace the visible file and
	// publish metadata. Remove temporary files on every failure. Never expose
	// partial contents. Portable contract: Open returns a consistent snapshot
	// independent of later writes. Holding a Windows file open can prevent
	// rename; plan ownership.
	return Metadata{}, ErrNotImplemented
}
func (s *Store) Open(name string) (io.ReadCloser, Metadata, error) {
	// TODO 7.4: validate name; return one internally consistent content/metadata
	// snapshot; absent names return os.ErrNotExist. Never return temp files.
	return nil, Metadata{}, ErrNotImplemented
}
func (s *Store) Snapshot() ([]Metadata, error) {
	// TODO 7.4: return a detached, name-sorted copy of committed metadata only.
	return nil, ErrNotImplemented
}
func (s *Store) Recover(ctx context.Context) error {
	// TODO 8.6: rebuild committed metadata on restart, ignore/remove abandoned
	// temp files, revalidate names/sizes/hashes; do not follow symlinks. A clear
	// private-temp naming convention is needed. Never infer validity from name.
	return ErrNotImplemented
}
