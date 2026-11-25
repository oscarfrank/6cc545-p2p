package app

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// incarnationStore is the durable restart counter. A restarting node must
// speak with a strictly larger incarnation than any message it sent
// before, so the counter is loaded, incremented and persisted BEFORE the
// first announcement goes out. The store fails closed: a corrupt or
// unreadable file is a startup fault, never a guessed incarnation, and
// incrementing math.MaxUint64 is an overflow the store reports rather
// than wrapping to zero (which would rank the node behind its own past).
type incarnationStore struct {
	path string
}

func newIncarnationStore(dataDir string) *incarnationStore {
	return &incarnationStore{path: filepath.Join(membershipStateDir(dataDir), "incarnation")}
}

// next returns the incarnation this process should announce with,
// persisting it first. A missing file is the first ever run: the store
// writes 1 and returns it.
func (s *incarnationStore) next() (uint64, error) {
	v, err := s.load()
	if err != nil {
		return 0, err
	}
	if v == math.MaxUint64 {
		return 0, errors.New("incarnation counter overflow: cannot advance past math.MaxUint64")
	}
	v++
	if err := s.persist(v); err != nil {
		return 0, err
	}
	return v, nil
}

// load reads the persisted incarnation; 0 means first run.
func (s *incarnationStore) load() (uint64, error) {
	b, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, fmt.Errorf("incarnation counter store: %w", err)
	}
	text := strings.TrimSpace(string(b))
	if text == "" {
		return 0, fmt.Errorf("incarnation counter store %s: empty file", s.path)
	}
	v, err := strconv.ParseUint(text, 10, 64)
	if err != nil || v == 0 {
		return 0, fmt.Errorf("incarnation counter store %s: corrupt content %q", s.path, string(b))
	}
	return v, nil
}

// persist writes the counter atomically: a staging file, then rename, so
// a crash mid-write cannot leave a truncated value behind. The state
// directory is created here as well as in Wire, so the store is safe
// on its own in tests.
func (s *incarnationStore) persist(v uint64) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("incarnation counter store: %w", err)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.FormatUint(v, 10)+"\n"), 0o600); err != nil {
		return fmt.Errorf("incarnation counter store: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("incarnation counter store: %w", err)
	}
	return nil
}
