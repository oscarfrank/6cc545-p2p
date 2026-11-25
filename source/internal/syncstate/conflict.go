package syncstate

import (
	"errors"
	"fmt"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/storage"
)

var ErrNotImplemented = errors.New("TODO W10: conflict ordering not implemented")
var ErrEquivocation = errors.New("same writer and version disagree")

// The teaching bounds for synchronisation records. MaxRecordBytes matches
// the store's per-file limit (httpapi.MaxStoreBytes, 1 MiB): a record
// whose bytes could never be stored would be planned again every round
// and fail every time. MaxRecords caps a catalogue exchange.
const (
	MaxRecordBytes = 1 << 20
	MaxRecords     = 1024
)

type Versioned struct {
	storage.Metadata
	Version  uint64 `json:"version"`
	WriterID string `json:"writer_id"`
}

// Validate checks one record's claims: a valid file name, a non-negative
// size, a well-formed digest, a positive version and a valid writer ID.
// It is the one rule, shared by Compare, Plan and the wire adapter.
func (r Versioned) Validate() error {
	if err := storage.ValidateName(r.Name); err != nil {
		return fmt.Errorf("record name: %w", err)
	}
	if r.Size < 0 {
		return fmt.Errorf("record %q: negative size %d", r.Name, r.Size)
	}
	if r.Size > MaxRecordBytes {
		return fmt.Errorf("record %q: size %d exceeds the %d-byte store limit", r.Name, r.Size, MaxRecordBytes)
	}
	if err := storage.ValidDigest(r.SHA256); err != nil {
		return fmt.Errorf("record %q: %w", r.Name, err)
	}
	if r.Version == 0 {
		return fmt.Errorf("record %q: version must be positive", r.Name)
	}
	if !config.ValidID(r.WriterID) {
		return fmt.Errorf("record %q: writer %q is not a node ID", r.Name, r.WriterID)
	}
	return nil
}

// Compare returns -1 if a loses, +1 if a wins, 0 for the same version and
// content. The order is the documented (Version, WriterID) comparison:
// versions first, then writer IDs lexicographically for equal versions —
// never wall-clock modification time, which differs across nodes and can
// tie. The same writer and version must agree on content: equal writer,
// equal version and different size or digest is ErrEquivocation, kept as
// evidence rather than broken by a hash. Reversing the arrival order
// cannot change the winner, because the comparison is a pure order on
// values, not on arrival.
func Compare(a, b Versioned) (int, error) {
	if err := a.Validate(); err != nil {
		return 0, err
	}
	if err := b.Validate(); err != nil {
		return 0, err
	}
	if a.Name != b.Name {
		return 0, fmt.Errorf("cannot compare %q with %q: different logical names", a.Name, b.Name)
	}
	switch {
	case a.Version > b.Version:
		return 1, nil
	case a.Version < b.Version:
		return -1, nil
	}
	// Equal versions: the writer breaks the tie.
	switch {
	case a.WriterID > b.WriterID:
		return 1, nil
	case a.WriterID < b.WriterID:
		return -1, nil
	}
	// Same writer, same version: the records must be the same content.
	// The error carries the full evidence — writer, version, and both
	// sizes and digests — so the equivocation can be diagnosed from the
	// message alone.
	if a.Size != b.Size || a.SHA256 != b.SHA256 {
		return 0, fmt.Errorf("%w: writer=%s version=%d name=%q: %d bytes %s vs %d bytes %s",
			ErrEquivocation, a.WriterID, a.Version, a.Name,
			a.Size, a.SHA256, b.Size, b.SHA256)
	}
	return 0, nil
}

// NextVersion is the logical-counter rule for a local update: the new
// version must be strictly above every observed version, so it wins every
// comparison that will follow. Overflow at math.MaxUint64 is an error —
// wrapping to zero would rank the update behind its own history. The
// counter's persistence is the caller's (the node stores it with its
// membership state); this function is the pure arithmetic.
func NextVersion(observed ...uint64) (uint64, error) {
	var max uint64
	for _, v := range observed {
		if v > max {
			max = v
		}
	}
	if max == ^uint64(0) {
		return 0, fmt.Errorf("version counter overflow: cannot advance past math.MaxUint64")
	}
	return max + 1, nil
}
