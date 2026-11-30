package app

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/security"
	"example.edu/6cc545/cw1/internal/storage"
	"example.edu/6cc545/cw1/internal/syncstate"
)

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// The durable version store: commit, restore on a new instance, and
// fail-closed on a corrupt file.
func TestVersionStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	v := newVersionStore(dir)
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	st, _ := storage.New(t.TempDir(), 1<<20)
	m, _, err := st.PutReport(context.Background(), "f.txt", strReader("hello"), 5, sha256Hex("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if err := v.commit("f.txt", syncstate.Versioned{Metadata: m, Version: 1, WriterID: "node-a"}); err != nil {
		t.Fatal(err)
	}
	if n, err := v.nextLocal("f.txt"); err != nil || n != 2 {
		t.Fatalf("nextLocal: %d %v", n, err)
	}
	if n, err := v.nextLocal("g.txt"); err != nil || n != 1 {
		t.Fatalf("nextLocal fresh: %d %v", n, err)
	}

	v2 := newVersionStore(dir)
	if err := v2.load(); err != nil {
		t.Fatal(err)
	}
	r, ok := v2.get("f.txt")
	if !ok || r.Version != 1 || r.WriterID != "node-a" || r.Size != 5 {
		t.Fatalf("restored: %+v %v", r, ok)
	}

	if err := os.WriteFile(filepath.Join(dir, ".sync", "versions.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (&versionStore{path: filepath.Join(dir, ".sync", "versions.json"), byName: map[string]syncstate.Versioned{}}).load(); err == nil {
		t.Fatal("corrupt version store accepted")
	}
}

// Two nodes in secure mode converge: a writer uploads on node-a, and
// node-b's sync worker fetches the winner over the 9444 mTLS channel —
// bytes verified, the winner's own (Version, WriterID) recorded, the
// post-commit event firing through the store hook like any local write.
func TestSyncTwoNodesConverge(t *testing.T) {
	dir := t.TempDir()
	caFile, certA, keyA, certB, keyB := mTLSMaterial(t, dir)
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i * 7)
	}
	key[31] = '\n'
	keyFile := filepath.Join(dir, "jwt.key")
	if err := os.WriteFile(keyFile, key, 0o600); err != nil {
		t.Fatal(err)
	}
	caPEM, _ := os.ReadFile(caFile)
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	freeAddr := func() string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		a := ln.Addr().String()
		ln.Close()
		return a
	}
	// node-a starts unseeded; node-b is seeded with node-a's advertised
	// address, so gossip discovers both directions through the response
	// candidates.
	peerAddrA := freeAddr()
	cfgA := config.Config{ID: "node-a", HTTP: freeAddr(), GRPC: freeAddr(), Timeout: 2 * time.Second,
		DataDir: t.TempDir(), SecurityMode: "required", TLSCertFile: certA, TLSKeyFile: keyA,
		CAFile: caFile, PeerHTTPAddr: peerAddrA, PeerHTTPAdvert: "https://127.0.0.1:" + portOf(t, peerAddrA),
		PeerRoster: []string{"node-a", "node-b", "node-c"}, JWTKeyFile: keyFile, JWTIssuer: "cw2-lab", JWTAudience: "cw2-api"}
	peerAddrB := freeAddr()
	cfgB := config.Config{ID: "node-b", HTTP: freeAddr(), GRPC: freeAddr(), Timeout: 2 * time.Second,
		DataDir: t.TempDir(), SecurityMode: "required", TLSCertFile: certB, TLSKeyFile: keyB,
		CAFile: caFile, PeerHTTPAddr: peerAddrB, PeerHTTPAdvert: "https://127.0.0.1:" + portOf(t, peerAddrB),
		PeerSeeds:  []string{"https://127.0.0.1:" + portOf(t, peerAddrA)},
		PeerRoster: []string{"node-a", "node-b", "node-c"}, JWTKeyFile: keyFile, JWTIssuer: "cw2-lab", JWTAudience: "cw2-api"}
	baseA, stopA := startSecureNode(t, cfgA, pool)
	defer stopA()
	baseB, stopB := startSecureNode(t, cfgB, pool)
	defer stopB()

	writer := signToken(t, key, "writer")
	api := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	put := func(base, name, body string) {
		t.Helper()
		sum := sha256.Sum256([]byte(body))
		req, _ := http.NewRequest(http.MethodPut, base+"/v1/files/"+name, strReader(body))
		req.Header.Set("Authorization", "Bearer "+writer)
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("X-File-Size", strconv.Itoa(len(body)))
		req.Header.Set("X-File-SHA256", hex.EncodeToString(sum[:]))
		resp, err := api.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT %s: %d %s", name, resp.StatusCode, b)
		}
	}
	get := func(base, name string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, base+"/v1/files/"+name, nil)
		req.Header.Set("Authorization", "Bearer "+signToken(t, key, "reader"))
		resp, err := api.Do(req)
		if err != nil {
			return 0, err.Error()
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return resp.StatusCode, string(b)
	}

	put(baseA, "shared.txt", "temperature=18.5")

	// node-b converges: the file arrives with identical bytes and the
	// winner's own version record. The event-triggered wake plus the
	// ticker both bound the wait. The registry is filled from membership
	// (the round that answered node-a's catalogue registers it), so
	// node-a's file.added is FORWARDED over 9444 and arrives on node-b
	// as peer.file.added — node-b's own stats must show the inbound
	// event, which is what wakes its round.
	stats := func(base string) map[string]any {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, base+"/v1/events/stats", nil)
		req.Header.Set("Authorization", "Bearer "+signToken(t, key, "reader"))
		resp, err := api.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var m map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	// The upload's own event may fire before node-a's registry has been
	// filled from membership (its round must first see node-b answer a
	// catalogue), so the forwarded-event check uses a SECOND write, after
	// the registry is provably populated.
	peers := func(base string) string {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, base+"/v1/peers", nil)
		req.Header.Set("Authorization", "Bearer "+signToken(t, key, "reader"))
		resp, err := api.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return string(b)
	}
	deadlinePeers := time.Now().Add(15 * time.Second)
	for {
		if strings.Contains(peers(baseA), "node-b") {
			break
		}
		if time.Now().After(deadlinePeers) {
			t.Fatalf("node-a's registry never held node-b: %s", peers(baseA))
		}
		time.Sleep(50 * time.Millisecond)
	}
	put(baseA, "second.txt", "humidity=41")
	deadlineStats := time.Now().Add(15 * time.Second)
	for {
		st := stats(baseB)
		if n, ok := st["inbound_accepted"].(float64); ok && n >= 1 {
			break
		}
		if time.Now().After(deadlineStats) {
			t.Fatalf("node-b never received the forwarded event: %v", st)
		}
		time.Sleep(50 * time.Millisecond)
	}
	// The completion-event WIRING: node-b's own publish count includes
	// the file.synced for the file it received — the sw.onSynced
	// publisher really rides the node's bus. (The forwarded events are
	// republished as peer.file.added, which is not counted as
	// published; what is counted here is node-b's own completions.)
	if st := stats(baseB); st["published"].(float64) < 1 {
		t.Fatalf("node-b published no completion event: %v", st)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		code, body := get(baseB, "shared.txt")
		if code == http.StatusOK {
			if body != "temperature=18.5" {
				t.Fatalf("converged bytes: %q", body)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("node-b never converged: %d %s", code, body)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// The version record: the winner's own (Version, WriterID).
	vb := newVersionStore(cfgB.DataDir)
	if err := vb.load(); err != nil {
		t.Fatal(err)
	}
	r, ok := vb.get("shared.txt")
	if !ok || r.Version != 1 || r.WriterID != "node-a" {
		t.Fatalf("node-b version record: %+v %v", r, ok)
	}

	// A local write on node-b takes the NEXT version above the synced one:
	// convergence does not fork the counter.
	put(baseB, "shared.txt", "temperature=19.5")
	deadline = time.Now().Add(15 * time.Second)
	for {
		va := newVersionStore(cfgA.DataDir)
		if err := va.load(); err != nil {
			t.Fatal(err)
		}
		if r, ok := va.get("shared.txt"); ok && r.Version == 2 && r.WriterID == "node-b" {
			break
		}
		if time.Now().After(deadline) {
			r, _ := va.get("shared.txt")
			t.Fatalf("node-a never adopted node-b's write: %+v", r)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// The 9444 file endpoints require a client certificate: a CA-only client
// (server verification, no cert) is refused by the handshake itself.
func TestPeerFileEndpointRequiresClientCert(t *testing.T) {
	dir := t.TempDir()
	caFile, certA, keyA, _, _ := mTLSMaterial(t, dir)
	caPEM, _ := os.ReadFile(caFile)
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	freeAddr := func() string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		a := ln.Addr().String()
		ln.Close()
		return a
	}
	jwtKey := make([]byte, 32)
	for i := range jwtKey {
		jwtKey[i] = byte(i * 11)
	}
	if err := os.WriteFile(filepath.Join(dir, "jwt.key"), jwtKey, 0o600); err != nil {
		t.Fatal(err)
	}
	peerAddr := freeAddr()
	c := config.Config{ID: "node-a", HTTP: freeAddr(), GRPC: freeAddr(), Timeout: 2 * time.Second,
		DataDir: t.TempDir(), SecurityMode: "required", TLSCertFile: certA, TLSKeyFile: keyA,
		CAFile: caFile, PeerHTTPAddr: peerAddr, PeerHTTPAdvert: "https://127.0.0.1:" + portOf(t, peerAddr),
		PeerRoster: []string{"node-a", "node-b", "node-c"}, JWTKeyFile: filepath.Join(dir, "jwt.key"), JWTIssuer: "cw2-lab", JWTAudience: "cw2-api"}
	_, stop := startSecureNode(t, c, pool)
	defer stop()

	// CA-only client: no client certificate, so the mTLS handshake fails
	// outright — the request never reaches a handler.
	caOnly := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}, Timeout: 2 * time.Second}
	if _, err := caOnly.Get("https://" + c.PeerHTTPAddr + "/v1/peer/catalogue"); err == nil {
		t.Fatal("peer catalogue served without a client certificate")
	}
}

// The per-member dialling rule: a client built for member node-c refuses a
// server whose certificate says node-b — the SPIFFE ID is checked in
// VerifyConnection, which Fetch itself cannot do.
func TestSyncClientChecksSpiffeID(t *testing.T) {
	dir := t.TempDir()
	caFile, _, _, certB, keyB := mTLSMaterial(t, dir)
	// The REAL per-member config from stage.go, not a copy of it.
	cfg, err := memberTLSConfig(config.Config{ID: "node-b", TLSCertFile: certB, TLSKeyFile: keyB, CAFile: caFile}, "127.0.0.1", "node-c")
	if err != nil {
		t.Fatal(err)
	}

	// A TLS server presenting node-b's certificate.
	ln, err := tls.Listen("tcp", "127.0.0.1:0", srvTLSForTest(t, dir, certB, keyB, caFile))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: cfg}, Timeout: 2 * time.Second}
	if _, err := client.Get("https://" + ln.Addr().String() + "/v1/peer/catalogue"); err == nil {
		t.Fatal("client accepted a server with the wrong SPIFFE ID")
	}
}

func srvTLSForTest(t *testing.T, dir, cert, keyPath, caFile string) *tls.Config {
	t.Helper()
	cfg, err := security.ServerTLS(cert, keyPath, caFile, true)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// The recheck under per-name ownership: a winner planned against an older
// local record is NOT fetched once a newer local version exists — the
// comparison is re-run under the name's commit lock, not trusted from the
// plan.
func TestSyncRecheckSkipsStaleWinner(t *testing.T) {
	dir := t.TempDir()
	v := newVersionStore(dir)
	if err := v.load(); err != nil {
		t.Fatal(err)
	}
	st, err := storage.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.PutReport(context.Background(), "f.txt", strReader("old"), 3, sha256Hex("old")); err != nil {
		t.Fatal(err)
	}
	localNew, _, err := st.PutReport(context.Background(), "f.txt", strReader("newer"), 5, sha256Hex("newer"))
	if err != nil {
		t.Fatal(err)
	}
	// The local record is at version 3 — newer than the planned winner.
	if err := v.commit("f.txt", syncstate.Versioned{Metadata: localNew, Version: 3, WriterID: "node-a"}); err != nil {
		t.Fatal(err)
	}
	s := &syncWorker{
		c: config.Config{ID: "node-b", Timeout: 2 * time.Second}, g: nil,
		store: st, versions: v, locks: newNameLocks(),
		tlsFactory: func(host, memberID string) (*tls.Config, error) {
			t.Fatal("recheck winner must not dial")
			return nil, nil
		},
	}
	staleWinner := syncstate.Versioned{Metadata: storage.Metadata{Name: "f.txt", Size: 3, SHA256: sha256Hex("old")}, Version: 2, WriterID: "node-c"}
	if err := s.syncOne(context.Background(), peerView{ID: "node-c", Origin: "https://127.0.0.1:1", Host: "127.0.0.1:1"}, staleWinner); err != nil {
		t.Fatalf("stale winner recheck: %v", err)
	}
	if r, _ := v.get("f.txt"); r.Version != 3 {
		t.Fatalf("stale winner overwrote: %+v", r)
	}
}

func strReader(s string) io.Reader { return strings.NewReader(s) }
