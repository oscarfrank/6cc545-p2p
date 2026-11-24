package transfer

import (
	"context"
	"errors"
	"example.edu/6cc545/cw1/internal/storage"
	"net/http"
)

var ErrNotImplemented = errors.New("TODO W10: verified transfer not implemented")

type Request struct {
	URL, AllowedHost, Name string
	Size                   int64
	SHA256                 string
}

// Fetch receives a client whose Transport has verified mTLS configuration.
// AllowedHost is host:port resolved from an authenticated active membership entry.
func Fetch(ctx context.Context, client *http.Client, store *storage.Store, r Request) (storage.Metadata, error) {
	// TODO 10.4: parse URL, require https, reject userinfo/fragments, exact host
	// match against AllowedHost, no arbitrary redirect or caller-supplied target.
	// Create a derived finite deadline and GET with context. Clone the client
	// value before setting redirect policy; never mutate a shared client.
	// Require 200, bounded content length, close every response body, and call
	// Store.Put with trusted expected size/hash. Reject both truncation/extra
	// bytes and digest mismatch. Do not emit completion before atomic commit.
	return storage.Metadata{}, ErrNotImplemented
}
