package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/membership"
	"example.edu/6cc545/cw1/internal/security"
)

// fakePeerServer runs an HTTPS server presenting the given teaching
// certificate; the test drives the gossip client's verification of it.
func fakePeerServer(t *testing.T, certFile, keyFile string, h http.Handler) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h, TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}}}
	go srv.ServeTLS(ln, "", "")
	t.Cleanup(func() { _ = srv.Close() })
	return "https://" + ln.Addr().String()
}

// unitGossip builds a gossip adapter without a running node.
func unitGossip(t *testing.T, id, caFile string, certKey [2]string, roster []string) *gossip {
	t.Helper()
	c := config.Config{ID: id, Timeout: 2 * time.Second, PeerRoster: roster,
		PeerHTTPAdvert: "https://" + id + ":9444"}
	g, err := newGossip(c, 1, func(host string) (*tls.Config, error) {
		return security.ClientTLS(certKey[0], certKey[1], caFile, host)
	}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// The response's Self is accepted only under the certificate's identity:
// a server holding node-b's certificate claiming to be node-c (with a
// watermark nothing can beat, at an address we never dialled) is
// ErrIdentity — node-c never goes live, and no poisoned watermark is
// kept.
func TestAnnounceToRejectsLyingSelf(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := gossipMaterial(t, dir, "node-a", "node-b", "node-c")
	roster := []string{"node-a", "node-b", "node-c"}

	// node-b's certificate; the body claims node-c at an evil address.
	answer := announceResponse{Status: "accepted",
		Self: membership.Announcement{ID: "node-c", Address: "https://evil:9444", Incarnation: ^uint64(0), Sequence: ^uint64(0)}}
	addr := fakePeerServer(t, certs["node-b"][0], certs["node-b"][1], http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteJSONTest(w, answer)
	}))

	g := unitGossip(t, "node-a", caFile, certs["node-a"], roster)
	if err := g.announceTo(context.Background(), addr, "", g.self()); err != nil {
		t.Fatalf("exchange: %v", err)
	}
	if _, live := g.live("node-c"); live {
		t.Fatal("node-c went live from a lying self")
	}
	if wm := g.table.Watermarks(); wm["node-c"] != [2]uint64{} {
		t.Fatalf("poisoned watermark kept: %v", wm)
	}
	if wm := g.table.Watermarks(); len(wm) != 0 {
		t.Fatalf("a lying self left anything behind: %v", wm)
	}

	// the same certificate telling the truth: node-b's own announcement
	// is accepted under the identity the certificate proved, and node-b
	// goes live with that watermark
	addr2 := fakePeerServer(t, certs["node-b"][0], certs["node-b"][1], http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteJSONTest(w, announceResponse{Status: "accepted",
			Self: announcement0("node-b", "https://node-b:9444", 1, 5)})
	}))
	if err := g.announceTo(context.Background(), addr2, "", g.self()); err != nil {
		t.Fatalf("honest exchange: %v", err)
	}
	if wm := g.table.Watermarks(); wm["node-b"] != [2]uint64{1, 5} {
		t.Fatalf("honest self not accepted under the cert identity: %v", wm)
	}
	if _, live := g.live("node-b"); !live {
		t.Fatal("honest self did not make node-b live")
	}
}

func announcement0(id, addr string, inc, seq uint64) membership.Announcement {
	return membership.Announcement{ID: id, Address: addr, Incarnation: inc, Sequence: seq}
}

// Candidates are validated before they are stored: a bad ID, an
// unenrolled ID, a bad address and this node itself are all ignored, and
// the store never exceeds the bound.
func TestAnnounceToValidatesCandidates(t *testing.T) {
	dir := t.TempDir()
	roster := make([]string, 0, 44)
	roster = append(roster, "node-a")
	for i := 0; i < 40; i++ {
		roster = append(roster, fmt.Sprintf("node-b%02d", i))
	}
	// on the roster, so only their BAD ADDRESSES can reject them
	roster = append(roster, "node-b91", "node-b92")
	caFile, certs := gossipMaterial(t, dir, "node-a", "node-b01")

	// IDs that appear ONLY with a bad address: removing the address
	// check would store them
	var cands []candidate
	cands = append(cands,
		candidate{ID: "bad id!", Address: "https://node-b90:9444"},
		candidate{ID: "node-x", Address: "https://node-x:9444"},    // not on the roster
		candidate{ID: "node-b91", Address: "http://node-b91:9444"}, // plain http, its only appearance
		candidate{ID: "node-b92", Address: "https://0.0.0.0:9444"}, // unspecified, its only appearance
		candidate{ID: "node-a", Address: "https://node-a:9444"},    // ourselves
	)
	// 20 valid candidates in this response, distinct from the bad ones
	for i := 0; i < 20; i++ {
		cands = append(cands, candidate{ID: fmt.Sprintf("node-b%02d", i), Address: fmt.Sprintf("https://node-b%02d:9444", i)})
	}
	addr := fakePeerServer(t, certs["node-b01"][0], certs["node-b01"][1], http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteJSONTest(w, announceResponse{Status: "accepted", Self: announcement0("node-b01", "https://node-b01:9444", 1, 1), Candidates: cands})
	}))

	g := unitGossip(t, "node-a", caFile, certs["node-a"], roster)
	if err := g.announceTo(context.Background(), addr, "", g.self()); err != nil {
		t.Fatalf("exchange: %v", err)
	}
	// a second response with 20 MORE valid candidates: the store caps at
	// the 32 bound even across responses
	addr3 := fakePeerServer(t, certs["node-b01"][0], certs["node-b01"][1], http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var more []candidate
		for i := 20; i < 40; i++ {
			more = append(more, candidate{ID: fmt.Sprintf("node-b%02d", i), Address: fmt.Sprintf("https://node-b%02d:9444", i)})
		}
		WriteJSONTest(w, announceResponse{Status: "accepted", Self: announcement0("node-b01", "https://node-b01:9444", 1, 2), Candidates: more})
	}))
	if err := g.announceTo(context.Background(), addr3, "node-b01", g.self()); err != nil {
		t.Fatalf("second exchange: %v", err)
	}
	// a response over the per-response bound is rejected wholesale — a
	// different line from the store cap
	addr4 := fakePeerServer(t, certs["node-b01"][0], certs["node-b01"][1], http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var over []candidate
		for i := 0; i < 33; i++ {
			over = append(over, candidate{ID: fmt.Sprintf("node-b%02d", i), Address: fmt.Sprintf("https://node-b%02d:9444", i)})
		}
		WriteJSONTest(w, announceResponse{Status: "accepted", Self: announcement0("node-b01", "https://node-b01:9444", 1, 3), Candidates: over})
	}))
	if err := g.announceTo(context.Background(), addr4, "node-b01", g.self()); err == nil || !strings.Contains(err.Error(), "candidates") {
		t.Fatalf("over-bound response: %v", err)
	}
	g.mu.Lock()
	stored := len(g.cands)
	_, selfStored := g.cands["node-a"]
	_, badStored := g.cands["node-x"]
	_, httpStored := g.cands["node-b91"]
	_, unspecifiedStored := g.cands["node-b92"]
	g.mu.Unlock()
	if selfStored || badStored || httpStored || unspecifiedStored {
		t.Fatalf("invalid candidate stored: self=%v x=%v http=%v unspec=%v", selfStored, badStored, httpStored, unspecifiedStored)
	}
	if stored != gossipCandidates {
		t.Fatalf("candidate store should be capped at %d, has %d", gossipCandidates, stored)
	}
}

// The dialling rule: announcing to a member checks that the server
// certificate's identity equals the member we expect.
func TestAnnounceToChecksExpectedIdentity(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := gossipMaterial(t, dir, "node-a", "node-b", "node-c")
	addr := fakePeerServer(t, certs["node-b"][0], certs["node-b"][1], http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteJSONTest(w, announceResponse{Status: "accepted"})
	}))
	g := unitGossip(t, "node-a", caFile, certs["node-a"], []string{"node-a", "node-b", "node-c"})
	err := g.announceTo(context.Background(), addr, "node-c", g.self())
	if err == nil || !strings.Contains(err.Error(), "expected node-c") {
		t.Fatalf("expected-identity check: %v", err)
	}
	// cancellation reaches an in-flight exchange
	ctx, cancel := context.WithCancel(context.Background())
	slow := fakePeerServer(t, certs["node-b"][0], certs["node-b"][1], http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
		WriteJSONTest(w, announceResponse{Status: "accepted"})
	}))
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	start := time.Now()
	if err := g.announceTo(ctx, slow, "node-b", g.self()); err == nil {
		t.Fatal("cancelled exchange succeeded")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("cancellation did not reach the exchange: %s", elapsed)
	}
}

// A stopped node expires from its peers' view after the TTL.
func TestGossipExpiry(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := gossipMaterial(t, dir, "node-a", "node-b")
	pool := x509.NewCertPool()
	caPEM, _ := os.ReadFile(caFile)
	pool.AppendCertsFromPEM(caPEM)
	roster := []string{"node-a", "node-b"}

	cA := gossipNode(t, "node-a", caFile, certs["node-a"], nil, roster)
	_, stopA := startSecureNode(t, cA, pool)
	defer stopA()
	cB := gossipNode(t, "node-b", caFile, certs["node-b"], []string{cA.PeerHTTPAdvert}, roster)
	baseB, stopB := startSecureNode(t, cB, pool)
	defer stopB()

	reader := signToken(t, []byte("01234567890123456789012345678901"), "reader")
	api := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}, Timeout: 3 * time.Second}
	seen := false
	deadline := time.Now().Add(15 * time.Second)
	for !seen {
		req, _ := http.NewRequest(http.MethodGet, baseB+"/v1/membership", nil)
		req.Header.Set("Authorization", "Bearer "+reader)
		resp, err := api.Do(req)
		if err == nil {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			if strings.Contains(string(b), `"node-a"`) {
				seen = true
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("node-b never saw node-a live: the expiry test tested nothing")
		}
		time.Sleep(200 * time.Millisecond)
	}

	stopA() // node-a stops announcing; its entry must expire
	stopped := time.Now()
	// TTL 4 s, heartbeat 1 s, plus scheduling slack: expiry well inside
	// 7 s, or liveness is being refreshed by something it should not be
	expiryDeadline := stopped.Add(7 * time.Second)
	for {
		req, _ := http.NewRequest(http.MethodGet, baseB+"/v1/membership", nil)
		req.Header.Set("Authorization", "Bearer "+reader)
		resp, err := api.Do(req)
		if err == nil {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			var view gossipView
			if json.Unmarshal(b, &view) == nil {
				found := false
				for _, p := range view.Live {
					if p.ID == "node-a" {
						found = true
					}
				}
				if !found {
					if since := time.Since(stopped); since > 7*time.Second {
						t.Fatalf("node-a expired but too slowly: %s", since)
					}
					return
				}
			}
		}
		if time.Now().After(expiryDeadline) {
			t.Fatalf("stopped node still live after %s", time.Since(stopped))
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func WriteJSONTest(w http.ResponseWriter, v any) {
	b, _ := json.Marshal(v)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}

// A seed reveals its identity only through its certificate: the roster
// check on dialling is the only gate for seeds, and a CA-signed identity
// that is not enrolled is refused.
func TestAnnounceToSeedRosterCheck(t *testing.T) {
	dir := t.TempDir()
	// node-x is CA-signed but not on this node's roster
	caFile, certs := gossipMaterial(t, dir, "node-a", "node-b", "node-x")
	addr := fakePeerServer(t, certs["node-x"][0], certs["node-x"][1], http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteJSONTest(w, announceResponse{Status: "accepted"})
	}))
	g := unitGossip(t, "node-a", caFile, certs["node-a"], []string{"node-a", "node-b"})
	err := g.announceTo(context.Background(), addr, "", g.self())
	if err == nil || !strings.Contains(err.Error(), "not enrolled") {
		t.Fatalf("unenrolled seed accepted: %v", err)
	}
}

// A request carrying the node's own certificate is self_announce.
func TestAnnounceSelfAnnounceRejected(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := gossipMaterial(t, dir, "node-a", "node-b")
	g := unitGossip(t, "node-a", caFile, certs["node-a"], []string{"node-a", "node-b"})
	// parse node-a's own leaf certificate for the handshake state
	pemBytes, err := os.ReadFile(certs["node-a"][0])
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		t.Fatal("no PEM block")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, announcePath, strings.NewReader(`{"id":"node-a","address":"https://node-a:9444","incarnation":1,"sequence":1}`))
	r.Header.Set("Content-Type", "application/json")
	r.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf}}
	w := httptest.NewRecorder()
	g.handleAnnounce(w, r)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "self_announce") {
		t.Fatalf("self announce: %d %s", w.Code, w.Body.String())
	}
}

// The inflight bound: a full semaphore answers 503 busy.
func TestAnnounceInflightBound(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := gossipMaterial(t, dir, "node-a", "node-b")
	g := unitGossip(t, "node-a", caFile, certs["node-a"], []string{"node-a", "node-b"})
	for i := 0; i < gossipInflight; i++ {
		g.inflight <- struct{}{}
	}
	r := httptest.NewRequest(http.MethodPost, announcePath, strings.NewReader(`{}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	g.handleAnnounce(w, r)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "busy") {
		t.Fatalf("inflight bound: %d %s", w.Code, w.Body.String())
	}
}

// Concurrent saveWatermarks calls: the file must always parse and hold
// every accepted entry — no torn JSON, no lost or rolled-back entries.
func TestSaveWatermarksConcurrently(t *testing.T) {
	dir := t.TempDir()
	roster := make([]string, 0, 51)
	roster = append(roster, "node-a")
	for i := 0; i < 50; i++ {
		roster = append(roster, fmt.Sprintf("node-b%02d", i))
	}
	g, err := newGossip(config.Config{ID: "node-a", Timeout: 2 * time.Second, PeerRoster: roster,
		PeerHTTPAdvert: "https://node-a:9444"}, 1, nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	// Interleave accepts and saves, and repeat the whole trial: a single
	// trial races only sometimes, so 20 rounds make a missing mutex fail
	// every time rather than most times.
	for trial := 0; trial < 20; trial++ {
		var wg sync.WaitGroup
		for i := 0; i < 50; i++ {
			peer := fmt.Sprintf("node-b%02d", i)
			if err := g.table.Accept(membership.Announcement{ID: peer,
				Address: "https://" + peer + ":9444", Incarnation: uint64(trial + 1), Sequence: uint64(i + 1)}, peer, now); err != nil {
				t.Fatal(err)
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				g.saveWatermarks()
			}()
		}
		wg.Wait()
		b, err := os.ReadFile(g.watermarkPath())
		if err != nil {
			t.Fatal(err)
		}
		var wm map[string][2]uint64
		if err := json.Unmarshal(b, &wm); err != nil {
			t.Fatalf("trial %d: concurrent writes left invalid JSON: %v", trial, err)
		}
		// every peer must be present, at this trial's incarnation
		if len(wm) != 50 {
			t.Fatalf("trial %d: entries lost or rolled back: %d of 50", trial, len(wm))
		}
		for i := 0; i < 50; i++ {
			peer := fmt.Sprintf("node-b%02d", i)
			if wm[peer] != [2]uint64{uint64(trial + 1), uint64(i + 1)} {
				t.Fatalf("trial %d: entry %s rolled back: %v", trial, peer, wm[peer])
			}
		}
	}
}

// Restore, without the network: a second gossip on the same state
// directory restores the saved watermarks, refuses the old announcement
// as a replay, and invents no liveness.
func TestRestoreWatermarksUnit(t *testing.T) {
	dir := t.TempDir()
	roster := []string{"node-a", "node-b", "node-c"}
	c := config.Config{ID: "node-a", Timeout: 2 * time.Second, PeerRoster: roster,
		PeerHTTPAdvert: "https://node-a:9444"}
	g1, err := newGossip(c, 1, nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	old := membership.Announcement{ID: "node-b", Address: "https://node-b:9444", Incarnation: 1, Sequence: 7}
	if err := g1.table.Accept(old, "node-b", now); err != nil {
		t.Fatal(err)
	}
	g1.saveWatermarks()

	g2, err := newGossip(c, 2, nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := g2.restoreWatermarks(); err != nil {
		t.Fatal(err)
	}
	// the restored watermark refuses the pre-restart announcement
	if err := g2.table.Accept(old, "node-b", now.Add(time.Second)); !errors.Is(err, membership.ErrReplay) {
		t.Fatalf("restored watermark did not refuse the old announcement: %v", err)
	}
	// and no peer is live: restore invents no liveness
	if len(g2.table.Snapshot()) != 0 {
		t.Fatalf("restore invented liveness: %v", g2.table.Snapshot())
	}
	// a newer announcement still succeeds
	newer := old
	newer.Sequence = 8
	if err := g2.table.Accept(newer, "node-b", now.Add(2*time.Second)); err != nil {
		t.Fatalf("newer announcement refused after restore: %v", err)
	}
}

// The response sequence: Self is left out before any completed round, and
// a round in flight does not advertise its own sequence early.
func TestResponseSequenceLifecycle(t *testing.T) {
	dir := t.TempDir()
	roster := []string{"node-a", "node-b"}
	g, err := newGossip(config.Config{ID: "node-a", Timeout: 2 * time.Second, PeerRoster: roster,
		PeerHTTPAdvert: "https://node-a:9444"}, 1, nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	if seq := g.currentSeq(); seq != 0 {
		t.Fatalf("Self before the first round: %d", seq)
	}
	// self() allocates the next sequence, but until the round finishes
	// the response must not carry it
	first := g.self()
	if first.Sequence != 1 {
		t.Fatalf("first heartbeat sequence: %d", first.Sequence)
	}
	if seq := g.currentSeq(); seq != 0 {
		t.Fatalf("in-flight round advertised its sequence early: %d", seq)
	}
	g.roundDone(first.Sequence)
	if seq := g.currentSeq(); seq != 1 {
		t.Fatalf("completed round not advertised: %d", seq)
	}
	// and a stale staging file from a crash is cleared at startup
	if err := os.WriteFile(filepath.Join(dir, "watermarks-999.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	g3, err := newGossip(config.Config{ID: "node-a", Timeout: 2 * time.Second, PeerRoster: roster,
		PeerHTTPAdvert: "https://node-a:9444"}, 1, nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := g3.restoreWatermarks(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "watermarks-999.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale staging file not cleared: %v", err)
	}
}
