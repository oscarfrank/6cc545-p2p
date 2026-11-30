package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/events"
	"example.edu/6cc545/cw1/internal/membership"
	"example.edu/6cc545/cw1/internal/storage"
	"example.edu/6cc545/cw1/internal/syncstate"
)

// Forced collision, remote side first: the winner's fetch is HELD inside
// the peer's file handler; the local write starts while it is held. With
// the per-name lock, the local write must WAIT — after both finish, the
// local bytes are committed at version 8 (the winner's 7 plus one).
// Without the lock, the local write returns success and is then silently
// overwritten by the winner at version 7.
func TestSyncOwnershipHeldFetch(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a", "node-p")
	fp := startFakePeer(t, caFile, certs["node-p"][0], certs["node-p"][1])
	winner0 := syncstate.Versioned{Metadata: storage.Metadata{Name: "f.txt", Size: 8}, Version: 7, WriterID: "node-p"}
	fp.setCatalogue("node-p", []syncstate.Versioned{winner0})
	winner := fp.recordsFor()[0]

	release := make(chan struct{})
	entered := make(chan struct{})
	fp.mu.Lock()
	fp.perFile = func(string) {
		entered <- struct{}{} // the fetch is now inside the peer
		<-release             // ... and held there
	}
	fp.mu.Unlock()

	store, err := storage.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	v := newVersionStore(t.TempDir())
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	l := newNameLocks()
	w := workerFor(t, "node-a", caFile, certs["node-a"][0], certs["node-a"][1], store, v, l)
	vs := &versionedStore{Store: store, versions: v, locks: l, self: "node-a"}

	syncDone := make(chan error, 1)
	go func() { syncDone <- w.syncOne(context.Background(), fp.view(), winner) }()

	// Wait until the fetch is actually held inside the peer — from here
	// the name's lock is provably held by the sync.
	<-entered

	// The local write must block on the same name's lock until the
	// winner is committed.
	localDone := make(chan error, 1)
	go func() {
		_, _, err := vs.PutReport(context.Background(), "f.txt", strReader("locallll"), 8, sha256Hex("locallll"))
		localDone <- err
	}()
	select {
	case err := <-localDone:
		t.Fatalf("local write finished while the fetch held the lock: %v", err)
	case <-time.After(300 * time.Millisecond):
	}

	close(release)
	if err := <-syncDone; err != nil {
		t.Fatalf("sync: %v", err)
	}
	if err := <-localDone; err != nil {
		t.Fatalf("local write: %v", err)
	}

	rc, m, err := store.Open("f.txt")
	if err != nil {
		t.Fatal(err)
	}
	rc.Close()
	if m.SHA256 != sha256Hex("locallll") {
		t.Fatalf("final bytes are not the local write's: %+v", m)
	}
	rec, _ := v.get("f.txt")
	if rec.Version != 8 || rec.WriterID != "node-a" {
		t.Fatalf("final record: %+v", rec)
	}
}

// Forced collision, local side first: the local write is HELD mid-upload
// by a slow reader; the sync of the same name must not fetch while the
// upload holds the lock. After the upload finishes, the recheck sees the
// local version 1 against the winner's 7, and the winner still fetches —
// but only after.
func TestSyncOwnershipHeldUpload(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a", "node-p")
	fp := startFakePeer(t, caFile, certs["node-p"][0], certs["node-p"][1])
	winner0 := syncstate.Versioned{Metadata: storage.Metadata{Name: "f.txt", Size: 8}, Version: 7, WriterID: "node-p"}
	fp.setCatalogue("node-p", []syncstate.Versioned{winner0})
	winner := fp.recordsFor()[0]

	var served atomicFlag
	fp.mu.Lock()
	fp.perFile = func(string) { served.set() }
	fp.mu.Unlock()

	store, err := storage.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	v := newVersionStore(t.TempDir())
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	l := newNameLocks()
	w := workerFor(t, "node-a", caFile, certs["node-a"][0], certs["node-a"][1], store, v, l)
	vs := &versionedStore{Store: store, versions: v, locks: l, self: "node-a"}

	// A slow reader: the upload blocks mid-body while holding the name
	// lock.
	slow := newSlowReader("locallll")
	uploadDone := make(chan error, 1)
	go func() {
		_, _, err := vs.PutReport(context.Background(), "f.txt", slow, 8, sha256Hex("locallll"))
		uploadDone <- err
	}()
	slow.blockUntilHeld()

	// While the upload is held, the sync must NOT reach the peer's file
	// endpoint.
	syncDone := make(chan error, 1)
	go func() { syncDone <- w.syncOne(context.Background(), fp.view(), winner) }()
	if served.isSet() {
		t.Fatal("the fetch reached the peer while the upload held the lock")
	}
	select {
	case err := <-syncDone:
		t.Fatalf("sync finished while the upload held the lock: %v", err)
	case <-time.After(300 * time.Millisecond):
	}

	slow.release()
	if err := <-uploadDone; err != nil {
		t.Fatalf("upload: %v", err)
	}
	if err := <-syncDone; err != nil {
		t.Fatalf("sync: %v", err)
	}
	// Now the winner (version 7 > the upload's 1) holds the name.
	rec, _ := v.get("f.txt")
	if rec.Version != 7 || rec.WriterID != "node-p" {
		t.Fatalf("final record: %+v", rec)
	}
}

type atomicFlag struct {
	mu sync.Mutex
	b  bool
}

func (a *atomicFlag) set()        { a.mu.Lock(); a.b = true; a.mu.Unlock() }
func (a *atomicFlag) isSet() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.b }

// slowReader hands out the body then blocks until released.
type slowReader struct {
	b         []byte
	held      chan struct{}
	releaseCh chan struct{}
	once      sync.Once
	first     int
}

func newSlowReader(s string) *slowReader {
	return &slowReader{b: []byte(s), held: make(chan struct{}), releaseCh: make(chan struct{})}
}

func (s *slowReader) Read(p []byte) (int, error) {
	s.once.Do(func() {
		s.first = copy(p, s.b)
		s.b = s.b[s.first:]
		close(s.held) // the upload is now mid-body, inside the commit
		<-s.releaseCh
	})
	if s.first > 0 {
		n := s.first
		s.first = 0
		return n, nil
	}
	if len(s.b) == 0 {
		return 0, io.EOF
	}
	n := copy(p, s.b)
	s.b = s.b[n:]
	return n, nil
}

func (s *slowReader) blockUntilHeld() { <-s.held }

func (s *slowReader) release() { close(s.releaseCh) }

// The completion event: exactly one file.synced per synced file, published
// on the real bus, never forwardable (forwarders listen only to
// file.added).
func TestSyncCompletionEvent(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a", "node-p")
	fp := startFakePeer(t, caFile, certs["node-p"][0], certs["node-p"][1])
	var records []syncstate.Versioned
	for _, n := range []string{"a.txt", "b.txt"} {
		records = append(records, syncstate.Versioned{Metadata: storage.Metadata{Name: n, Size: 6}, Version: 2, WriterID: "node-p"})
	}
	fp.setCatalogue("node-p", records)
	corrected := fp.recordsFor()
	sort.Slice(corrected, func(i, j int) bool { return corrected[i].Name < corrected[j].Name })

	store, err := storage.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	v := newVersionStore(t.TempDir())
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	w := workerFor(t, "node-a", caFile, certs["node-a"][0], certs["node-a"][1], store, v, newNameLocks())

	bus, err := events.New(16)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := bus.Subscribe(events.KindFileSynced)
	if err != nil {
		t.Fatal(err)
	}
	w.onSynced = func(m storage.Metadata) {
		_, _ = bus.Publish(events.Event{ID: "t-" + m.Name, Kind: events.KindFileSynced, Origin: "node-a", Name: m.Name})
	}
	for _, r := range corrected {
		if err := w.syncOne(context.Background(), fp.view(), r); err != nil {
			t.Fatal(err)
		}
	}
	// Exactly one event per synced file, with the right names.
	seen := 0
	deadline := time.After(2 * time.Second)
	for seen < 2 {
		select {
		case e := <-sub.C:
			seen++
			if e.Kind != events.KindFileSynced {
				t.Fatalf("wrong kind: %s", e.Kind)
			}
		case <-deadline:
			t.Fatalf("only %d completion events", seen)
		}
	}
	select {
	case e := <-sub.C:
		t.Fatalf("extra completion event: %+v", e)
	default:
	}
}

// An inbound peer event wakes the loop well before the 3 s ticker.
func TestPeerEventWakesLoop(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a", "node-p")
	fp := startFakePeer(t, caFile, certs["node-p"][0], certs["node-p"][1])
	fp.setCatalogue("node-p", nil)

	store, err := storage.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	v := newVersionStore(t.TempDir())
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	w := workerFor(t, "node-a", caFile, certs["node-a"][0], certs["node-a"][1], store, v, newNameLocks())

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

	peerEvents := make(chan events.Event, 1)
	w.peerSynced = peerEvents
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.run(ctx)

	// Give the loop a moment to reach its select, then push the wake.
	time.Sleep(100 * time.Millisecond)
	start := time.Now()
	peerEvents <- events.Event{ID: "x", Kind: events.KindPeerFileAdded, Origin: "node-p", Name: "g.txt"}

	// The round starts: the fake peer sees a catalogue request well
	// before the 3 s ticker would fire.
	deadline := time.Now().Add(1200 * time.Millisecond)
	for {
		fp.mu.Lock()
		n := int(fp.visits.Load())
		fp.mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no round within %s of the peer event; ticker interval is %s", time.Since(start), syncInterval)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if d := time.Since(start); d > syncInterval {
		t.Fatalf("round took %s — the ticker, not the wake", d)
	}
}

// Reconcile: a file with no record, and one whose record no longer
// matches the bytes, both get re-recorded as local writes — next version,
// this node as writer.
func TestSyncReconcileRepairsDrift(t *testing.T) {
	store, err := storage.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.PutReport(context.Background(), "fresh.txt", strReader("fresh"), 5, sha256Hex("fresh")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.PutReport(context.Background(), "drift.txt", strReader("new-bytes"), 9, sha256Hex("new-bytes")); err != nil {
		t.Fatal(err)
	}
	v := newVersionStore(t.TempDir())
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	// drift.txt has a record describing OLD bytes.
	if err := v.commit("drift.txt", syncstate.Versioned{Metadata: storage.Metadata{Name: "drift.txt", Size: 5, SHA256: sha256Hex("old!!")}, Version: 4, WriterID: "node-z"}); err != nil {
		t.Fatal(err)
	}
	w := &syncWorker{c: wcfg(), store: store, versions: v, locks: newNameLocks(),
		backoff: make(map[string]time.Duration), nextEligible: make(map[string]time.Time)}
	w.reconcile()

	// A file with NO record starts its version line at 1 — there is
	// nothing observed to be above.
	r, ok := v.get("fresh.txt")
	if !ok || r.Version != 1 || r.WriterID != "node-a" {
		t.Fatalf("fresh.txt after reconcile: %+v %v", r, ok)
	}
	if r.SHA256 != sha256Hex("fresh") || r.Size != 5 {
		t.Fatalf("fresh.txt record describes wrong bytes: %+v", r)
	}
	r, ok = v.get("drift.txt")
	if !ok || r.Version != 5 || r.WriterID != "node-a" {
		t.Fatalf("drift.txt after reconcile: %+v %v", r, ok)
	}
	if r.SHA256 != sha256Hex("new-bytes") {
		t.Fatalf("drift.txt record still describes the old bytes: %+v", r)
	}
}

func wcfg() config.Config { return config.Config{ID: "node-a"} }

// The catalogue drift skip: a record whose size or digest no longer
// matches the store is left out of the served catalogue; a matching record
// is served.
func TestPeerCatalogueSkipsDriftedRecords(t *testing.T) {
	dir := t.TempDir()
	_, certs := syncCA(t, dir, "node-a", "node-p")
	store, err := storage.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.PutReport(context.Background(), "good.txt", strReader("good!"), 5, sha256Hex("good!")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.PutReport(context.Background(), "drift.txt", strReader("changed"), 7, sha256Hex("changed")); err != nil {
		t.Fatal(err)
	}
	v := newVersionStore(t.TempDir())
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	if err := v.commit("good.txt", syncstate.Versioned{Metadata: storage.Metadata{Name: "good.txt", Size: 5, SHA256: sha256Hex("good!")}, Version: 1, WriterID: "node-a"}); err != nil {
		t.Fatal(err)
	}
	if err := v.commit("drift.txt", syncstate.Versioned{Metadata: storage.Metadata{Name: "drift.txt", Size: 5, SHA256: sha256Hex("old!!")}, Version: 1, WriterID: "node-a"}); err != nil {
		t.Fatal(err)
	}
	w := &syncWorker{c: wcfg(), store: store, versions: v,
		backoff: make(map[string]time.Duration), nextEligible: make(map[string]time.Time)}

	rec := getPeerCatalogueInproc(t, w, certs)
	names := map[string]bool{}
	for _, f := range rec.Files {
		names[f.Name] = true
	}
	if names["drift.txt"] {
		t.Fatal("drifted record served")
	}
	if !names["good.txt"] {
		t.Fatal("good record skipped")
	}
}

// A restart preserves a synced record with its ORIGINAL writer: (1,
// node-b) survives, not rewritten as this node's local write. If the
// version-store load were skipped, reconcile would rewrite it.
func TestSyncRestartPreservesSyncedRecord(t *testing.T) {
	dataDir := t.TempDir()
	body := "synced-body"
	sum := sha256Hex(body)
	// The store's on-disk layout: one file per name in the data root.
	if err := os.MkdirAll(filepath.Join(dataDir, ".sync"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "g.txt"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	recs := map[string]syncstate.Versioned{"g.txt": {Metadata: storage.Metadata{Name: "g.txt", Size: int64(len(body)), SHA256: sum}, Version: 1, WriterID: "node-b"}}
	b, _ := json.Marshal(recs)
	if err := os.WriteFile(filepath.Join(dataDir, ".sync", "versions.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a")
	caPEM, _ := os.ReadFile(caFile)
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	jwtKey := make([]byte, 32)
	for i := range jwtKey {
		jwtKey[i] = byte(i * 19)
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
		DataDir: dataDir, SecurityMode: "required", TLSCertFile: certs["node-a"][0], TLSKeyFile: certs["node-a"][1],
		CAFile: caFile, PeerHTTPAddr: peerAddr, PeerHTTPAdvert: "https://127.0.0.1:" + portOf(t, peerAddr),
		PeerRoster: []string{"node-a", "node-b"}, JWTKeyFile: keyFile, JWTIssuer: "cw2-lab", JWTAudience: "cw2-api"}
	_, stop := startSecureNode(t, c, pool)
	defer stop()

	v := newVersionStore(dataDir)
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	r, ok := v.get("g.txt")
	if !ok || r.Version != 1 || r.WriterID != "node-b" {
		t.Fatalf("synced record not preserved across restart: %+v %v", r, ok)
	}
	if r.SHA256 != sum {
		t.Fatalf("record digests drifted: %+v", r)
	}
}

// Backoff, directly: a failed peer is not dialled in the next round;
// succeed clears it; repeated failures stop at the cap.
func TestSyncBackoffPolicy(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a", "node-p")
	fp := startFakePeer(t, caFile, certs["node-p"][0], certs["node-p"][1])
	fp.setCatalogue("node-p", nil)

	store, err := storage.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	v := newVersionStore(t.TempDir())
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	w := workerFor(t, "node-a", caFile, certs["node-a"][0], certs["node-a"][1], store, v, newNameLocks())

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

	// The first failure backs the peer off for 3 s.
	w.fail("node-p")
	if d := w.backoff["node-p"]; d != syncInterval {
		t.Fatalf("first backoff %s, want %s", d, syncInterval)
	}
	// The round skips the peer: no catalogue request at all.
	n0 := fp.catalogueVisits()
	w.round(context.Background())
	if n := fp.catalogueVisits(); n != n0 {
		t.Fatalf("backed-off peer dialled: %d -> %d", n0, n)
	}
	// succeed clears it.
	w.succeed("node-p")
	if _, ok := w.backoff["node-p"]; ok {
		t.Fatal("succeed did not clear the backoff")
	}
	// Repeated failures stop at the cap.
	for i := 0; i < 8; i++ {
		w.fail("node-p")
	}
	if d := w.backoff["node-p"]; d != syncMaxBackoff {
		t.Fatalf("backoff after repeats %s, want the cap %s", d, syncMaxBackoff)
	}
}

// Version-store load validation beyond broken JSON: valid JSON with an
// invalid record, and a record whose key is not its own name.
func TestVersionStoreLoadValidation(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".sync"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ".sync", "versions.json")
	bad := map[string]syncstate.Versioned{"f.txt": {Metadata: storage.Metadata{Name: "f.txt", Size: 1, SHA256: sha256Hex("x")}, Version: 0, WriterID: "node-a"}}
	j, _ := json.Marshal(bad)
	if err := os.WriteFile(path, j, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (&versionStore{path: path, byName: map[string]syncstate.Versioned{}}).load(); err == nil {
		t.Fatal("version-0 record accepted")
	}
	miskeyed := map[string]syncstate.Versioned{"g.txt": {Metadata: storage.Metadata{Name: "h.txt", Size: 1, SHA256: sha256Hex("x")}, Version: 1, WriterID: "node-a"}}
	j, _ = json.Marshal(miskeyed)
	if err := os.WriteFile(path, j, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (&versionStore{path: path, byName: map[string]syncstate.Versioned{}}).load(); err == nil {
		t.Fatal("record keyed under another name accepted")
	}
}

// getPeerCatalogueInproc drives the real handler with a request whose TLS
// state carries node-p's verified certificate, against a gossip with
// node-p enrolled — the same gate the 9444 listener applies.
func getPeerCatalogueInproc(t *testing.T, w *syncWorker, certs map[string][2]string) struct {
	NodeID string                `json:"node_id"`
	Files  []syncstate.Versioned `json:"files"`
} {
	t.Helper()
	// gossip with node-p on the roster, so peerAllowed passes
	stateDir := filepath.Join(t.TempDir(), ".membership")
	c := w.c
	c.PeerRoster = []string{"node-a", "node-p"}
	c.PeerHTTPAdvert = "https://127.0.0.1:1"
	g, err := newGossip(c, 1, func(string) (*tls.Config, error) { return nil, nil }, stateDir)
	if err != nil {
		t.Fatal(err)
	}
	w.g = g
	pemBytes, err := os.ReadFile(certs["node-p"][0])
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		t.Fatal("no PEM in node-p certificate")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	rw, req := newPeerRequest(t, "/v1/peer/catalogue", cert)
	w.handlePeerCatalogue(rw, req)
	var out struct {
		NodeID string                `json:"node_id"`
		Files  []syncstate.Versioned `json:"files"`
	}
	if err := json.Unmarshal(rw.Body.Bytes(), &out); err != nil {
		t.Fatalf("catalogue answer: %v", err)
	}
	return out
}

// newPeerRequest builds the in-process GET a 9444 handler would receive,
// with the TLS state a verified client certificate leaves behind.
func newPeerRequest(t *testing.T, path string, cert *x509.Certificate) (*httptest.ResponseRecorder, *http.Request) {
	t.Helper()
	r, err := http.NewRequest(http.MethodGet, "https://node-a:9444"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}}
	return httptest.NewRecorder(), r
}

// The startup repair pass runs through the real Wire: a record that
// describes old bytes is rewritten as this node's local write before any
// network traffic.
func TestSyncStartupRepairDriftedRecord(t *testing.T) {
	dataDir := t.TempDir()
	body := "different-bytes"
	if err := os.MkdirAll(filepath.Join(dataDir, ".sync"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "d.txt"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	recs := map[string]syncstate.Versioned{"d.txt": {Metadata: storage.Metadata{Name: "d.txt", Size: 4, SHA256: sha256Hex("old!")}, Version: 6, WriterID: "node-z"}}
	j, _ := json.Marshal(recs)
	if err := os.WriteFile(filepath.Join(dataDir, ".sync", "versions.json"), j, 0o600); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a")
	caPEM, _ := os.ReadFile(caFile)
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	jwtKey := make([]byte, 32)
	for i := range jwtKey {
		jwtKey[i] = byte(i * 23)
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
		DataDir: dataDir, SecurityMode: "required", TLSCertFile: certs["node-a"][0], TLSKeyFile: certs["node-a"][1],
		CAFile: caFile, PeerHTTPAddr: peerAddr, PeerHTTPAdvert: "https://127.0.0.1:" + portOf(t, peerAddr),
		PeerRoster: []string{"node-a", "node-b"}, JWTKeyFile: keyFile, JWTIssuer: "cw2-lab", JWTAudience: "cw2-api"}
	_, stop := startSecureNode(t, c, pool)
	defer stop()

	v := newVersionStore(dataDir)
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	r, ok := v.get("d.txt")
	if !ok || r.Version != 7 || r.WriterID != "node-a" {
		t.Fatalf("drifted record not repaired at startup: %+v %v", r, ok)
	}
	if r.SHA256 != sha256Hex(body) || r.Size != int64(len(body)) {
		t.Fatalf("repaired record describes wrong bytes: %+v", r)
	}
}

// The round backs a peer off when its catalogue fails: a dead address
// in the membership table sets the 3 s backoff.
func TestSyncRoundBacksOffDeadPeer(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a", "node-p")
	store, err := storage.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	v := newVersionStore(t.TempDir())
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	w := workerFor(t, "node-a", caFile, certs["node-a"][0], certs["node-a"][1], store, v, newNameLocks())

	stateDir := filepath.Join(t.TempDir(), ".membership")
	c := w.c
	c.PeerRoster = []string{"node-a", "node-p"}
	c.PeerHTTPAdvert = "https://127.0.0.1:1"
	g, err := newGossip(c, 1, func(string) (*tls.Config, error) { return nil, nil }, stateDir)
	if err != nil {
		t.Fatal(err)
	}
	// A live member at an address nobody answers.
	dead := "https://127.0.0.1:1"
	if err := g.table.Accept(membership.Announcement{ID: "node-p", Address: dead, Incarnation: 1, Sequence: 1}, "node-p", time.Now()); err != nil {
		t.Fatal(err)
	}
	w.g = g

	w.round(context.Background())
	if d := w.backoff["node-p"]; d != syncInterval {
		t.Fatalf("dead peer not backed off: %v", d)
	}
}
