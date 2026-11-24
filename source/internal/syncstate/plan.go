package syncstate

// Plan returns remote winners sorted by name without mutating either input.
// An identical remote version is omitted. Duplicate logical names are invalid.
func Plan(local, remote []Versioned) ([]Versioned, error) {
	// TODO 10.5: validate bounds/duplicates, compare with Compare, return a
	// detached deterministic download plan. Do not perform I/O or install
	// metadata here. Equal writer/version conflicting content is an error.
	return nil, ErrNotImplemented
}
