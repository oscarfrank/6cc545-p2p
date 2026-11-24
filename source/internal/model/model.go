package model

import (
	"encoding/hex"
	"example.edu/6cc545/cw1/internal/config"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Peer is what this node has recorded about another node. Every field is a
// claim: a valid address may not be reachable, and Status is whatever was
// sent, not something this node measured. RecordedUnix is set by the
// registry, never by a client.
type Peer struct {
	ID           string `json:"id"`
	HTTPAddress  string `json:"http_address"`
	GRPCAddress  string `json:"grpc_address"`
	Status       string `json:"status"`
	RecordedUnix int64  `json:"recorded_unix"`
}

// FileMetadata describes a file. It is not the file: a well-formed hash says
// nothing about whether this node holds or has checked the bytes.
type FileMetadata struct {
	Name         string `json:"name"`
	Size         int64  `json:"size"`
	SHA256       string `json:"sha256"`
	ModifiedUnix int64  `json:"modified_unix"`
}

// ValidationError names the JSON field that failed and why. Transports map
// it to their own error format.
type ValidationError struct {
	Field  string
	Reason string
}

func (e *ValidationError) Error() string { return e.Field + ": " + e.Reason }

func invalid(field, reason string) error { return &ValidationError{Field: field, Reason: reason} }

const (
	PeerUnknown = "unknown"
	PeerOnline  = "online"
	PeerOffline = "offline"
)

func (p Peer) Validate() error {
	if !config.ValidID(p.ID) {
		return invalid("id", "use 1-32 letters, digits, '-' or '_'")
	}
	// Week 8: an advertised address is what another node dials, so lab DNS
	// names (node-a:8080) are permitted; the unspecified address is not —
	// it names no host. This is validation of untrusted input, not
	// authorisation to contact any host.
	if !config.ValidPeerAddress(p.HTTPAddress) {
		return invalid("http_address", "routable host:port required, never 0.0.0.0")
	}
	if p.GRPCAddress != "" && !config.ValidPeerAddress(p.GRPCAddress) {
		return invalid("grpc_address", "leave empty or use a routable host:port")
	}
	switch p.Status {
	case PeerUnknown, PeerOnline, PeerOffline:
	default:
		return invalid("status", "must be unknown, online or offline")
	}
	return nil
}

const MaxNameBytes = 128

func (f FileMetadata) Validate() error {
	if !ValidFileName(f.Name) {
		return invalid("name", "1-128 bytes of UTF-8, no path separators or control characters, not . or ..")
	}
	if f.Size < 0 {
		return invalid("size", "must not be negative")
	}
	if !validSHA256(f.SHA256) {
		return invalid("sha256", "must be 64 lowercase hex characters")
	}
	if f.ModifiedUnix < 0 {
		return invalid("modified_unix", "must not be negative")
	}
	return nil
}

// ValidFileName accepts a single plain name. This is a metadata rule, not a
// filesystem policy; CW2 storage still needs its own path confinement.
func ValidFileName(s string) bool {
	if s == "" || len(s) > MaxNameBytes || s == "." || s == ".." || !utf8.ValidString(s) {
		return false
	}
	return !strings.ContainsAny(s, `/\`) && strings.IndexFunc(s, unicode.IsControl) < 0
}

// validSHA256 wants exactly one spelling of a digest: 64 lowercase hex digits.
func validSHA256(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
