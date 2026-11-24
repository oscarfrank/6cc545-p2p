package rpcfiles

import (
	"context"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/security"

	jwt "github.com/golang-jwt/jwt/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// A validator is set but the call arrived over plaintext gRPC with no
// client certificate: the claim in the body is never enough, so even a
// valid reader token is refused. Secure deployments cannot reach this
// state — mTLS guarantees a certificate — but the service must hold when
// JWT_KEY_FILE is set without SECURITY_MODE: there is no skip path.
func TestValidatorRefusesCallWithoutCertificate(t *testing.T) {
	key := []byte("01234567890123456789012345678901") // exactly 32
	v := security.TokenValidator{Key: key, Issuer: "cw2-lab", Audience: "cw2-api"}
	now := time.Now()
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": "student", "role": "reader", "iss": "cw2-lab", "aud": "cw2-api",
		"iat": now.Unix(), "nbf": now.Add(-time.Second).Unix(), "exp": now.Add(5 * time.Minute).Unix(),
	}).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	addr := serviceAt(t, &Service{NodeID: "node-b", Catalog: fixedCatalog{}, Validator: &v})
	if _, err := Fetch(context.Background(), addr, "node-b", time.Second, nil, tok); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("plaintext call with a validator set: %v", err)
	}
}
