package syncstate

import (
	"errors"
	"example.edu/6cc545/cw1/internal/storage"
)

var ErrNotImplemented = errors.New("TODO W10: conflict ordering not implemented")
var ErrEquivocation = errors.New("same writer and version disagree")

type Versioned struct {
	storage.Metadata
	Version  uint64 `json:"version"`
	WriterID string `json:"writer_id"`
}

// Compare returns -1 if a loses, +1 if a wins, 0 for the same version and content.
func Compare(a, b Versioned) (int, error) {
	// TODO 10.5: require valid metadata, positive version, valid writer IDs and
	// the same logical name. Compare (Version,WriterID) lexicographically.
	// Equal writer/version MUST have equal size/hash; otherwise ErrEquivocation.
	// Increment durable logical counter for a local update above all observed
	// versions; do not use wall-clock modification time. Guard overflow.
	return 0, ErrNotImplemented
}
