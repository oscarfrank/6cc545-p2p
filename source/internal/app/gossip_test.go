package app

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/security"
)

// gossipMaterial writes a teaching CA and one certificate per requested ID,
// the same shape devcert produces. Reuses mustURI and writePEM from the
// secure tests.
func gossipMaterial(t *testing.T, dir string, ids ...string) (string, map[string][2]string) {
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
	caT := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "cw2-test-ca"},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	caDER, err := x509.CreateCertificate(rand.Reader, caT, caT, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	caPath := filepath.Join(dir, "ca.crt")
	writePEM(t, caPath, "CERTIFICATE", caDER)
	certs := make(map[string][2]string, len(ids))
	for _, id := range ids {
		k := newKey()
		n := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: id},
			DNSNames: []string{id, "localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
			URIs:      []*url.URL{mustURI(t, "spiffe://cw2.local/"+id)},
			NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
		der, err := x509.CreateCertificate(rand.Reader, n, caCert, &k.PublicKey, caKey)
		if err != nil {
			t.Fatal(err)
		}
		certPath := filepath.Join(dir, id+".crt")
		keyPath := filepath.Join(dir, id+".key")
		writePEM(t, certPath, "CERTIFICATE", der)
		writePEM(t, keyPath, "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(k))
		certs[id] = [2]string{certPath, keyPath}
	}
	return caPath, certs
}

// The durable incarnation counter: first run, restart advance, and the
// fail-closed cases.
func TestIncarnationStore(t *testing.T) {
	dir := t.TempDir()
	s := newIncarnationStore(dir)
	if v, err := s.next(); err != nil || v != 1 {
		t.Fatalf("first run: %d %v", v, err)
	}
	if v, err := s.next(); err != nil || v != 2 {
		t.Fatalf("restart: %d %v", v, err)
	}
	if v, err := s.next(); err != nil || v != 3 {
		t.Fatalf("second restart: %d %v", v, err)
	}
	// corrupt store: fail closed, never a guessed incarnation
	if err := os.WriteFile(s.path, []byte("not a number\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.next(); err == nil {
		t.Fatal("corrupt store accepted")
	}
	if err := os.WriteFile(s.path, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.next(); err == nil {
		t.Fatal("empty store accepted")
	}
	// overflow: MaxUint64 cannot advance
	if err := os.WriteFile(s.path, []byte(strconv.FormatUint(math.MaxUint64, 10)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.next(); err == nil {
		t.Fatal("overflow accepted")
	}
}

// gossipNode builds one secure node config with its own signing key
// (tokens are unused in these tests, but Validate requires the file)
// and free ports for every listener.
func gossipNode(t *testing.T, id, caFile string, certKey [2]string, seeds []string, roster []string) config.Config {
	t.Helper()
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "jwt.key")
	if err := os.WriteFile(keyFile, []byte("01234567890123456789012345678901"), 0o600); err != nil {
		t.Fatal(err)
	}
	peerAddr := freeLocalAddr(t)
	return config.Config{ID: id, HTTP: freeLocalAddr(t), GRPC: freeLocalAddr(t), Timeout: 2 * time.Second,
		DataDir: dir, SecurityMode: "required", TLSCertFile: certKey[0], TLSKeyFile: certKey[1],
		CAFile: caFile, PeerHTTPAddr: peerAddr, PeerHTTPAdvert: "https://127.0.0.1:" + portOf(t, peerAddr),
		PeerRoster: roster, PeerSeeds: seeds,
		JWTKeyFile: keyFile, JWTIssuer: "cw2-lab", JWTAudience: "cw2-api"}
}

func freeLocalAddr(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a := ln.Addr().String()
	ln.Close()
	return a
}

// A node with a JWT key plus gossip: the announce endpoint enrolls,
// binds identity, and answers accepted or stale.
func TestAnnounceEndpoint(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := gossipMaterial(t, dir, "node-a", "node-b", "node-c")
	pool := x509.NewCertPool()
	caPEM, _ := os.ReadFile(caFile)
	pool.AppendCertsFromPEM(caPEM)

	c := gossipNode(t, "node-a", caFile, certs["node-a"], nil, []string{"node-a", "node-b", "node-c"})
	_, stop := startSecureNode(t, c, pool)
	defer stop()

	// node-b's mTLS client against the 9444 announce endpoint
	peerAddr := c.PeerHTTPAddr
	bTLS, err := security.ClientTLS(certs["node-b"][0], certs["node-b"][1], caFile, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: bTLS}, Timeout: 3 * time.Second}
	post := func(body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, "https://"+peerAddr+announcePath, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return -1, ""
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		resp.Body.Close()
		return resp.StatusCode, string(b)
	}

	// enrolled and well-formed: accepted
	code, body := post(`{"id":"node-b","address":"https://node-b:9444","incarnation":1,"sequence":1}`)
	if code != http.StatusOK || !strings.Contains(body, `"status":"accepted"`) {
		t.Fatalf("first announce: %d %s", code, body)
	}
	// identical replay: stale, and the response says so
	code, body = post(`{"id":"node-b","address":"https://node-b:9444","incarnation":1,"sequence":1}`)
	if code != http.StatusOK || !strings.Contains(body, `"status":"stale"`) {
		t.Fatalf("replay: %d %s", code, body)
	}
	// the certificate says node-b but the body claims node-c
	code, body = post(`{"id":"node-c","address":"https://node-c:9444","incarnation":1,"sequence":1}`)
	if code != http.StatusForbidden || !strings.Contains(body, "identity_mismatch") {
		t.Fatalf("identity mismatch: %d %s", code, body)
	}
	// malformed: plain http address
	code, body = post(`{"id":"node-b","address":"http://node-b:9444","incarnation":1,"sequence":1}`)
	if code != http.StatusBadRequest || !strings.Contains(body, "invalid_announcement") {
		t.Fatalf("malformed: %d %s", code, body)
	}
	// wrong content type
	req, _ := http.NewRequest(http.MethodPost, "https://"+peerAddr+announcePath, strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "text/plain")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("wrong content type: %d", resp.StatusCode)
	}
}

// An enrolled-but-not-rostered identity: refused before the table.
func TestAnnounceNotEnrolled(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := gossipMaterial(t, dir, "node-a", "node-b")
	pool := x509.NewCertPool()
	caPEM, _ := os.ReadFile(caFile)
	pool.AppendCertsFromPEM(caPEM)

	// roster admits only node-a; node-b's certificate is valid but its
	// identity is not enrolled on this node.
	c := gossipNode(t, "node-a", caFile, certs["node-a"], nil, []string{"node-a"})
	_, stop := startSecureNode(t, c, pool)
	defer stop()

	bTLS, err := security.ClientTLS(certs["node-b"][0], certs["node-b"][1], caFile, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: bTLS}, Timeout: 3 * time.Second}
	req, _ := http.NewRequest(http.MethodPost, "https://"+c.PeerHTTPAddr+announcePath,
		strings.NewReader(`{"id":"node-b","address":"https://node-b:9444","incarnation":1,"sequence":1}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(b), "not_enrolled") {
		t.Fatalf("not enrolled: %d %s", resp.StatusCode, b)
	}
}

// Two nodes: node-b seeds to node-a's peer endpoint and both views
// converge, each through its own authenticated observation.
func TestGossipSeedDiscovery(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := gossipMaterial(t, dir, "node-a", "node-b")
	pool := x509.NewCertPool()
	caPEM, _ := os.ReadFile(caFile)
	pool.AppendCertsFromPEM(caPEM)
	roster := []string{"node-a", "node-b"}

	cA := gossipNode(t, "node-a", caFile, certs["node-a"], nil, roster)
	baseA, stopA := startSecureNode(t, cA, pool)
	defer stopA()
	cB := gossipNode(t, "node-b", caFile, certs["node-b"], []string{cA.PeerHTTPAdvert}, roster)
	baseB, stopB := startSecureNode(t, cB, pool)
	defer stopB()

	// both views converge on the other node being live
	reader := signToken(t, []byte("01234567890123456789012345678901"), "reader")
	waitFor := func(base, wantID string) {
		t.Helper()
		api := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}, Timeout: 3 * time.Second}
		deadline := time.Now().Add(15 * time.Second)
		for {
			req, _ := http.NewRequest(http.MethodGet, base+"/v1/membership", nil)
			req.Header.Set("Authorization", "Bearer "+reader)
			resp, err := api.Do(req)
			if err == nil {
				b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
				resp.Body.Close()
				var view gossipView
				if json.Unmarshal(b, &view) == nil {
					found := false
					for _, p := range view.Live {
						if p.ID == wantID {
							found = true
						}
					}
					if found {
						return
					}
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("node view never showed %s live (base %s)", wantID, base)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	waitFor(baseA, "node-b")
	waitFor(baseB, "node-a")

	// node-b keeps an a-cert client for direct announcements below
	aTLS, err := security.ClientTLS(certs["node-a"][0], certs["node-a"][1], caFile, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	aClient := &http.Client{Transport: &http.Transport{TLSClientConfig: aTLS}, Timeout: 3 * time.Second}
	directPost := func(body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, "https://"+cB.PeerHTTPAddr+announcePath, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := aClient.Do(req)
		if err != nil {
			return -1, ""
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		resp.Body.Close()
		return resp.StatusCode, string(b)
	}

	// the watermark survives a restart of node-a: after it comes back
	// with the same data dir, node-b must accept it again — under a
	// LARGER incarnation, visible in node-b's own view — while a
	// pre-restart announcement stays stale
	stopA()
	cA2 := gossipNode(t, "node-a", caFile, certs["node-a"], nil, roster)
	cA2.DataDir = cA.DataDir // same durable state
	cA2.HTTP = cA.HTTP
	// node-b still dials the old peer endpoint, so the restarted node
	// must rebind the same 9444 address (same as compose start would)
	cA2.PeerHTTPAddr = cA.PeerHTTPAddr
	cA2.PeerHTTPAdvert = cA.PeerHTTPAdvert
	baseA2, stopA2 := startSecureNode(t, cA2, pool)
	defer stopA2()
	waitFor(baseA2, "node-b")
	waitForIncarnation := func(base, wantID string, incarnation uint64) {
		t.Helper()
		reader := signToken(t, []byte("01234567890123456789012345678901"), "reader")
		api := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}, Timeout: 3 * time.Second}
		deadline := time.Now().Add(15 * time.Second)
		for {
			req, _ := http.NewRequest(http.MethodGet, base+"/v1/membership", nil)
			req.Header.Set("Authorization", "Bearer "+reader)
			resp, err := api.Do(req)
			if err == nil {
				b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
				resp.Body.Close()
				var view gossipView
				if json.Unmarshal(b, &view) == nil {
					for _, p := range view.Live {
						if p.ID == wantID && p.Incarnation == incarnation {
							return
						}
					}
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("node view never showed %s at incarnation %d", wantID, incarnation)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	waitForIncarnation(baseB, "node-a", 2)

	// the pre-restart announcement is stale on node-b: the restart
	// counter and the persisted watermark did their jobs
	code, body := directPost(`{"id":"node-a","address":"` + cA.PeerHTTPAdvert + `","incarnation":1,"sequence":1}`)
	if code != http.StatusOK || !strings.Contains(body, `"status":"stale"`) {
		t.Fatalf("pre-restart announcement: %d %s", code, body)
	}
	// and the mirror image: node-b's own pre-restart announcement is
	// stale on the RESTARTED node-a, which proves node-a restored its
	// watermark for node-b rather than starting from nothing
	bTLS2, err := security.ClientTLS(certs["node-b"][0], certs["node-b"][1], caFile, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	bClient := &http.Client{Transport: &http.Transport{TLSClientConfig: bTLS2}, Timeout: 3 * time.Second}
	req, _ := http.NewRequest(http.MethodPost, "https://"+cA2.PeerHTTPAddr+announcePath,
		strings.NewReader(`{"id":"node-b","address":"`+cB.PeerHTTPAdvert+`","incarnation":1,"sequence":1}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := bClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b2, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b2), `"status":"stale"`) {
		t.Fatalf("mirror pre-restart announcement: %d %s", resp.StatusCode, b2)
	}
	// the running node's own view must show a sequence above zero once
	// two heartbeat rounds have finished — run() calls roundDone, and a
	// deleted call would leave Self at sequence 0 forever
	seqAPI := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}, Timeout: 3 * time.Second}
	seqDeadline := time.Now().Add(10 * time.Second)
	for {
		req3, _ := http.NewRequest(http.MethodGet, baseA2+"/v1/membership", nil)
		req3.Header.Set("Authorization", "Bearer "+reader)
		resp3, err := seqAPI.Do(req3)
		if err == nil {
			b3, _ := io.ReadAll(io.LimitReader(resp3.Body, 1<<20))
			resp3.Body.Close()
			var view gossipView
			if json.Unmarshal(b3, &view) == nil && view.Self.Sequence >= 2 {
				break
			}
		}
		if time.Now().After(seqDeadline) {
			t.Fatal("running node never advertised a completed heartbeat sequence")
		}
		time.Sleep(300 * time.Millisecond)
	}

	// and the durable state lives in the dot directory, not the store
	if _, err := os.Stat(filepath.Join(cA.DataDir, ".membership", "incarnation")); err != nil {
		t.Fatalf("incarnation state not in .membership: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cA.DataDir, ".membership", "watermarks.json")); err != nil {
		t.Fatalf("watermarks not in .membership: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cA.DataDir, "membership-incarnation")); err == nil {
		t.Fatal("membership state leaked into the storage root")
	}
}

// Three nodes: node-c seeds to node-b only, and learns about node-a from
// node-b's announce response (a candidate), confirming it over a direct
// authenticated connection. Nobody replays node-a's announcement to c.
func TestGossipThirdPeerViaCandidates(t *testing.T) {
	dir := t.TempDir()
	caFile, certs := gossipMaterial(t, dir, "node-a", "node-b", "node-c")
	pool := x509.NewCertPool()
	caPEM, _ := os.ReadFile(caFile)
	pool.AppendCertsFromPEM(caPEM)
	roster := []string{"node-a", "node-b", "node-c"}

	cA := gossipNode(t, "node-a", caFile, certs["node-a"], nil, roster)
	baseA, stopA := startSecureNode(t, cA, pool)
	defer stopA()
	cB := gossipNode(t, "node-b", caFile, certs["node-b"], []string{cA.PeerHTTPAdvert}, roster)
	baseB, stopB := startSecureNode(t, cB, pool)
	defer stopB()
	// node-c knows only node-b
	cC := gossipNode(t, "node-c", caFile, certs["node-c"], []string{cB.PeerHTTPAdvert}, roster)
	baseC, stopC := startSecureNode(t, cC, pool)
	defer stopC()

	reader := signToken(t, []byte("01234567890123456789012345678901"), "reader")
	memberLive := func(base, wantID string) bool {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, base+"/v1/membership", nil)
		req.Header.Set("Authorization", "Bearer "+reader)
		resp, err := (&http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}, Timeout: 3 * time.Second}).Do(req)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		var view gossipView
		if json.Unmarshal(b, &view) != nil {
			return false
		}
		for _, p := range view.Live {
			if p.ID == wantID {
				return true
			}
		}
		return false
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if memberLive(baseB, "node-a") && memberLive(baseC, "node-a") && memberLive(baseA, "node-c") {
			return // full convergence
		}
		time.Sleep(300 * time.Millisecond)
	}
	t.Fatalf("no convergence: b sees a=%v, c sees a=%v, a sees c=%v",
		memberLive(baseB, "node-a"), memberLive(baseC, "node-a"), memberLive(baseA, "node-c"))
}
