// Package storage is an assessed single-process local file store wireframe.
package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

var ErrInvalidName = errors.New("invalid portable file name")
var ErrIntegrity = errors.New("size or SHA-256 mismatch")
var ErrTooLarge = errors.New("file exceeds configured limit")

// ErrInvalidClaim reports a malformed declaration (negative size, bad digest
// text, nil reader). It is kept apart from ErrIntegrity on purpose: a claim
// is what the caller says, so the HTTP route can answer 400, while
// ErrIntegrity means well-formed expectations that the arriving bytes failed
// to match.
var ErrInvalidClaim = errors.New("invalid size or SHA-256 claim")

// ErrSourceFailed reports a source reader that failed part way through the
// body (a disconnected client, a broken stream). The upload did not commit.
var ErrSourceFailed = errors.New("source failed during streaming")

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
	// onCommit, if set, runs inside the commit critical section, immediately
	// after the metadata map update, so a downstream catalogue can never lag
	// or invert against the store. It must not call back into the Store.
	onCommit func(Metadata)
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

// digestOf returns the lowercase hex SHA-256 of b. Open uses it on its
// in-memory copy after the read lock is released; Put cannot use it,
// because its digest is accumulated while the bytes stream past.
func digestOf(b []byte) string {
	x := sha256.Sum256(b)
	return hex.EncodeToString(x[:])
}

// SetCommitHook registers fn to run inside the commit critical section,
// immediately after a Put's metadata map update and still under the write
// lock. This is how the application keeps its catalogue in step: the
// catalogue update becomes part of the successful commit itself, so
// overlapping uploads of the same name can never leave the catalogue
// advertising one version while the store serves another. fn must not call
// back into the Store (it would deadlock on the lock it runs under).
func (s *Store) SetCommitHook(fn func(Metadata)) {
	s.mu.Lock()
	s.onCommit = fn
	s.mu.Unlock()
}

// ValidDigest checks a digest claim's shape: 64 lowercase hex
// characters. It is the one rule, shared by the store and the transfer
// client.
func ValidDigest(sha string) error {
	return validDigest(sha)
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

// Put stores one file, verified against its claims. PutReport additionally
// reports whether this commit created the name or replaced an earlier
// version — a fact known exactly inside the commit critical section, so the
// HTTP route can answer 201 or 200 per RFC 9110 without guessing.
func (s *Store) Put(ctx context.Context, name string, r io.Reader, size int64, sha string) (Metadata, error) {
	m, _, err := s.put(ctx, name, r, size, sha)
	return m, err
}

// PutReport is Put with the created/replaced fact from the commit itself.
func (s *Store) PutReport(ctx context.Context, name string, r io.Reader, size int64, sha string) (Metadata, bool, error) {
	return s.put(ctx, name, r, size, sha)
}

func (s *Store) put(ctx context.Context, name string, r io.Reader, size int64, sha string) (Metadata, bool, error) {
	// Task 7.2: reject unsafe names and invalid claims before any work, so a
	// bad request never creates a temporary file. The size and digest are
	// expectations to verify, not facts to record (Task 7.3 checks the bytes):
	// a malformed claim is ErrInvalidClaim, a bad request, while ErrIntegrity
	// stays for bytes that fail to match a well-formed claim.
	if err := ValidateName(name); err != nil {
		return Metadata{}, false, err
	}
	if size < 0 {
		return Metadata{}, false, fmt.Errorf("%w: expected size is negative", ErrInvalidClaim)
	}
	if size > s.maxBytes {
		return Metadata{}, false, ErrTooLarge
	}
	if err := validDigest(sha); err != nil {
		return Metadata{}, false, err
	}
	if r == nil {
		return Metadata{}, false, fmt.Errorf("%w: source reader is nil", ErrInvalidClaim)
	}
	if err := ctx.Err(); err != nil {
		return Metadata{}, false, err
	}

	// Task 7.3: stage into a private temporary file in the root, verify the
	// arriving bytes, then commit. The temporary name starts with a dot, which
	// ValidateName can never accept, so a temporary file can never collide with
	// a stored name, and Week 8's Recover can recognise leftovers by the same
	// convention.
	tmp, e := os.CreateTemp(s.root, ".tmp-*")
	if e != nil {
		return Metadata{}, false, e
	}
	tmpName := tmp.Name()
	committed := false
	// Every failure after this point removes the temporary file: a reader
	// error, a size or digest mismatch, a close error, cancellation during
	// streaming or a failed rename.
	defer func() {
		if !committed {
			tmp.Close()
			os.Remove(tmpName)
		}
	}()

	// io.LimitReader reads at most one byte beyond the claim, so a body longer
	// than expected is detected without reading an unbounded amount.
	limited := io.LimitReader(r, size+1)
	hasher := sha256.New()
	buf := make([]byte, 32*1024)
	written := int64(0)
	for {
		// A blocking Read does not observe the context; that is this interface's
		// documented boundary. Cancellation is checked between reads, and the
		// network adapter must supply its own read deadline.
		if e := ctx.Err(); e != nil {
			return Metadata{}, false, e
		}
		n, rerr := limited.Read(buf)
		if n > 0 {
			written += int64(n)
			if written > size {
				return Metadata{}, false, fmt.Errorf("%w: %d bytes arrived, %d claimed", ErrIntegrity, written, size)
			}
			if _, e := tmp.Write(buf[:n]); e != nil {
				return Metadata{}, false, e
			}
			if _, e := hasher.Write(buf[:n]); e != nil {
				return Metadata{}, false, e
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return Metadata{}, false, fmt.Errorf("%w: %v", ErrSourceFailed, rerr)
		}
	}
	if written != size {
		return Metadata{}, false, fmt.Errorf("%w: %d bytes arrived, %d claimed", ErrIntegrity, written, size)
	}
	if hex.EncodeToString(hasher.Sum(nil)) != sha {
		return Metadata{}, false, fmt.Errorf("%w: the arriving bytes do not match the claimed digest", ErrIntegrity)
	}
	// Close before rename. os.File has no in-memory buffer: every Write has
	// already reached the operating system. The close error is still checked,
	// because some filesystems only report a failed write at Close. Close does
	// not make the data crash-durable; that would need Sync (fsync), which is
	// not part of this week's contract.
	if e := tmp.Close(); e != nil {
		return Metadata{}, false, e
	}
	// Cancellation before the commit boundary aborts the write and the deferred
	// cleanup removes the temporary file. After the rename the write has
	// succeeded; a later event-delivery failure (Task 7.6) is reported
	// without rolling the committed file back.
	if e := ctx.Err(); e != nil {
		return Metadata{}, false, e
	}
	// Commit boundary: the rename. The write lock spans the rename and the
	// metadata update, so a concurrent reader pairs one file version with one
	// metadata entry, never old metadata with new bytes. The rename gives
	// atomic visibility: no reader ever sees a half-written file. It does not
	// give crash durability: nothing fsyncs the file or the directory, so a
	// power loss can lose the write or the rename itself. That limit is
	// documented in the implementation log; Sync is the optional extension.
	// Atomic visibility was tested on macOS (APFS); the module's teaching
	// deployment is Linux, where a same-filesystem rename is equally atomic.
	m := Metadata{Name: name, Size: written, SHA256: sha}
	s.mu.Lock()
	if e := os.Rename(tmpName, filepath.Join(s.root, name)); e != nil {
		s.mu.Unlock()
		return Metadata{}, false, e
	}
	// Created or replaced is decided here, inside the commit critical
	// section, where no other commit of the same name can interleave.
	_, existed := s.files[name]
	s.files[name] = m
	if s.onCommit != nil {
		s.onCommit(m)
	}
	s.mu.Unlock()
	committed = true
	return m, !existed, nil
}

// Open returns the bytes and the metadata of one committed version. The
// metadata is looked up first, still under the read lock, so the common
// not-found case gets a clean error and the store never opens a file it has
// not advertised; a dot-prefixed temporary can never be opened, because
// ValidateName runs on read exactly as on write. The bytes are then read as a
// bounded copy while still holding the lock. The integration guide allows a
// bounded snapshot copy for the small teaching files, and a copy has a
// second property: no file handle outlives Open, so a concurrent Put can
// always rename over the name — on any platform, including Windows, where a
// file held open elsewhere can block a rename. The cost is memory per open,
// bounded by the store's configured maximum. The caller closes the returned
// reader; the bytes it serves are the version that was committed when Open
// ran, unaffected by later replacements.
func (s *Store) Open(name string) (io.ReadCloser, Metadata, error) {
	if err := ValidateName(name); err != nil {
		return nil, Metadata{}, err
	}
	s.mu.RLock()
	m, ok := s.files[name]
	if !ok {
		s.mu.RUnlock()
		return nil, Metadata{}, fmt.Errorf("%w: %q", os.ErrNotExist, name)
	}
	f, e := os.Open(filepath.Join(s.root, name))
	if e != nil {
		s.mu.RUnlock()
		// "Missing" only when it really is missing; anything else (permissions,
		// a directory in its place) is a committed file that cannot be opened.
		if errors.Is(e, os.ErrNotExist) {
			return nil, Metadata{}, fmt.Errorf("%w: committed file %q is missing from the storage root", ErrIntegrity, name)
		}
		return nil, Metadata{}, fmt.Errorf("%w: committed file %q cannot be opened", ErrIntegrity, name)
	}
	b, e := io.ReadAll(io.LimitReader(f, s.maxBytes+1))
	f.Close()
	s.mu.RUnlock()
	if e != nil {
		return nil, Metadata{}, fmt.Errorf("%w: committed file %q cannot be read", ErrIntegrity, name)
	}
	// Both checks are deliberate. The size is a cheap sanity check; the
	// digest makes "the metadata describes the bytes returned" hold even if
	// the root is changed behind the store's back. The store owns its root
	// exclusively, so this is detection, not defence — but a committed file
	// that no longer matches its metadata is reported, never served.
	if int64(len(b)) != m.Size {
		return nil, Metadata{}, fmt.Errorf("%w: %q holds at least %d bytes, its metadata says %d", ErrIntegrity, name, len(b), m.Size)
	}
	if digestOf(b) != m.SHA256 {
		return nil, Metadata{}, fmt.Errorf("%w: %q no longer matches its committed digest", ErrIntegrity, name)
	}
	return io.NopCloser(bytes.NewReader(b)), m, nil
}

// Snapshot returns a detached, name-sorted copy of the committed metadata.
// Mutating the result cannot reach the store's state.
func (s *Store) Snapshot() ([]Metadata, error) {
	s.mu.RLock()
	out := make([]Metadata, 0, len(s.files))
	for _, m := range s.files {
		out = append(out, m)
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// digestOfPath hashes a bounded on-disk file. Recover uses it only after
// the size check, so the read is bounded by the store maximum.
func digestOfPath(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return digestOf(b), nil
}

// Recover rebuilds the in-memory index from the storage root after a restart.
// Metadata is measured from the bytes on disk — size and SHA-256 re-hashed,
// never inferred from the name — so what Recover re-advertises is exactly what
// Open will serve. There is no older record to disagree with after a restart:
// the committed metadata map lived in memory, so the bytes on disk are the
// truth and the digest is computed from them. Abandoned private temporaries
// (the ".tmp-" prefix is reserved for them and can never be a stored name)
// are removed. Anything that is not a regular file — a symlink, a
// directory — is skipped, not followed, so a root changed behind the store
// cannot make it serve outside itself; so are files over the store limit and
// names Put would never have accepted. The caller serves readiness only
// after Recover returns.
func (s *Store) Recover(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return fmt.Errorf("cannot read storage root: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	recovered := make(map[string]Metadata, len(entries))
	for _, ent := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := ent.Name()
		// An abandoned private temporary: safe to remove, because
		// ValidateName can never accept a name like this, so it can
		// never be a stored file. Checked first, because a temporary is
		// a regular file and would otherwise fall through to the
		// portable-name skip.
		if strings.HasPrefix(name, ".tmp-") {
			if err := os.Remove(filepath.Join(s.root, name)); err != nil {
				log.Printf("storage recovery could not remove %s: %v", name, err)
			}
			continue
		}
		// ReadDir entries do not follow symlinks: ent.Info is lstat, so
		// a symlink is seen as the link, never its target.
		info, err := ent.Info()
		if err != nil {
			log.Printf("storage recovery skipped %s: %v", name, err)
			continue
		}
		if !info.Mode().IsRegular() {
			log.Printf("storage recovery skipped %s: not a regular file", name)
			continue
		}
		if err := ValidateName(name); err != nil {
			log.Printf("storage recovery skipped %s: not a portable name", name)
			continue
		}
		if info.Size() > s.maxBytes {
			log.Printf("storage recovery skipped %s: %d bytes exceeds the store limit", name, info.Size())
			continue
		}
		d, err := digestOfPath(filepath.Join(s.root, name))
		if err != nil {
			log.Printf("storage recovery skipped %s: %v", name, err)
			continue
		}
		recovered[name] = Metadata{Name: name, Size: info.Size(), SHA256: d}
	}
	s.files = recovered
	return nil
}
