package app

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/rpcfiles"
	"example.edu/6cc545/cw1/internal/security"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// mTLSMaterial writes a teaching CA and two node certificates, mirroring
// devcert: SANs carry the node id and localhost/127.0.0.1, and the URI
// spiffe://cw2.local/<id> is the identity the handshake verifies.
func mTLSMaterial(t *testing.T, dir string) (caFile, certA, keyA, certB, keyB string) {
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
	node := func(id string) (string, string) {
		k := newKey()
		uri := "spiffe://cw2.local/" + id
		uriParsed := mustURI(t, uri)
		n := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: id},
			DNSNames: []string{id, "localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
			URIs:      []*url.URL{uriParsed},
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
		return certPath, keyPath
	}
	caPath := filepath.Join(dir, "ca.crt")
	writePEM(t, caPath, "CERTIFICATE", caDER)
	certA, keyA = node("node-a")
	certB, keyB = node("node-b")
	return caPath, certA, keyA, certB, keyB
}

func mustURI(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func writePEM(t *testing.T, path, block string, der []byte) {
	t.Helper()
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: block, Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The secure deployment in one process: HTTPS client API with tokens, mTLS
// gRPC with the caller's certificate bound to its claimed identity, and the
// 9444 peer listener refusing anything less than a verified client
// certificate. The node never serves a plaintext route.
func TestSecureModeEndToEnd(t *testing.T) {
	dir := t.TempDir()
	caFile, certA, keyA, certB, keyB := mTLSMaterial(t, dir)

	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i * 5)
	}
	// Whitespace-valued last byte: the key is used exactly as read.
	key[31] = ' '
	keyFile := filepath.Join(dir, "jwt.key")
	if err := os.WriteFile(keyFile, key, 0o600); err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	freeAddr := func() string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		a := ln.Addr().String()
		ln.Close()
		return a
	}
	httpAddr, grpcAddr, peerAddr := freeAddr(), freeAddr(), freeAddr()

	c := config.Config{ID: "node-a", HTTP: httpAddr, GRPC: grpcAddr, Timeout: 2 * time.Second, DataDir: dataDir,
		SecurityMode: "required", TLSCertFile: certA, TLSKeyFile: keyA, CAFile: caFile, PeerHTTPAddr: peerAddr,
		PeerHTTPAdvert: "https://127.0.0.1:" + portOf(t, peerAddr), PeerRoster: []string{"node-a", "node-b", "node-c"},
		JWTKeyFile: keyFile, JWTIssuer: "cw2-lab", JWTAudience: "cw2-api"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, c) }()

	// The CA-only client: server verification, no client certificate —
	// exactly what an API user holds.
	caPEM, _ := os.ReadFile(caFile)
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	api := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	base := "https://" + httpAddr

	deadline := time.Now().Add(15 * time.Second)
	for {
		select {
		case err := <-done:
			t.Fatalf("node stopped during startup: %v", err)
		default:
		}
		resp, err := api.Get(base + "/readyz")
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("node never became ready")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Plain HTTP no longer exists. Go's TLS server answers a plaintext
	// request with its dedicated 400 "Client sent an HTTP request to an
	// HTTPS server", or hangs up — either way, healthz is unreachable
	// without TLS.
	plain := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}, Timeout: 2 * time.Second}
	presp, perr := plain.Get("http://" + httpAddr + "/healthz")
	if perr == nil {
		b, _ := io.ReadAll(io.LimitReader(presp.Body, 256))
		presp.Body.Close()
		if presp.StatusCode != http.StatusBadRequest || !strings.Contains(string(b), "HTTPS server") {
			t.Fatalf("client API answered plaintext HTTP: %d %q", presp.StatusCode, b)
		}
	}

	reader := signToken(t, key, "reader")
	writer := signToken(t, key, "writer")

	get := func(path, token string) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, base+path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := api.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := get("/healthz", ""); code != http.StatusOK {
		t.Fatalf("healthz: %d", code)
	}
	if code := get("/v1/files", ""); code != http.StatusUnauthorized {
		t.Fatalf("files without token: %d", code)
	}
	if code := get("/v1/files", reader); code != http.StatusOK {
		t.Fatalf("files with reader token: %d", code)
	}

	// Register node-b as a peer, over the token-protected client API.
	registerSecurePeer(t, api, base, writer, "node-b", "node-b:9444", grpcAddr)

	// gRPC: node-b's certificate plus a reader token, requester matching
	// the certificate's identity — the trusted path.
	peerTLS, err := security.ClientTLS(certB, keyB, caFile, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	gctx, gcancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer gcancel()
	if _, err := rpcfiles.Fetch(gctx, grpcAddr, "node-b", 2*time.Second, peerTLS, reader); err != nil {
		t.Fatalf("trusted gRPC call: %v", err)
	}
	// No token: refused before the handler.
	if _, err := rpcfiles.Fetch(gctx, grpcAddr, "node-b", 2*time.Second, peerTLS, ""); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("gRPC without token: %v", err)
	}
	// The claim must match the certificate: requester node-c behind
	// node-b's certificate is refused.
	if _, err := rpcfiles.Fetch(gctx, grpcAddr, "node-c", 2*time.Second, peerTLS, reader); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("gRPC identity mismatch: %v", err)
	}

	// The 9444 peer listener: node-b's certificate, event origin node-b.
	peerTLSConfig, err := security.ClientTLS(certB, keyB, caFile, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	mtlsClient := &http.Client{Transport: &http.Transport{TLSClientConfig: peerTLSConfig}, Timeout: 3 * time.Second}
	post := func(body string, client *http.Client) (int, string) {
		t.Helper()
		r, _ := http.NewRequest(http.MethodPost, "https://"+peerAddr+"/v1/peer/events", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		rs, err := client.Do(r)
		if err != nil {
			// A handshake failure is a refused request, not a code.
			t.Logf("post error: %v", err)
			return -1, ""
		}
		b, _ := io.ReadAll(io.LimitReader(rs.Body, 1<<20))
		rs.Body.Close()
		return rs.StatusCode, string(b)
	}
	if code, _ := post(`{"id":"e1","kind":"file.added","origin":"node-b","name":"f.txt"}`, mtlsClient); code != http.StatusAccepted {
		t.Fatalf("peer event with matching identity: %d", code)
	}
	// node-c is a registered peer too, so a claimed origin of node-c
	// passes unknown_origin — only the certificate can expose the lie.
	registerSecurePeer(t, api, base, writer, "node-c", "node-c:9444", grpcAddr)
	if code, body := post(`{"id":"e2","kind":"file.added","origin":"node-c","name":"f.txt"}`, mtlsClient); code != http.StatusForbidden || !strings.Contains(body, "origin_mismatch") {
		t.Fatalf("peer event identity mismatch: %d %s", code, body)
	}
	// No client certificate: the handshake itself fails.
	caOnly := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}, Timeout: 3 * time.Second}
	if code, _ := post(`{"id":"e3","kind":"file.added","origin":"node-b","name":"f.txt"}`, caOnly); code != -1 {
		t.Fatalf("peer event without client certificate: %d", code)
	}
	// Peer events are gone from the client API: even a valid writer
	// token gets 404 there, so no token-only peer route remains.
	mr, _ := http.NewRequest(http.MethodPost, base+"/v1/peer/events", strings.NewReader(`{"id":"e4","kind":"file.added","origin":"node-b","name":"f.txt"}`))
	mr.Header.Set("Authorization", "Bearer "+writer)
	mr.Header.Set("Content-Type", "application/json")
	mresp, merr := api.Do(mr)
	if merr != nil {
		t.Fatal(merr)
	}
	mb, _ := io.ReadAll(io.LimitReader(mresp.Body, 1<<20))
	mresp.Body.Close()
	if mresp.StatusCode != http.StatusNotFound || !strings.Contains(string(mb), "not_found") {
		t.Fatalf("peer events still on the client API: %d %s", mresp.StatusCode, mb)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop")
	}
}

// registerPeer records a peer through the token-protected client API.
func registerSecurePeer(t *testing.T, client *http.Client, base, token, id, httpAddr, grpcAddr string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, base+"/v1/peers", strings.NewReader(
		`{"id":"`+id+`","http_address":"`+httpAddr+`","grpc_address":"`+grpcAddr+`","status":"online"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("peer registration %s: %d %s", id, resp.StatusCode, b)
	}
}

// startSecureNode runs one node in secure mode and waits for readiness.
func startSecureNode(t *testing.T, c config.Config, pool *x509.CertPool) (string, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, c) }()
	api := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	base := "https://" + c.HTTP
	deadline := time.Now().Add(15 * time.Second)
	for {
		select {
		case err := <-done:
			t.Fatalf("node %s stopped during startup: %v", c.ID, err)
		default:
		}
		resp, err := api.Get(base + "/readyz")
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var once sync.Once
				return base, func() {
					once.Do(func() {
						cancel()
						select {
						case err := <-done:
							if err != nil {
								t.Errorf("node %s Run returned %v", c.ID, err)
							}
						case <-time.After(10 * time.Second):
							t.Errorf("node %s did not stop", c.ID)
						}
					})
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("node %s never became ready", c.ID)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Two nodes in secure mode: a reader asks node-b for node-a's files through
// /v1/remote-files. The handler forwards the caller's token to node-a's
// mTLS gRPC service — certificate identity bound to the requester, token
// checked at the peer — and the answer comes back through the verified path.
func TestSecureTwoNodesRemoteFiles(t *testing.T) {
	dir := t.TempDir()
	caFile, certA, keyA, certB, keyB := mTLSMaterial(t, dir)
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i * 3)
	}
	key[31] = '\t'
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
	node := func(id, cert, keyPath string) config.Config {
		peerAddr := freeAddr()
		return config.Config{ID: id, HTTP: freeAddr(), GRPC: freeAddr(), Timeout: 2 * time.Second,
			DataDir: t.TempDir(), SecurityMode: "required", TLSCertFile: cert, TLSKeyFile: keyPath,
			CAFile: caFile, PeerHTTPAddr: peerAddr, PeerHTTPAdvert: "https://127.0.0.1:" + portOf(t, peerAddr), PeerRoster: []string{"node-a", "node-b", "node-c"},
			JWTKeyFile: keyFile, JWTIssuer: "cw2-lab", JWTAudience: "cw2-api"}
	}
	cfgA, cfgB := node("node-a", certA, keyA), node("node-b", certB, keyB)
	baseA, stopA := startSecureNode(t, cfgA, pool)
	defer stopA()
	baseB, stopB := startSecureNode(t, cfgB, pool)
	defer stopB()

	writer := signToken(t, key, "writer")
	reader := signToken(t, key, "reader")
	api := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}

	// A writer uploads one file to node-a.
	content := "two-node probe\n"
	sum := sha256.Sum256([]byte(content))
	req, _ := http.NewRequest(http.MethodPut, baseA+"/v1/files/probe.txt", strings.NewReader(content))
	req.Header.Set("Authorization", "Bearer "+writer)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-File-Size", strconv.Itoa(len(content)))
	req.Header.Set("X-File-SHA256", hex.EncodeToString(sum[:]))
	resp, err := api.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload to node-a: %d", resp.StatusCode)
	}

	// node-a is registered on node-b, then a reader asks B for A's files.
	registerSecurePeer(t, api, baseB, writer, "node-a", "node-a:9444", cfgA.GRPC)
	req2, _ := http.NewRequest(http.MethodGet, baseB+"/v1/remote-files?peer_id=node-a", nil)
	req2.Header.Set("Authorization", "Bearer "+reader)
	resp2, err := api.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	b2, _ := io.ReadAll(io.LimitReader(resp2.Body, 1<<20))
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("remote-files through node-b: %d %s", resp2.StatusCode, b2)
	}
	if !strings.Contains(string(b2), "probe.txt") || !strings.Contains(string(b2), hex.EncodeToString(sum[:])) {
		t.Fatalf("remote-files answer missing node-a's file: %s", b2)
	}

	// Outbound forwarding rides the 9444 mTLS listener: node-b is
	// registered on node-a with node-b's real peer address, a writer
	// uploads to node-a, and node-b must accept the event inbound.
	registerSecurePeer(t, api, baseA, writer, "node-b", cfgB.PeerHTTPAddr, cfgB.GRPC)
	content2 := "forwarded probe\n"
	sum2 := sha256.Sum256([]byte(content2))
	req3, _ := http.NewRequest(http.MethodPut, baseA+"/v1/files/forwarded.txt", strings.NewReader(content2))
	req3.Header.Set("Authorization", "Bearer "+writer)
	req3.Header.Set("Content-Type", "application/octet-stream")
	req3.Header.Set("X-File-Size", strconv.Itoa(len(content2)))
	req3.Header.Set("X-File-SHA256", hex.EncodeToString(sum2[:]))
	resp3, err := api.Do(req3)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp3.Body, 1<<20))
	resp3.Body.Close()
	if resp3.StatusCode != http.StatusCreated {
		t.Fatalf("upload to node-a for forwarding: %d", resp3.StatusCode)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		sr, _ := http.NewRequest(http.MethodGet, baseB+"/v1/events/stats", nil)
		sr.Header.Set("Authorization", "Bearer "+reader)
		sresp, serr := api.Do(sr)
		if serr == nil {
			sb, _ := io.ReadAll(io.LimitReader(sresp.Body, 1<<20))
			sresp.Body.Close()
			if strings.Contains(string(sb), `"inbound_accepted":1`) {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("node-b never accepted the forwarded event over 9444")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// portOf extracts the port of a host:port address.
func portOf(t *testing.T, addr string) string {
	t.Helper()
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	return port
}
