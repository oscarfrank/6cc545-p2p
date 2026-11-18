// Package storage is an assessed single-process local file store wireframe.
package storage

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
)

var ErrNotImplemented = errors.New("TODO W07: storage not implemented")
var ErrInvalidName = errors.New("invalid portable file name")
var ErrIntegrity = errors.New("size or SHA-256 mismatch")
var ErrTooLarge = errors.New("file exceeds configured limit")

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
func ValidateName(name string) error {
	// TODO 7.2: allow only 1..128 ASCII letters/digits/dot/underscore/hyphen,
	// require first char alphanumeric; reject .., separators, trailing dot,
	// and Windows reserved basenames such as CON/NUL/COM1 (case-insensitive).
	return ErrNotImplemented
}
func (s *Store) Put(ctx context.Context, name string, r io.Reader, size int64, sha string) (Metadata, error) {
	// TODO 7.3 and 7.5: reject unsafe names/invalid claims/oversize before work.
	// Stream through a bounded reader into a private temp file IN this root;
	// compute SHA-256, check exact size (including extra bytes) and digest,
	// honour cancellation, close before rename, serialize commit with readers.
	// Only then atomically replace the visible file and publish metadata.
	// Remove temporary files on every failure. Never expose partial contents.
	// Portable contract: Open returns a consistent snapshot independent of later
	// writes. Holding a Windows file open can prevent rename; plan ownership.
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
