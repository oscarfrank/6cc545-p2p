package security

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// localCerts writes a throwaway CA and node certificate for unit tests.
// (Named differently from the acceptance file's fixtures so both build
// under -tags acceptance.)
func localCerts(t *testing.T) (cert, key, ca string) {
	t.Helper()
	d := t.TempDir()
	k, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	caCert := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "unit CA"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, e := x509.CreateCertificate(rand.Reader, caCert, caCert, &k.PublicKey, k)
	if e != nil {
		t.Fatal(e)
	}
	ca = filepath.Join(d, "ca.crt")
	if e = os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); e != nil {
		t.Fatal(e)
	}
	nk, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
	der, e = x509.CreateCertificate(rand.Reader, leaf, caCert, &nk.PublicKey, k)
	if e != nil {
		t.Fatal(e)
	}
	cert = filepath.Join(d, "node.crt")
	key = filepath.Join(d, "node.key")
	_ = os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	b, e := x509.MarshalECPrivateKey(nk)
	if e != nil {
		t.Fatal(e)
	}
	_ = os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: b}), 0o600)
	return cert, key, ca
}

func TestServerTLSClientAPIMode(t *testing.T) {
	cert, key, ca := localCerts(t)
	cfg, err := ServerTLS(cert, key, ca, false)
	if err != nil {
		t.Fatal(err)
	}
	// The client API runs TLS server auth plus JWT: no client certificate
	// is required, but the version floor and the loaded pair still apply.
	if cfg.ClientAuth != tls.NoClientCert {
		t.Fatalf("client API mode requires a client certificate: %v", cfg.ClientAuth)
	}
	if cfg.MinVersion != tls.VersionTLS12 {
		t.Fatalf("minimum version: %x", cfg.MinVersion)
	}
	if len(cfg.Certificates) != 1 {
		t.Fatal("server certificate not loaded")
	}
}

func TestTLSRejectsMalformedAndMissingFiles(t *testing.T) {
	cert, key, ca := localCerts(t)
	garbage := filepath.Join(t.TempDir(), "garbage.crt")
	if err := os.WriteFile(garbage, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ServerTLS(cert, key, garbage, true); err == nil {
		t.Error("unparseable trust bundle accepted")
	}
	if _, err := ServerTLS("missing.crt", key, ca, true); err == nil {
		t.Error("missing certificate accepted")
	}
	if _, err := ServerTLS(cert, "missing.key", ca, true); err == nil {
		t.Error("missing key accepted")
	}
	if _, err := ClientTLS(cert, key, garbage, "localhost"); err == nil {
		t.Error("unparseable client trust bundle accepted")
	}
	if _, err := ClientTLS(cert, key, ca, ""); err == nil {
		t.Error("empty server name accepted")
	}
	if _, err := ClientTLS("missing.crt", key, ca, "localhost"); err == nil {
		t.Error("missing client certificate accepted")
	}
	if _, err := ClientTLS(cert, "missing.key", ca, "localhost"); err == nil {
		t.Error("missing client key accepted")
	}
	// A certificate paired with a different node's key must be refused:
	// the pair is loaded together, and half a pair is not an identity.
	_, otherKey, _ := localCerts(t)
	if _, err := ServerTLS(cert, otherKey, ca, true); err == nil {
		t.Error("mismatched key pair accepted")
	}
	if _, err := ClientTLS(cert, otherKey, ca, "localhost"); err == nil {
		t.Error("mismatched client key pair accepted")
	}
}

func TestClientTLSVerificationPolicy(t *testing.T) {
	cert, key, ca := localCerts(t)
	cfg, err := ClientTLS(cert, key, ca, "localhost")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.InsecureSkipVerify {
		t.Fatal("InsecureSkipVerify set")
	}
	if cfg.ServerName != "localhost" {
		t.Fatalf("server name not pinned: %q", cfg.ServerName)
	}
	if cfg.MinVersion != tls.VersionTLS12 {
		t.Fatalf("minimum version: %x", cfg.MinVersion)
	}
}

// Server verification first, then the mTLS server refusing a client with
// no certificate: a plain client (CA and right name, no certificate of
// its own) must succeed against the client-API server and fail against the
// peer server.
func TestClientAPIServesTLSWithoutClientCert(t *testing.T) {
	cert, key, ca := localCerts(t)
	sc, err := ServerTLS(cert, key, ca, false)
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") }))
	s.TLS = sc
	s.StartTLS()
	defer s.Close()

	// A client with only the CA and the right name, no certificate of its
	// own: the client API must accept it (JWT carries authorisation).
	pool := x509.NewCertPool()
	pb, _ := os.ReadFile(ca)
	pool.AppendCertsFromPEM(pb)
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "localhost", MinVersion: tls.VersionTLS12}}
	defer tr.CloseIdleConnections()
	cl := &http.Client{Transport: tr, Timeout: 2 * time.Second}
	resp, err := cl.Get(s.URL)
	if err != nil {
		t.Fatalf("client API rejected a plain TLS client: %v", err)
	}
	resp.Body.Close()

	// The same plain client against the mTLS peer listener must fail.
	pc, err := ServerTLS(cert, key, ca, true)
	if err != nil {
		t.Fatal(err)
	}
	p := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") }))
	p.TLS = pc
	p.StartTLS()
	defer p.Close()
	if _, err := cl.Get(p.URL); err == nil {
		t.Fatal("mTLS server accepted a client without a certificate")
	}
}

// An untrusted client certificate on the peer endpoint: a client whose
// certificate chains to a second, unrelated CA, while it trusts the real
// CA for the server. The mTLS server must reject it — this is the case
// that proves ClientCAs is actually checked, not just that some
// certificate was presented.
func TestMTLSRejectsUntrustedClientCert(t *testing.T) {
	cert, key, ca := localCerts(t)
	otherCert, otherKey, _ := localCerts(t) // a second, unrelated CA

	pc, err := ServerTLS(cert, key, ca, true)
	if err != nil {
		t.Fatal(err)
	}
	p := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") }))
	p.TLS = pc
	p.StartTLS()
	defer p.Close()

	pool := x509.NewCertPool()
	pb, _ := os.ReadFile(ca)
	pool.AppendCertsFromPEM(pb)
	untrusted, err := tls.LoadX509KeyPair(otherCert, otherKey)
	if err != nil {
		t.Fatal(err)
	}
	tr := &http.Transport{TLSClientConfig: &tls.Config{
		RootCAs:      pool,
		ServerName:   "localhost",
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{untrusted},
	}}
	defer tr.CloseIdleConnections()
	cl := &http.Client{Transport: tr, Timeout: 2 * time.Second}
	if _, err := cl.Get(p.URL); err == nil {
		t.Fatal("mTLS server accepted a client certificate from an unrelated CA")
	}
	// The same setup with a certificate the CA signed must succeed, so the
	// rejection above is about the client certificate and not some other
	// client fault (a wrong server name would also fail the request).
	trusted, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	ok := tr.Clone()
	ok.TLSClientConfig.Certificates = []tls.Certificate{trusted}
	defer ok.CloseIdleConnections()
	clOK := &http.Client{Transport: ok, Timeout: 2 * time.Second}
	if _, err := clOK.Get(p.URL); err != nil {
		t.Fatalf("mTLS server rejected a CA-signed client certificate: %v", err)
	}
}
