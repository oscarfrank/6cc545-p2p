package security

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"strings"
)

var ErrNotImplemented = errors.New("TODO W09: security control not implemented")
var ErrUnauthenticated = errors.New("unauthenticated")
var ErrForbidden = errors.New("forbidden")

// loadTrustBundle parses a PEM certificate file into a pool. An unreadable,
// empty or unparseable bundle is a setup error — the caller must fail rather
// than start an unprotected or trust-everything listener.
func loadTrustBundle(caFile string) (*x509.CertPool, error) {
	pem, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("trust bundle: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("trust bundle: no certificates parsed")
	}
	return pool, nil
}

// ServerTLS builds the server-side TLS configuration. The node key pair is
// required and loaded with crypto/tls's own parsing; the trust bundle must be
// nonempty and parseable. TLS 1.2 is the minimum version. With
// requireClient (the peer listener) clients must present a certificate
// chained to the CA and verified; the client API may run TLS server auth
// with JWT instead. Errors are returned, never a cleartext fallback.
func ServerTLS(certFile, keyFile, caFile string, requireClient bool) (*tls.Config, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("server certificate: %w", err)
	}
	pool, err := loadTrustBundle(caFile)
	if err != nil {
		return nil, err
	}
	cfg := &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	}
	if requireClient {
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
		cfg.ClientCAs = pool
	}
	return cfg, nil
}

// ClientTLS builds the peer client's TLS configuration: an explicit trusted
// CA, the expected server name with normal hostname/SAN verification
// (InsecureSkipVerify stays false — the CN alone is not an identity), and
// the node's own certificate for mTLS. An empty server name or a missing
// key pair is an error: this client dials peers by name, so it must know
// which name to verify. A secure client never retries relaxed after a
// certificate failure, so no relaxed variant exists here.
func ClientTLS(certFile, keyFile, caFile, serverName string) (*tls.Config, error) {
	if serverName == "" {
		return nil, errors.New("peer client: server name is required")
	}
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("peer client certificate: %w", err)
	}
	pool, err := loadTrustBundle(caFile)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		RootCAs:      pool,
		ServerName:   serverName,
		MinVersion:   tls.VersionTLS12,
	}, nil
}

// PeerIDFromCert reads the teaching SPIFFE identity from a verified
// certificate: spiffe://cw2.local/<node-id>. Callers bind a claimed peer
// identity to the certificate the TLS handshake actually verified — a body
// string alone is never trusted.
func PeerIDFromCert(c *x509.Certificate) (string, bool) {
	if c == nil {
		return "", false
	}
	for _, u := range c.URIs {
		if u.Scheme == "spiffe" && u.Host == "cw2.local" && strings.HasPrefix(u.Path, "/") {
			id := strings.TrimPrefix(u.Path, "/")
			if id != "" {
				return id, true
			}
		}
	}
	return "", false
}
