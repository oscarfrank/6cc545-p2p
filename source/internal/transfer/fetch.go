package transfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"example.edu/6cc545/cw1/internal/storage"
)

var ErrNotImplemented = errors.New("TODO W10: verified transfer not implemented")

type Request struct {
	URL, AllowedHost, Name string
	Size                   int64
	SHA256                 string
}

// Fetch receives a client whose Transport has verified mTLS configuration.
// AllowedHost is host:port resolved from an authenticated active membership
// entry — never a caller-supplied target. The response streams through the
// Week 7 store, which verifies the exact expected size and digest and only
// then commits atomically: a short body, extra bytes, a digest mismatch,
// cancellation, a connection failure or a non-200 answer all fail the
// transfer with the prior valid file intact.
//
// Fetch itself cannot check the server certificate's SPIFFE identity: it
// trusts whatever client it is given. The contract's dialling rule (the
// certificate's ID equals the member's) is the CALLER's duty — the
// synchronisation wiring builds one client per member with a TLS config
// whose VerifyConnection checks exactly that (Task 10.6).
func Fetch(ctx context.Context, client *http.Client, store *storage.Store, r Request) (storage.Metadata, error) {
	// Destination validation happens before any contact: scheme https, no
	// userinfo, fragment or query, and the exact allowed member host.
	u, err := url.Parse(r.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return storage.Metadata{}, fmt.Errorf("transfer target %q must be a peer https origin", r.URL)
	}
	if r.AllowedHost == "" || u.Host != r.AllowedHost {
		return storage.Metadata{}, fmt.Errorf("transfer host %q is not the allowed member %q", u.Host, r.AllowedHost)
	}
	// The claim is validated before anyone is contacted: a hostile name
	// (carrying a newline, say) must not reach the peer or the error
	// text, where it could forge a log line. Names print as %q.
	if err := storage.ValidateName(r.Name); err != nil {
		return storage.Metadata{}, fmt.Errorf("transfer name %q: %w", r.Name, err)
	}
	if r.Size < 0 {
		return storage.Metadata{}, fmt.Errorf("transfer %q: negative expected size %d", r.Name, r.Size)
	}
	if err := storage.ValidDigest(r.SHA256); err != nil {
		return storage.Metadata{}, fmt.Errorf("transfer %q: %w", r.Name, err)
	}
	// Clone the client value: a per-transfer redirect policy without
	// mutating a shared client. A redirect is never followed — a peer
	// must not move a trusted fetch onto another host.
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	// A derived finite deadline: the client's own timeout when set, a
	// bounded default otherwise — a stopped peer cannot hold the worker.
	budget := c.Timeout
	if budget <= 0 {
		budget = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.URL, nil)
	if err != nil {
		return storage.Metadata{}, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return storage.Metadata{}, fmt.Errorf("transfer %q: %w", r.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return storage.Metadata{}, fmt.Errorf("transfer %q: peer answered %d", r.Name, resp.StatusCode)
	}
	// Content-Length is only a claim; the store measures the truth. A
	// declared length that already contradicts the expectation is cheap
	// to catch before streaming.
	if resp.ContentLength >= 0 && resp.ContentLength != r.Size {
		return storage.Metadata{}, fmt.Errorf("transfer %q: content length %d contradicts the expected %d", r.Name, resp.ContentLength, r.Size)
	}
	// Stream through the store with the trusted expected size and digest:
	// it verifies both against the actual bytes and commits atomically,
	// so completion is only reported after the commit.
	m, err := store.Put(ctx, r.Name, resp.Body, r.Size, r.SHA256)
	if err != nil {
		return storage.Metadata{}, fmt.Errorf("transfer %q: %w", r.Name, err)
	}
	return m, nil
}
