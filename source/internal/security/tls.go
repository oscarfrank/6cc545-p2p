package security

import (
	"crypto/tls"
	"errors"
)

var ErrNotImplemented = errors.New("TODO W09: security control not implemented")
var ErrUnauthenticated = errors.New("unauthenticated")
var ErrForbidden = errors.New("forbidden")

func ServerTLS(certFile, keyFile, caFile string, requireClient bool) (*tls.Config, error) {
	// TODO 9.3: load node key pair, validate nonempty trust bundle, minimum TLS1.2.
	// Peer listener MUST set RequireAndVerifyClientCert and ClientCAs.
	// Client API may use TLS server auth plus JWT without a client certificate.
	// Return errors for missing/invalid files; never fall back to cleartext.
	return nil, ErrNotImplemented
}
func ClientTLS(certFile, keyFile, caFile, serverName string) (*tls.Config, error) {
	// TODO 9.3: configure explicit trusted CA, verified ServerName, node cert/key.
	// Empty serverName or a missing key pair is an error for this peer client.
	// InsecureSkipVerify must remain false; CN alone is not a SAN identity.
	return nil, ErrNotImplemented
}
