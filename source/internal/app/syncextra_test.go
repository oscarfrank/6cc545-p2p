package app

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/membership"
	"example.edu/6cc545/cw1/internal/security"
	"example.edu/6cc545/cw1/internal/storage"
	"example.edu/6cc545/cw1/internal/syncstate"
)

// syncCA builds a self-contained test CA and one certificate per node ID
// (DNS localhost, IP 127.0.0.1, the teaching SPIFFE URI), so the fake
// peers and the worker's per-member clients share one trust root.
func syncCA(t *testing.T, dir string, ids ...string) (string, map[string][2]string) {
	t.Helper()
	newKey := func() *rsa.PrivateKey {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	now := time.Now()
	caKey := newKey()
	caT := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "cw2-sync-ca"},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	caDER, err := x509.CreateCertificate(rand.Reader, caT, caT, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	caFile := filepath.Join(dir, "ca.crt")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	out := make(map[string][2]string, len(ids))
	for _, id := range ids {
		k := newKey()
		u, _ := url.Parse("spiffe://cw2.local/" + id)
		n := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: id},
			DNSNames: []string{id, "localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
			URIs: []*url.URL{u}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
		der, err := x509.CreateCertificate(rand.Reader, n, caCert, &k.PublicKey, caKey)
		if err != nil {
			t.Fatal(err)
		}
		certFile := filepath.Join(dir, id+".crt")
		keyFile := filepath.Join(dir, id+".key")
		if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}), 0o600); err != nil {
			t.Fatal(err)
		}
		out[id] = [2]string{certFile, keyFile}
	}
	return caFile, out
}

// fakePeer is a 9444-style TLS peer whose catalogue and file bytes are
// under the test's control.
type fakePeer struct {
	t        *testing.T
	caFile   string
	certFile string
	keyFile  string
	ln       net.Listener
	srv      *http.Server

	mu        sync.Mutex
	nodeID    string
	records   []syncstate.Versioned
	bytes     map[string][]byte // served per name; defaults to the record's digest-matching bytes
	claims    string            // the node_id the catalogue answer claims
	perFile   func(name string) // called before serving each file
	concur    atomic.Int32
	maxConcur atomic.Int32

	visits atomic.Int64 // catalogue requests served
	files  atomic.Int64 // file requests served

	// truncate, when set for a name, makes the file handler declare the
	// claimed Content-Length but write only half the body it holds - a
	// mid-stream truncated transfer.
	truncate map[string]int
}

func startFakePeer(t *testing.T, caFile, certFile, keyFile string) *fakePeer {
	t.Helper()
	fp := &fakePeer{t: t, caFile: caFile, certFile: certFile, keyFile: keyFile,
		bytes: make(map[string][]byte), claims: "node-p"}
	cfg, err := security.ServerTLS(certFile, keyFile, caFile, true)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	if err != nil {
		t.Fatal(err)
	}
	fp.ln = ln
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/peer/catalogue", func(w http.ResponseWriter, r *http.Request) {
		fp.visits.Add(1)
		fp.mu.Lock()
		nodeID, records, claims := fp.nodeID, append([]syncstate.Versioned(nil), fp.records...), fp.claims
		fp.mu.Unlock()
		_ = nodeID
		if claims == "" {
			claims = "node-p"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"node_id": claims, "files": records})
	})
	mux.HandleFunc("/v1/peer/files/", func(w http.ResponseWriter, r *http.Request) {
		fp.files.Add(1)
		name := r.URL.Path[len("/v1/peer/files/"):]
		c := fp.concur.Add(1)
		for {
			m := fp.maxConcur.Load()
			if c <= m || fp.maxConcur.CompareAndSwap(m, c) {
				break
			}
		}
		defer fp.concur.Add(-1)
		fp.mu.Lock()
		b, ok := fp.bytes[name]
		fp.mu.Unlock()
		if fp.perFile != nil {
			fp.perFile(name)
		}
		if !ok {
			http.Error(w, "missing", http.StatusNotFound)
			return
		}
		fp.mu.Lock()
		claim := 0
		if fp.truncate != nil {
			claim = fp.truncate[name]
		}
		fp.mu.Unlock()
		if claim > 0 {
			// Truncation mode: declare the claimed size, write only
			// half the body, then end the response — a mid-stream cut.
			// With the mode off, the full body is served and the claim
			// matches, so only this mode can make the transfer fail.
			w.Header().Set("Content-Length", strconv.Itoa(claim))
			_, _ = w.Write(b[:len(b)/2])
		} else {
			w.Header().Set("Content-Length", strconv.Itoa(len(b)))
			_, _ = w.Write(b)
		}
	})
	fp.srv = &http.Server{Handler: mux}
	go func() { _ = fp.srv.Serve(ln) }()
	t.Cleanup(func() { _ = fp.srv.Close() })
	return fp
}

func (f *fakePeer) addr() string { return f.ln.Addr().String() }

func (f *fakePeer) view() peerView {
	return peerView{ID: "node-p", Origin: "https://" + f.addr(), Host: f.addr(), Hostname: "127.0.0.1"}
}

// setCatalogue installs the records; every record's bytes default to
// size-and-digest-correct content built from its own digest (so records
// are self-consistent), unless overridden per name.
func (f *fakePeer) setCatalogue(nodeID string, records []syncstate.Versioned) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nodeID = nodeID
	f.claims = nodeID
	f.records = records
	for i, r := range records {
		// Deterministic content of the claimed size; every record's
		// digest is corrected to match its own body, so the defaults
		// are self-consistent. With several versions of one name the
		// endpoint serves the LAST body — a test that needs a specific
		// step's bytes calls setBytes before it.
		b := fakeBody(r.Name, int(r.Size))
		records[i].SHA256 = sha256Hex(string(b))
		f.bytes[r.Name] = b
	}
	f.records = records
}

func fakeBody(name string, size int) []byte {
	b := []byte{}
	for len(b) < size {
		b = append(b, name...)
		b = append(b, '-')
	}
	return b[:size]
}

// recordsFor returns the corrected records actually served.
func (f *fakePeer) recordsFor() []syncstate.Versioned {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]syncstate.Versioned(nil), f.records...)
}

func (f *fakePeer) setBytes(name string, b []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bytes[name] = b
}

// workerFor builds a real syncWorker (real memberTLSConfig factory, real
// store, real version store) pointed at the fake peer's trust root.
func workerFor(t *testing.T, selfID, caFile string, cert, key string, store *storage.Store, v *versionStore, l *nameLocks) *syncWorker {
	t.Helper()
	c := config.Config{ID: selfID, Timeout: 2 * time.Second, TLSCertFile: cert, TLSKeyFile: key, CAFile: caFile}
	return newSyncWorker(c, nil, store, v, l, nil, func(host, memberID string) (*tls.Config, error) {
		return memberTLSConfig(c, host, memberID)
	})
}

// A local write racing a remote sync of the same name: whichever wins the
// name's lock, the committed bytes and the version record must agree
// afterwards — the lock is what makes the pair consistent.
func TestSyncOwnershipRace(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a", "node-p")
	fp := startFakePeer(t, caFile, certs["node-p"][0], certs["node-p"][1])
	winner0 := syncstate.Versioned{Metadata: storage.Metadata{Name: "f.txt", Size: 8}, Version: 7, WriterID: "node-p"}
	fp.setCatalogue("node-p", []syncstate.Versioned{winner0})
	winner := fp.recordsFor()[0]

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

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if _, _, err := vs.PutReport(context.Background(), "f.txt", strReader("locallll"), 8, sha256Hex("locallll")); err != nil {
			t.Errorf("local write: %v", err)
		}
	}()
	go func() {
		defer wg.Done()
		if err := w.syncOne(context.Background(), fp.view(), winner); err != nil {
			t.Errorf("sync: %v", err)
		}
	}()
	wg.Wait()

	// Consistency: whatever won, the version record describes the bytes
	// the store actually holds.
	rc, m, err := store.Open("f.txt")
	if err != nil {
		t.Fatal(err)
	}
	rc.Close()
	rec, ok := v.get("f.txt")
	if !ok {
		t.Fatal("no version record after the race")
	}
	if rec.Size != m.Size || rec.SHA256 != m.SHA256 {
		t.Fatalf("record %+v does not describe the bytes %+v", rec, m)
	}
	// Whichever order the lock serialised them in: the local write takes
	// the next version above whatever was current (1 against an empty
	// store, 8 if the winner had already landed), or the winner's own 7.
	if rec.Version != 1 && rec.Version != 7 && rec.Version != 8 {
		t.Fatalf("unexpected version %d", rec.Version)
	}
}

// Two remote proposals completing in reverse order: whichever order the
// transfers finish in, the higher version wins and the final state is the
// same — the recheck under ownership is what discards the stale one.
func TestSyncProposalsReverseOrder(t *testing.T) {
	for _, order := range []string{"forward", "reverse"} {
		t.Run(order, func(t *testing.T) {
			dir := t.TempDir()
			caFile, certs := syncCA(t, dir, "node-a", "node-p")
			fp := startFakePeer(t, caFile, certs["node-p"][0], certs["node-p"][1])
			older0 := syncstate.Versioned{Metadata: storage.Metadata{Name: "f.txt", Size: 4}, Version: 3, WriterID: "node-p"}
			newer0 := syncstate.Versioned{Metadata: storage.Metadata{Name: "f.txt", Size: 6}, Version: 5, WriterID: "node-p"}
			fp.setCatalogue("node-p", []syncstate.Versioned{older0, newer0})
			corrected := fp.recordsFor()
			older, newer := corrected[0], corrected[1]
			store, err := storage.New(t.TempDir(), 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			v := newVersionStore(t.TempDir())
			if err := v.load(); err != nil {
				t.Fatal(err)
			}
			w := workerFor(t, "node-a", caFile, certs["node-a"][0], certs["node-a"][1], store, v, newNameLocks())

			first, second := older, newer
			if order == "reverse" {
				first, second = newer, older
			}
			// Serve the body the first proposal claims; the second step
			// either fetches its own body or is skipped by the recheck.
			fp.setBytes("f.txt", fakeBody("f.txt", int(first.Size)))
			if err := w.syncOne(context.Background(), fp.view(), first); err != nil {
				t.Fatal(err)
			}
			fp.setBytes("f.txt", fakeBody("f.txt", int(second.Size)))
			if err := w.syncOne(context.Background(), fp.view(), second); err != nil {
				t.Fatal(err)
			}
			rec, ok := v.get("f.txt")
			if !ok || rec.Version != 5 {
				t.Fatalf("%s: final record %+v", order, rec)
			}
			rc, m, err := store.Open("f.txt")
			if err != nil {
				t.Fatal(err)
			}
			rc.Close()
			if m.SHA256 != newer.SHA256 {
				t.Fatalf("%s: final bytes %+v", order, m)
			}
		})
	}
}

// A failed transfer (the peer serves the wrong bytes) leaves both the
// content and the version record untouched.
func TestSyncFetchFailureKeepsContentAndVersion(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a", "node-p")
	fp := startFakePeer(t, caFile, certs["node-p"][0], certs["node-p"][1])
	winner := syncstate.Versioned{Metadata: storage.Metadata{Name: "f.txt", Size: 4, SHA256: sha256Hex("good")}, Version: 9, WriterID: "node-p"}
	fp.setCatalogue("node-p", []syncstate.Versioned{winner})
	fp.setBytes("f.txt", []byte("evil")) // claims 4 bytes "good", serves "evil"

	store, err := storage.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.PutReport(context.Background(), "f.txt", strReader("ours"), 4, sha256Hex("ours")); err != nil {
		t.Fatal(err)
	}
	v := newVersionStore(t.TempDir())
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	if err := v.commit("f.txt", syncstate.Versioned{Metadata: storage.Metadata{Name: "f.txt", Size: 4, SHA256: sha256Hex("ours")}, Version: 4, WriterID: "node-a"}); err != nil {
		t.Fatal(err)
	}
	w := workerFor(t, "node-a", caFile, certs["node-a"][0], certs["node-a"][1], store, v, newNameLocks())
	if err := w.syncOne(context.Background(), fp.view(), winner); err == nil {
		t.Fatal("wrong-bytes fetch accepted")
	}
	rc, m, err := store.Open("f.txt")
	if err != nil {
		t.Fatal(err)
	}
	rc.Close()
	if m.SHA256 != sha256Hex("ours") {
		t.Fatalf("content changed: %+v", m)
	}
	rec, _ := v.get("f.txt")
	if rec.Version != 4 || rec.WriterID != "node-a" {
		t.Fatalf("version changed: %+v", rec)
	}
}

// memberTLSConfig accepts the right identity and refuses the wrong one —
// the real function from stage.go, not a copy.
func TestMemberTLSConfigChecksSpiffeID(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a", "node-p")
	c := config.Config{ID: "node-a", TLSCertFile: certs["node-a"][0], TLSKeyFile: certs["node-a"][1], CAFile: caFile}
	fp := startFakePeer(t, caFile, certs["node-p"][0], certs["node-p"][1])

	ok, err := memberTLSConfig(c, "127.0.0.1", "node-p")
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: ok}, Timeout: 2 * time.Second}
	if _, err := client.Get("https://" + fp.addr() + "/v1/peer/catalogue"); err != nil {
		t.Fatalf("right identity refused: %v", err)
	}
	bad, err := memberTLSConfig(c, "127.0.0.1", "node-z")
	if err != nil {
		t.Fatal(err)
	}
	client2 := &http.Client{Transport: &http.Transport{TLSClientConfig: bad}, Timeout: 2 * time.Second}
	if _, err := client2.Get("https://" + fp.addr() + "/v1/peer/catalogue"); err == nil {
		t.Fatal("wrong identity accepted")
	}
}

// peerCatalogue refuses a peer that claims another node's ID or serves an
// invalid record.
func TestPeerCatalogueChecksNodeIDAndRecords(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a", "node-p")
	fp := startFakePeer(t, caFile, certs["node-p"][0], certs["node-p"][1])
	store, err := storage.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	v := newVersionStore(t.TempDir())
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	w := workerFor(t, "node-a", caFile, certs["node-a"][0], certs["node-a"][1], store, v, newNameLocks())

	good := syncstate.Versioned{Metadata: storage.Metadata{Name: "f.txt", Size: 4, SHA256: sha256Hex("dddd")}, Version: 1, WriterID: "node-p"}
	fp.setCatalogue("node-x", []syncstate.Versioned{good}) // claims another ID
	if _, err := w.peerCatalogue(context.Background(), fp.view()); err == nil {
		t.Fatal("catalogue claiming another node ID accepted")
	}

	fp.setCatalogue("node-p", []syncstate.Versioned{good, {Metadata: storage.Metadata{Name: "bad/name", Size: 1, SHA256: sha256Hex("d")}, Version: 1, WriterID: "node-p"}})
	if _, err := w.peerCatalogue(context.Background(), fp.view()); err == nil {
		t.Fatal("invalid record accepted")
	}

	fp.setCatalogue("node-p", []syncstate.Versioned{good})
	if _, err := w.peerCatalogue(context.Background(), fp.view()); err != nil {
		t.Fatalf("good catalogue refused: %v", err)
	}
}

// The inflight bound: four winners from one peer, each file request
// sleeping, never more than syncMaxInflight concurrent.
func TestSyncInflightBound(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a", "node-p")
	fp := startFakePeer(t, caFile, certs["node-p"][0], certs["node-p"][1])
	var records []syncstate.Versioned
	for i := 0; i < 4; i++ {
		name := fmt.Sprintf("f%d.txt", i)
		records = append(records, syncstate.Versioned{Metadata: storage.Metadata{Name: name, Size: 4, SHA256: sha256Hex(name)}, Version: 1, WriterID: "node-p"})
	}
	fp.setCatalogue("node-p", records)
	fp.mu.Lock()
	fp.perFile = func(string) { time.Sleep(150 * time.Millisecond) }
	fp.mu.Unlock()

	store, err := storage.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	v := newVersionStore(t.TempDir())
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	w := workerFor(t, "node-a", caFile, certs["node-a"][0], certs["node-a"][1], store, v, newNameLocks())

	// A real gossip table holding the fake peer as a live member, so the
	// round visits it.
	stateDir := filepath.Join(t.TempDir(), ".membership")
	c := config.Config{ID: "node-a", Timeout: 5 * time.Second, PeerRoster: []string{"node-a", "node-p"},
		TLSCertFile: certs["node-a"][0], TLSKeyFile: certs["node-a"][1], CAFile: caFile,
		PeerHTTPAdvert: "https://127.0.0.1:1"}
	g, err := newGossip(c, 1, func(string) (*tls.Config, error) { return nil, nil }, stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.table.Accept(membership.Announcement{ID: "node-p", Address: fp.view().Origin, Incarnation: 1, Sequence: 1}, "node-p", time.Now()); err != nil {
		t.Fatal(err)
	}
	w.g = g

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	w.round(ctx)
	if fp.maxConcur.Load() > int32(syncMaxInflight) {
		t.Fatalf("concurrency %d exceeded the bound %d", fp.maxConcur.Load(), syncMaxInflight)
	}
	if fp.maxConcur.Load() < 2 {
		t.Fatalf("concurrency %d never reached the bound — the test proved nothing", fp.maxConcur.Load())
	}
	// all four arrived
	for _, r := range records {
		if _, ok := v.get(r.Name); !ok {
			t.Fatalf("%s never synced", r.Name)
		}
	}
}

// The quarantine is logged, never silent.
func TestQuarantineLogged(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a", "node-p")
	fp := startFakePeer(t, caFile, certs["node-p"][0], certs["node-p"][1])
	remote := syncstate.Versioned{Metadata: storage.Metadata{Name: "f.txt", Size: 4, SHA256: sha256Hex("rrrr")}, Version: 5, WriterID: "node-x"}
	fp.setCatalogue("node-p", []syncstate.Versioned{remote})
	store, err := storage.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	v := newVersionStore(t.TempDir())
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	// The local record: same writer and version, different bytes.
	if err := v.commit("f.txt", syncstate.Versioned{Metadata: storage.Metadata{Name: "f.txt", Size: 4, SHA256: sha256Hex("llll")}, Version: 5, WriterID: "node-x"}); err != nil {
		t.Fatal(err)
	}
	w := workerFor(t, "node-a", caFile, certs["node-a"][0], certs["node-a"][1], store, v, newNameLocks())

	stateDir := filepath.Join(t.TempDir(), ".membership")
	c := config.Config{ID: "node-a", Timeout: 5 * time.Second, PeerRoster: []string{"node-a", "node-p"},
		TLSCertFile: certs["node-a"][0], TLSKeyFile: certs["node-a"][1], CAFile: caFile,
		PeerHTTPAdvert: "https://127.0.0.1:1"}
	g, err := newGossip(c, 1, func(string) (*tls.Config, error) { return nil, nil }, stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.table.Accept(membership.Announcement{ID: "node-p", Address: fp.view().Origin, Incarnation: 1, Sequence: 1}, "node-p", time.Now()); err != nil {
		t.Fatal(err)
	}
	w.g = g

	var buf syncBuffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	w.round(context.Background())
	if !buf.contains("sync quarantine") {
		t.Fatalf("quarantine not logged; log was: %s", buf.String())
	}
	// and the quarantined name was not fetched
	if _, ok := v.get("f.txt"); !ok || v.get2("f.txt").SHA256 != sha256Hex("llll") {
		t.Fatal("quarantined name overwritten")
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  []byte
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.b = append(s.b, p...)
	return len(p), nil
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.b)
}

func (s *syncBuffer) contains(sub string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.b) >= len(sub) && indexOf(string(s.b), sub) >= 0
}

func indexOf(h, n string) int {
	for i := 0; i+len(n) <= len(h); i++ {
		if h[i:i+len(n)] == n {
			return i
		}
	}
	return -1
}

func (v *versionStore) get2(name string) syncstate.Versioned {
	r, _ := v.get(name)
	return r
}

// A restart reloads the version store: the next local write is version 2,
// not 1 — the counter does not restart with the process.
func TestSyncRestartNextVersion(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a", "node-b")
	caPEM, _ := os.ReadFile(caFile)
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	jwtKey := make([]byte, 32)
	for i := range jwtKey {
		jwtKey[i] = byte(i * 13)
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
	dataDir := t.TempDir()
	peerAddr := freeAddr()
	mk := func() config.Config {
		return config.Config{ID: "node-a", HTTP: freeAddr(), GRPC: freeAddr(), Timeout: 2 * time.Second,
			DataDir: dataDir, SecurityMode: "required", TLSCertFile: certs["node-a"][0], TLSKeyFile: certs["node-a"][1],
			CAFile: caFile, PeerHTTPAddr: peerAddr, PeerHTTPAdvert: "https://127.0.0.1:" + portOf(t, peerAddr),
			PeerRoster: []string{"node-a", "node-b"}, JWTKeyFile: keyFile, JWTIssuer: "cw2-lab", JWTAudience: "cw2-api"}
	}
	c1 := mk()
	base, stop := startSecureNode(t, c1, pool)

	writer := signToken(t, jwtKey, "writer")
	api := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	put := func(baseURL, body string) {
		t.Helper()
		sum := sha256Of(body)
		req, _ := http.NewRequest(http.MethodPut, baseURL+"/v1/files/f.txt", strReader(body))
		req.Header.Set("Authorization", "Bearer "+writer)
		req.Header.Set("X-File-Size", strconv.Itoa(len(body)))
		req.Header.Set("X-File-SHA256", sum)
		resp, err := api.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT: %d %s", resp.StatusCode, b)
		}
	}
	put(base, "first") // version 1, node-a
	stop()

	// Restart on the same data directory: the version store reloads, so
	// the next write takes version 2 with this node as writer.
	base2, stop2 := startSecureNode(t, mk(), pool)
	defer stop2()
	put(base2, "second")
	v := newVersionStore(dataDir)
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	r, ok := v.get("f.txt")
	if !ok || r.Version != 2 || r.WriterID != "node-a" {
		t.Fatalf("after restart: %+v %v", r, ok)
	}
}

func sha256Of(s string) string { return sha256Hex(s) }

// The 9444 sync endpoints check enrolment on the verified certificate
// identity: a CA-signed certificate that is not on the roster gets 403,
// and so does the node's own certificate — on both endpoints. An ENROLLED
// identity gets through.
func TestSyncEndpointsEnrolment(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := syncCA(t, dir, "node-a", "node-b", "node-z")
	caPEM, _ := os.ReadFile(caFile)
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	jwtKey := make([]byte, 32)
	for i := range jwtKey {
		jwtKey[i] = byte(i * 17)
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

	clientFor := func(id string) *http.Client {
		cert, err := tls.LoadX509KeyPair(certs[id][0], certs[id][1])
		if err != nil {
			t.Fatal(err)
		}
		return &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, Certificates: []tls.Certificate{cert}}}, Timeout: 2 * time.Second}
	}
	get := func(client *http.Client, path string) int {
		t.Helper()
		resp, err := client.Get(base + path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		return resp.StatusCode
	}

	for _, id := range []string{"node-z", "node-a"} {
		cl := clientFor(id)
		if code := get(cl, "/v1/peer/catalogue"); code != http.StatusForbidden {
			t.Fatalf("%s catalogue: %d, want 403", id, code)
		}
		if code := get(cl, "/v1/peer/files/f.txt"); code != http.StatusForbidden {
			t.Fatalf("%s file endpoint: %d, want 403", id, code)
		}
	}
	// An enrolled identity passes the enrolment gate on the catalogue.
	if code := get(clientFor("node-b"), "/v1/peer/catalogue"); code != http.StatusOK {
		t.Fatalf("node-b catalogue: %d, want 200", code)
	}
	// A name with an encoded slash is rejected before the store is asked.
	if code := get(clientFor("node-b"), "/v1/peer/files/a%2Fb"); code != http.StatusBadRequest {
		t.Fatalf("encoded slash: %d, want 400", code)
	}
}

func (f *fakePeer) catalogueVisits() int64 { return f.visits.Load() }

// serveTruncated makes one name's response end mid-stream: the handler
// declares the claimed size but writes only half the body it holds.
// Switching the mode off serves the full body against the same claim, so
// a test that expects failure depends on the cut, not on the bytes.
func (f *fakePeer) serveTruncated(name string, claimed int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.truncate == nil {
		f.truncate = make(map[string]int)
	}
	f.truncate[name] = claimed
}

func (f *fakePeer) fileRequests() int64 { return f.files.Load() }

// stop closes the peer's server: the listener and every accepted
// connection go away, the way a stopped container does.
func (f *fakePeer) stop() { _ = f.srv.Close() }
