package transfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/storage"
)

func digestOf(b []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// A failed transfer of a name that already holds a valid file must leave
// the prior bytes intact: short body, extra bytes, a wrong digest, a
// lying Content-Length, a non-200 answer and cancellation all fail with
// the old file still readable and unchanged.
func TestFailedTransferKeepsPriorFile(t *testing.T) {
	first := []byte("first version\n")
	store, _ := storage.New(t.TempDir(), 1024)
	if _, err := store.Put(context.Background(), "a.txt", bytes.NewReader(first), int64(len(first)), digestOf(first)); err != nil {
		t.Fatal(err)
	}

	mkServer := func(h http.HandlerFunc) (*httptest.Server, *http.Client, string) {
		srv := httptest.NewTLSServer(h)
		t.Cleanup(srv.Close)
		u, _ := url.Parse(srv.URL)
		return srv, srv.Client(), u.Host
	}
	req := func(srv *httptest.Server, host string, body []byte, size int64, sha string) Request {
		return Request{URL: srv.URL + "/files/a.txt", AllowedHost: host, Name: "a.txt", Size: size, SHA256: sha}
	}
	wantMeta := digestOf(first)
	intact := func(why string) {
		t.Helper()
		r, m, err := store.Open("a.txt")
		if err != nil {
			t.Fatalf("%s: prior file unreadable: %v", why, err)
		}
		got, _ := io.ReadAll(r)
		r.Close()
		if !bytes.Equal(got, first) || m.SHA256 != wantMeta {
			t.Fatalf("%s: prior file damaged: %q %s", why, got, m.SHA256)
		}
	}

	second := []byte("second version\n")
	wrongLen := int64(len(second))

	// short body with NO Content-Length (flushed first), so the store's
	// own size check must catch it
	srv, client, host := mkServer(func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		_, _ = w.Write(second[:5])
	})
	if _, err := Fetch(context.Background(), client, store, req(srv, host, second, wrongLen, digestOf(second))); err == nil {
		t.Fatal("short body accepted")
	}
	intact("short body")

	// extra bytes with NO Content-Length, same reasoning
	srv2, client2, host2 := mkServer(func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		_, _ = w.Write(append(second, '!'))
	})
	if _, err := Fetch(context.Background(), client2, store, req(srv2, host2, second, wrongLen, digestOf(second))); err == nil {
		t.Fatal("extra bytes accepted")
	}
	intact("extra bytes")

	// digest mismatch: the bytes are well-formed but not the expected ones
	srv3, client3, host3 := mkServer(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(second)
	})
	if _, err := Fetch(context.Background(), client3, store, req(srv3, host3, second, wrongLen, digestOf(first))); err == nil {
		t.Fatal("digest mismatch accepted")
	}
	intact("digest mismatch")

	// a lying Content-Length is caught before streaming
	srv4, client4, host4 := mkServer(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "3")
		_, _ = w.Write(second)
	})
	if _, err := Fetch(context.Background(), client4, store, req(srv4, host4, second, wrongLen, digestOf(second))); err == nil {
		t.Fatal("lying content length accepted")
	}
	intact("content length")

	// a non-200 answer fails the transfer even when the body carries
	// exactly the expected bytes (so only the status check can reject)
	srv5, client5, host5 := mkServer(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(second)
	})
	if _, err := Fetch(context.Background(), client5, store, req(srv5, host5, second, wrongLen, digestOf(second))); err == nil {
		t.Fatal("non-200 accepted")
	}
	intact("non-200")

	// cancellation mid-transfer: headers flushed, five bytes written,
	// then blocked — the deadline lands inside the body
	srv6, client6, host6 := mkServer(func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		_, _ = w.Write(second[:5])
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := Fetch(ctx, client6, store, req(srv6, host6, second, wrongLen, digestOf(second))); err == nil {
		t.Fatal("cancelled transfer accepted")
	}
	intact("cancellation")
}

// Destination validation rejects before any contact: plain http, and
// https origins carrying userinfo, a fragment or a query, never reach
// the dial. The target is a TLS server that WOULD serve the correct
// bytes, so a removed check means the request succeeds — and the handler's
// hit counter proves which side rejected.
func TestDestinationRejectedBeforeContact(t *testing.T) {
	var hits atomic.Int32
	body := []byte("x")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	u, _ := url.Parse(server.URL)
	store, _ := storage.New(t.TempDir(), 1024)
	base := Request{Name: "x.txt", Size: 1, SHA256: digestOf(body), AllowedHost: u.Host}
	// a well-formed target succeeds first, so the test proves the server
	// is reachable and would answer
	r := base
	r.URL = server.URL + "/x"
	if _, err := Fetch(context.Background(), server.Client(), store, r); err != nil {
		t.Fatalf("well-formed target rejected: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("setup: server never contacted: %d", hits.Load())
	}
	for _, tc := range []struct {
		name, target string
	}{
		{"plain http", "http://" + u.Host + "/x"},
		{"userinfo", "https://user:pass@" + u.Host + "/x"},
		{"fragment", "https://" + u.Host + "/x#f"},
		{"query", "https://" + u.Host + "/x?q=1"},
	} {
		r := base
		r.URL = tc.target
		if _, err := Fetch(context.Background(), server.Client(), store, r); err == nil {
			t.Fatalf("%s accepted", tc.name)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("rejected targets were contacted %d times", hits.Load())
	}
}

// Fetch must not mutate the shared client: its redirect policy survives.
func TestFetchDoesNotMutateSharedClient(t *testing.T) {
	body := []byte("shared client\n")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(body) }))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	client := srv.Client()
	client.CheckRedirect = nil
	store, _ := storage.New(t.TempDir(), 1024)
	r := Request{URL: srv.URL + "/files/s.txt", AllowedHost: u.Host, Name: "s.txt", Size: int64(len(body)), SHA256: digestOf(body)}
	if _, err := Fetch(context.Background(), client, store, r); err != nil {
		t.Fatal(err)
	}
	if client.CheckRedirect != nil {
		t.Fatal("Fetch mutated the shared client's redirect policy")
	}
}

// A hostile name never reaches the peer or the error text: the claim is
// validated before any contact, and names print as %q, so a newline in
// the name cannot forge a log line downstream.
func TestHostileNameRejectedBeforeContact(t *testing.T) {
	var hits atomic.Int32
	body := []byte("x")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	u, _ := url.Parse(server.URL)
	store, _ := storage.New(t.TempDir(), 1024)
	bad := Request{URL: server.URL + "/files/a.txt", AllowedHost: u.Host,
		Name: "a.txt\nnode=node-a auth reject op=PUT /v1/files/fake reason=forbidden",
		Size: 1, SHA256: digestOf(body)}
	_, err := Fetch(context.Background(), server.Client(), store, bad)
	if err == nil {
		t.Fatal("hostile name accepted")
	}
	if hits.Load() != 0 {
		t.Fatalf("hostile name contacted the peer %d times", hits.Load())
	}
	// %q renders the newline as the two characters backslash-n, so no raw
	// newline reaches the message — it cannot forge a log line downstream
	if strings.Contains(err.Error(), "\n") {
		t.Fatalf("raw newline in error text: %q", err.Error())
	}
	if !strings.Contains(err.Error(), "a.txt") {
		t.Fatalf("the name itself is missing from the error: %q", err.Error())
	}
	// a bad digest shape is also rejected before contact
	badDigest := bad
	badDigest.Name = "b.txt"
	badDigest.SHA256 = "nothex"
	before := hits.Load()
	if _, e := Fetch(context.Background(), server.Client(), store, badDigest); e == nil {
		t.Fatal("bad digest shape accepted")
	}
	if hits.Load() != before {
		t.Fatal("bad digest shape contacted the peer")
	}
	// a negative size, same
	neg := bad
	neg.Name = "c.txt"
	neg.Size = -1
	if _, e := Fetch(context.Background(), server.Client(), store, neg); e == nil {
		t.Fatal("negative size accepted")
	}
	if hits.Load() != before {
		t.Fatal("negative size contacted the peer")
	}
}

// A cross-host redirect is refused, and the other server is never
// contacted — my own companion to the supplied same-host case.
func TestCrossHostRedirectRefused(t *testing.T) {
	body := []byte("redirect body\n")
	var bHits atomic.Int32
	b := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bHits.Add(1)
		_, _ = w.Write(body)
	}))
	t.Cleanup(b.Close)
	a := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, b.URL+"/files/x.txt", http.StatusFound)
	}))
	t.Cleanup(a.Close)
	au, _ := url.Parse(a.URL)
	store, _ := storage.New(t.TempDir(), 1024)
	req := Request{URL: a.URL + "/files/x.txt", AllowedHost: au.Host, Name: "x.txt",
		Size: int64(len(body)), SHA256: digestOf(body)}
	if _, err := Fetch(context.Background(), a.Client(), store, req); err == nil {
		t.Fatal("cross-host redirect accepted")
	}
	if bHits.Load() != 0 {
		t.Fatalf("redirect target contacted %d times", bHits.Load())
	}
}
