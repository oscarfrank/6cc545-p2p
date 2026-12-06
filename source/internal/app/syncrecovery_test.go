package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/membership"
	"example.edu/6cc545/cw1/internal/storage"
	"example.edu/6cc545/cw1/internal/syncstate"
)

// gossipWith builds a real gossip whose table holds the fake peer as a
// live member, wired into the worker.
func gossipWith(t *testing.T, w *syncWorker, fp *fakePeer) {
	t.Helper()
	stateDir := filepath.Join(t.TempDir(), ".membership")
	c := w.c
	c.PeerRoster = []string{"node-a", "node-p"}
	c.PeerHTTPAdvert = "https://127.0.0.1:1"
	g, err := newGossip(c, 1, func(string) (*tls.Config, error) { return nil, nil }, stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.table.Accept(membership.Announcement{ID: "node-p", Address: fp.view().Origin, Incarnation: 1, Sequence: 1}, "node-p", time.Now()); err != nil {
		t.Fatal(err)
	}
	w.g = g
}

// A stopped peer: the round that finds it dead is bounded, applies the
// backoff, and preserves the state the earlier successful round built.
func TestSyncStoppedPeer(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a", "node-p")
	fp := startFakePeer(t, caFile, certs["node-p"][0], certs["node-p"][1])
	rec0 := syncstate.Versioned{Metadata: storage.Metadata{Name: "live.txt", Size: 8}, Version: 1, WriterID: "node-p"}
	fp.setCatalogue("node-p", []syncstate.Versioned{rec0})
	corrected := fp.recordsFor()

	store, err := storage.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	v := newVersionStore(t.TempDir())
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	w := workerFor(t, "node-a", caFile, certs["node-a"][0], certs["node-a"][1], store, v, newNameLocks())
	gossipWith(t, w, fp)

	// The peer is alive: the round converges.
	ctx := context.Background()
	w.round(ctx)
	if _, ok := v.get("live.txt"); !ok {
		t.Fatal("first round did not converge")
	}

	// The peer stops. The next round must be bounded (connection refused
	// is immediate; the timeout is the ceiling), back the peer off, and
	// leave the converged state untouched.
	fp.stop()
	start := time.Now()
	w.round(ctx)
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("round against a stopped peer took %s", d)
	}
	if d := w.backoff["node-p"]; d != syncInterval {
		t.Fatalf("stopped peer not backed off: %v", d)
	}
	if _, ok := v.get("live.txt"); !ok {
		t.Fatal("converged record lost to a stopped peer")
	}
	rc, m, err := store.Open("live.txt")
	if err != nil {
		t.Fatal(err)
	}
	rc.Close()
	if m.SHA256 != corrected[0].SHA256 {
		t.Fatalf("converged bytes changed: %+v", m)
	}
}

// Expired membership: a member past its TTL is not in the live view, so
// the round does not dial it at all.
func TestSyncExpiredMembershipNotDialled(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a", "node-p")
	fp := startFakePeer(t, caFile, certs["node-p"][0], certs["node-p"][1])
	rec0 := syncstate.Versioned{Metadata: storage.Metadata{Name: "gone.txt", Size: 8}, Version: 1, WriterID: "node-p"}
	fp.setCatalogue("node-p", []syncstate.Versioned{rec0})

	store, err := storage.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	v := newVersionStore(t.TempDir())
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	w := workerFor(t, "node-a", caFile, certs["node-a"][0], certs["node-a"][1], store, v, newNameLocks())
	gossipWith(t, w, fp)

	// Positive control first: while the member is live, the round dials
	// it and converges its file.
	n0 := fp.catalogueVisits()
	w.round(context.Background())
	if n := fp.catalogueVisits(); n == n0 {
		t.Fatal("the live member was never dialled - the expiry assertion below would prove nothing")
	}
	r, ok := v.get("gone.txt")
	if !ok || r.Version != 1 || r.WriterID != "node-p" {
		t.Fatalf("live member's file not converged: %+v %v", r, ok)
	}

	// The member's last announcement is older than the TTL: it expires
	// from the table, and the next round must not dial it at all - the
	// catalogue count stays flat and the converged record is untouched.
	w.g.table.Expire(time.Now().Add(gossipTTL + time.Second))
	n1 := fp.catalogueVisits()
	w.round(context.Background())
	if n := fp.catalogueVisits(); n != n1 {
		t.Fatalf("expired member dialled: %d -> %d catalogue requests", n1, n)
	}
	r, ok = v.get("gone.txt")
	if !ok || r.Version != 1 || r.WriterID != "node-p" {
		t.Fatalf("record changed by the expiry round: %+v %v", r, ok)
	}
}

// Replay: identical metadata delivered again plans nothing — no new
// fetches, no new completion events, the records unchanged.
func TestSyncReplayQuiet(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a", "node-p")
	fp := startFakePeer(t, caFile, certs["node-p"][0], certs["node-p"][1])
	rec0 := syncstate.Versioned{Metadata: storage.Metadata{Name: "same.txt", Size: 8}, Version: 3, WriterID: "node-p"}
	fp.setCatalogue("node-p", []syncstate.Versioned{rec0})

	store, err := storage.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	v := newVersionStore(t.TempDir())
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	w := workerFor(t, "node-a", caFile, certs["node-a"][0], certs["node-a"][1], store, v, newNameLocks())
	gossipWith(t, w, fp)

	var events atomic.Int32
	w.onSynced = func(storage.Metadata) { events.Add(1) }
	w.round(context.Background())
	if events.Load() != 1 {
		t.Fatalf("first round published %d completion events, want 1", events.Load())
	}
	n0 := fp.catalogueVisits()
	f0 := fp.fileRequests()

	// The same catalogue again — the replay. No fetch, no event.
	w.round(context.Background())
	if n := fp.catalogueVisits(); n != n0+1 {
		t.Fatalf("catalogue not re-fetched: %d -> %d", n0, n)
	}
	if f := fp.fileRequests(); f != f0 {
		t.Fatalf("replayed metadata re-fetched: %d -> %d file requests", f0, f)
	}
	if events.Load() != 1 {
		t.Fatalf("replay published events: %d", events.Load())
	}
	r, _ := v.get("same.txt")
	if r.Version != 3 || r.WriterID != "node-p" {
		t.Fatalf("record changed by replay: %+v", r)
	}
}

// A truncated transfer: the body ends mid-stream, and afterwards the
// name is nowhere — not in the store, not in the version records, and
// not advertised in the served catalogue. No partial final file.
func TestSyncTruncatedTransferNotAdvertised(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a", "node-p")
	fp := startFakePeer(t, caFile, certs["node-p"][0], certs["node-p"][1])
	rec0 := syncstate.Versioned{Metadata: storage.Metadata{Name: "cut.txt", Size: 8}, Version: 1, WriterID: "node-p"}
	fp.setCatalogue("node-p", []syncstate.Versioned{rec0})
	// The full 8-byte body stays in the fake; the truncation mode is
	// what declares the claimed size and writes only half of it. With
	// the mode off the transfer succeeds, so this test depends on the
	// cut.
	fp.serveTruncated("cut.txt", 8)

	store, err := storage.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	v := newVersionStore(t.TempDir())
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	w := workerFor(t, "node-a", caFile, certs["node-a"][0], certs["node-a"][1], store, v, newNameLocks())
	gossipWith(t, w, fp)

	w.round(context.Background())
	if _, _, err := store.Open("cut.txt"); err == nil {
		t.Fatal("partial file present in the store")
	}
	if _, ok := v.get("cut.txt"); ok {
		t.Fatal("partial file present in the version records")
	}
	// And the served catalogue does not advertise it: the drift skip
	// leaves out any record whose bytes the store does not hold.
	w2 := getPeerCatalogueInproc(t, w, certs)
	for _, f := range w2.Files {
		if f.Name == "cut.txt" {
			t.Fatal("partial file advertised in the served catalogue")
		}
	}
	if _, ok := w.backoff["node-p"]; !ok {
		t.Fatal("truncating peer not backed off")
	}
}

// Shutdown during work: four names against two in-flight workers, both
// transfers held inside the peer and two queued, when the worker's
// context is cancelled; the loop stops promptly (only cancellation can be
// this fast), nothing is committed, and the state survives the next
// start from disk.
func TestSyncShutdownDuringTransfer(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a", "node-p")
	fp := startFakePeer(t, caFile, certs["node-p"][0], certs["node-p"][1])
	// Four names against two in-flight workers: two transfers are held
	// inside the peer and two wait in the work channel.
	var records []syncstate.Versioned
	for i := 1; i <= 4; i++ {
		records = append(records, syncstate.Versioned{Metadata: storage.Metadata{Name: fmt.Sprintf("held-%d.txt", i), Size: 8}, Version: 1, WriterID: "node-p"})
	}
	fp.setCatalogue("node-p", records)

	// The worker's client timeout is 30 s: only cancellation can stop
	// the held fetch inside the 500 ms deadline below — the timeout is
	// never what ends it.
	dataDir := t.TempDir()
	versionDir := t.TempDir()
	store, err := storage.New(dataDir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	v := newVersionStore(versionDir)
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	c30 := workerConfig(t, "node-a", caFile, certs["node-a"][0], certs["node-a"][1], 30*time.Second)
	w := newSyncWorker(c30, nil, store, v, newNameLocks(), nil, func(host, memberID string) (*tls.Config, error) {
		return memberTLSConfig(c30, host, memberID)
	})
	gossipWith(t, w, fp)

	entered := make(chan struct{})
	release := make(chan struct{})
	fp.mu.Lock()
	fp.perFile = func(string) {
		entered <- struct{}{} // the transfer is held inside the peer
		<-release
	}
	fp.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.run(ctx)
	}()
	// A local write wakes the loop so the round starts at once; both
	// workers reach the peer and are held there (the other two names
	// stay queued).
	w.wake()
	for i := 0; i < syncMaxInflight; i++ {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatalf("only %d of %d transfers reached the peer", i, syncMaxInflight)
		}
	}

	// Shutdown while both transfers are in flight and two more are
	// queued. The deadline is well under the 30 s client timeout: only
	// cancellation can return this fast.
	cancel()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("the loop did not stop while transfers were held")
	}
	// Let the held handlers finish; nothing may be committed - not the
	// held names, not the queued ones.
	close(release)
	for i := 1; i <= 4; i++ {
		name := fmt.Sprintf("held-%d.txt", i)
		if _, _, err := store.Open(name); err == nil {
			t.Fatalf("%s committed after shutdown", name)
		}
		if _, ok := v.get(name); ok {
			t.Fatalf("a version record for %s appeared after shutdown", name)
		}
	}

	// The state survives the next start — from DISK, not from the
	// in-memory objects: both directories are reopened fresh, and every
	// held name must be absent straight after reopening (the cancelled
	// round left neither files, records, nor a stray temp that
	// recovery would trip on), then each must arrive once.
	fp.mu.Lock()
	fp.perFile = nil
	fp.mu.Unlock()
	store2, err := storage.New(dataDir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	v2 := newVersionStore(versionDir)
	if err := v2.load(); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		name := fmt.Sprintf("held-%d.txt", i)
		if _, _, err := store2.Open(name); err == nil {
			t.Fatalf("the cancelled transfer left %s on disk", name)
		}
		if _, ok := v2.get(name); ok {
			t.Fatalf("the cancelled transfer left a version record for %s on disk", name)
		}
	}
	w2 := workerFor(t, "node-a", caFile, certs["node-a"][0], certs["node-a"][1], store2, v2, newNameLocks())
	w2.g = w.g
	var events atomic.Int32
	w2.onSynced = func(storage.Metadata) { events.Add(1) }
	w2.round(context.Background())
	for i := 1; i <= 4; i++ {
		name := fmt.Sprintf("held-%d.txt", i)
		if _, _, err := store2.Open(name); err != nil {
			t.Fatalf("%s never completed after restart: %v", name, err)
		}
		r, ok := v2.get(name)
		if !ok || r.Version != 1 || r.WriterID != "node-p" {
			t.Fatalf("restarted record for %s wrong: %+v %v", name, r, ok)
		}
	}
	if n := events.Load(); n != 4 {
		t.Fatalf("restart fired %d completion events, want 4", n)
	}
}

// workerConfig builds the config workerFor uses, with a chosen timeout.
func workerConfig(t *testing.T, selfID, caFile, cert, key string, timeout time.Duration) config.Config {
	t.Helper()
	return config.Config{ID: selfID, Timeout: timeout, TLSCertFile: cert, TLSKeyFile: key, CAFile: caFile}
}

// A client certificate from a DIFFERENT CA is refused by the real node's
// 9444 listener, while an enrolled client from the node's own CA gets
// through on the same endpoint — the positive control that makes the
// rejection mean what it says.
func TestSyncPeerEndpointRefusesForeignCA(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a", "node-b")
	// A second, unrelated CA issuing its own node-b identity: same
	// name, wrong CA.
	dir2 := t.TempDir()
	_, otherCerts := syncCA(t, dir2, "node-b")

	caPEM, err := os.ReadFile(caFile)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	jwtKey := make([]byte, 32)
	for i := range jwtKey {
		jwtKey[i] = byte(i * 29)
	}
	keyFile := filepath.Join(dir, "jwt.key")
	if err := os.WriteFile(keyFile, jwtKey, 0o600); err != nil {
		t.Fatal(err)
	}
	freeAddr := func() string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		a := ln.Addr().String()
		ln.Close()
		return a
	}
	peerAddr := freeAddr()
	c := config.Config{ID: "node-a", HTTP: freeAddr(), GRPC: freeAddr(), Timeout: 2 * time.Second,
		DataDir: t.TempDir(), SecurityMode: "required", TLSCertFile: certs["node-a"][0], TLSKeyFile: certs["node-a"][1],
		CAFile: caFile, PeerHTTPAddr: peerAddr, PeerHTTPAdvert: "https://127.0.0.1:" + portOf(t, peerAddr),
		PeerRoster: []string{"node-a", "node-b"}, JWTKeyFile: keyFile, JWTIssuer: "cw2-lab", JWTAudience: "cw2-api"}
	_, stop := startSecureNode(t, c, pool)
	defer stop()
	base := "https://" + peerAddr

	// clientFor trusts the CA given as the first argument for server
	// verification and presents the given key pair as its client
	// certificate — the foreign and enrolled clients differ in both.
	clientFor := func(ca, cert, key string) *http.Client {
		cert2, err := tls.LoadX509KeyPair(cert, key)
		if err != nil {
			t.Fatal(err)
		}
		caPEM2, err := os.ReadFile(ca)
		if err != nil {
			t.Fatal(err)
		}
		p := x509.NewCertPool()
		p.AppendCertsFromPEM(caPEM2)
		return &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: p, Certificates: []tls.Certificate{cert2}}}, Timeout: 2 * time.Second}
	}
	// The foreign-CA client: the handshake itself must fail.
	foreign := clientFor(caFile, otherCerts["node-b"][0], otherCerts["node-b"][1])
	if _, err := foreign.Get(base + "/v1/peer/catalogue"); err == nil {
		t.Fatal("a client certificate from another CA was accepted by the peer endpoint")
	}
	// The positive control on the same node: an enrolled identity from
	// the node's own CA gets through.
	enrolled := clientFor(caFile, certs["node-b"][0], certs["node-b"][1])
	resp, err := enrolled.Get(base + "/v1/peer/catalogue")
	if err != nil {
		t.Fatalf("enrolled client refused: %v", err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enrolled client got %d, want 200", resp.StatusCode)
	}
}
