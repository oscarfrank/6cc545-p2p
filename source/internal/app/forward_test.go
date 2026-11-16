package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/httpapi"
)

// testNode runs Wire behind a real loopback HTTP server.
func testNode(t *testing.T, id string) (*http.ServeMux, string) {
	t.Helper()
	mux := http.NewServeMux()
	stop, err := Wire(context.Background(), config.Config{ID: id, Timeout: 2 * time.Second}, mux)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(func() { srv.Close(); stop() })
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return mux, u.Host
}

func registerPeer(t *testing.T, mux *http.ServeMux, id, httpAddr string) {
	t.Helper()
	body := fmt.Sprintf(`{"id":%q,"http_address":%q,"status":"unknown"}`, id, httpAddr)
	req := httptest.NewRequest(http.MethodPost, "/v1/peers", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register %s: %d %s", id, rec.Code, rec.Body.String())
	}
}

func waitForStats(t *testing.T, mux *http.ServeMux, ok func(eventStats) bool) eventStats {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var stats eventStats
	for {
		stats = readStats(t, mux)
		if ok(stats) {
			return stats
		}
		if time.Now().After(deadline) {
			t.Fatalf("stats = %+v", stats)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func postPeerEvent(t *testing.T, mux *http.ServeMux, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/peer/events", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func errorLabel(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("error body: %v (%s)", err, rec.Body.String())
	}
	return body.Error
}

func TestFileAddedReachesPeer(t *testing.T) {
	aMux, aHost := testNode(t, "node-a")
	bMux, bHost := testNode(t, "node-b")
	registerPeer(t, aMux, "node-b", bHost)
	registerPeer(t, bMux, "node-a", aHost)
	rec := postFileJSON(t, aMux, fileJSON("week6.txt", strings.Repeat("ab", 32)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("post: %d %s", rec.Code, rec.Body.String())
	}
	waitForStats(t, bMux, func(s eventStats) bool { return s.InboundAccepted == 1 })
	aStats := waitForStats(t, aMux, func(s eventStats) bool {
		return s.ForwardSent == 1 && s.ForwardDropped == 0
	})
	if aStats.ForwardSent != 1 || aStats.ForwardDropped != 0 {
		t.Fatalf("A forward = %+v", aStats)
	}
	bStats := readStats(t, bMux)
	if bStats.InboundAccepted != 1 || bStats.ForwardSent != 0 || bStats.ForwardFailed != 0 {
		t.Fatalf("B stats = %+v", bStats)
	}
	if got := readStats(t, aMux); got.InboundAccepted != 0 {
		t.Fatalf("A accepted its own event back: %+v", got)
	}
}

func TestPeerEventsChecksEveryRequest(t *testing.T) {
	mux, _ := testNode(t, "node-b")
	registerPeer(t, mux, "node-a", "127.0.0.1:1")
	valid := `{"id":"1-1","kind":"file.added","origin":"node-a","name":"week6.txt"}`

	accepted := postPeerEvent(t, mux, valid)
	if accepted.Code != http.StatusAccepted {
		t.Fatalf("accept: %d %s", accepted.Code, accepted.Body.String())
	}
	again := postPeerEvent(t, mux, valid)
	if again.Code != http.StatusOK || !strings.Contains(again.Body.String(), `"duplicate"`) {
		t.Fatalf("duplicate: %d %s", again.Code, again.Body.String())
	}
	unknown := postPeerEvent(t, mux, `{"id":"1-2","kind":"file.added","origin":"node-z","name":"week6.txt"}`)
	if unknown.Code != http.StatusForbidden || errorLabel(t, unknown) != "unknown_origin" {
		t.Fatalf("unknown origin: %d %s", unknown.Code, unknown.Body.String())
	}
	self := postPeerEvent(t, mux, `{"id":"1-3","kind":"file.added","origin":"node-b","name":"week6.txt"}`)
	if self.Code != http.StatusBadRequest || errorLabel(t, self) != "event_from_self" {
		t.Fatalf("self: %d %s", self.Code, self.Body.String())
	}
	kind := postPeerEvent(t, mux, `{"id":"1-4","kind":"peer.expired","origin":"node-a","name":"week6.txt"}`)
	if kind.Code != http.StatusBadRequest || errorLabel(t, kind) != "unsupported_kind" {
		t.Fatalf("kind: %d %s", kind.Code, kind.Body.String())
	}
	name := postPeerEvent(t, mux, `{"id":"1-5","kind":"file.added","origin":"node-a","name":"a/b"}`)
	if name.Code != http.StatusBadRequest || errorLabel(t, name) != "invalid_event" {
		t.Fatalf("name: %d %s", name.Code, name.Body.String())
	}
	get := httptest.NewRecorder()
	mux.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/v1/peer/events", nil))
	if get.Code != http.StatusMethodNotAllowed || get.Header().Get("Allow") != "POST" {
		t.Fatalf("GET: %d Allow=%q %s", get.Code, get.Header().Get("Allow"), get.Body.String())
	}
	stats := readStats(t, mux)
	if stats.InboundAccepted != 1 || stats.InboundDuplicates != 1 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestForwardToDownPeerIsBoundedAndDropped(t *testing.T) {
	mux, host := testNode(t, "node-a")
	mux.HandleFunc("/healthz", httpapi.Health("node-a"))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	down := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	registerPeer(t, mux, "node-b", down)
	started := time.Now()
	rec := postFileJSON(t, mux, fileJSON("week6.txt", strings.Repeat("ab", 32)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("post: %d %s", rec.Code, rec.Body.String())
	}
	if time.Since(started) > time.Second {
		t.Fatalf("post blocked for %s", time.Since(started))
	}
	stats := waitForStats(t, mux, func(s eventStats) bool { return s.ForwardDropped == 1 })
	if stats.ForwardFailed != 3 || stats.ForwardSent != 0 {
		t.Fatalf("stats = %+v", stats)
	}
	health, err := (&http.Client{Timeout: time.Second}).Get("http://" + host + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer health.Body.Close()
	if health.StatusCode != http.StatusOK {
		t.Fatalf("healthz: %d", health.StatusCode)
	}
}

// Delivered+Dropped is 30 events times the three file.added subscribers: every
// queue either accepts the event or drops it. The forwarder holds one event
// in its HTTP send and 16 more in its queue, so at least 30-17 of the posts
// are dropped for the forwarder alone.
func TestSlowPeerDoesNotBlockFilePosts(t *testing.T) {
	mux, _ := testNode(t, "node-a")
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(slow.Close)
	t.Cleanup(func() { close(release) })
	u, err := url.Parse(slow.URL)
	if err != nil {
		t.Fatal(err)
	}
	registerPeer(t, mux, "node-b", u.Host)
	start := time.Now()
	for i := 0; i < 30; i++ {
		rec := postFileJSON(t, mux, fileJSON(fmt.Sprintf("f%02d.txt", i), strings.Repeat("ab", 32)))
		if rec.Code != http.StatusCreated {
			t.Fatalf("post %d: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("30 posts took %s", elapsed)
	}
	stats := readStats(t, mux)
	if stats.Published != 30 || stats.Delivered+stats.Dropped != 90 || stats.Dropped < 13 {
		t.Fatalf("stats = %+v", stats)
	}
}
