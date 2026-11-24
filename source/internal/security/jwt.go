package security

import (
	jwt "github.com/golang-jwt/jwt/v5"
	"net/http"
	"time"
)

type Claims struct {
	Role string `json:"role"`
	jwt.RegisteredClaims
}
type TokenValidator struct {
	Key              []byte
	Issuer, Audience string
	Now              func() time.Time
}

func (v TokenValidator) Validate(raw, requiredRole string) (Claims, error) {
	// TODO 9.4: use jwt.ParseWithClaims and WithValidMethods(["HS256"]),
	// WithIssuer, WithAudience, WithExpirationRequired, WithNotBeforeRequired, WithTimeFunc.
	// Validate signature and exp/nbf; require nonempty sub and supported role.
	// At least 32 RANDOM bytes of key, nonempty issuer/audience; no alg=none.
	// Role policy: reader may read, writer may read/write; unknown roles denied.
	// Bound bearer input to 8 KiB before parsing; require nbf as well as exp.
	// Invalid credential -> ErrUnauthenticated; valid wrong role -> ErrForbidden.
	return Claims{}, ErrNotImplemented
}
func Require(v TokenValidator, requiredRole string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// TODO 9.5: accept exactly one well-formed Authorization: Bearer token;
		// apply Validate; attach verified identity to context; call next only
		// after success. Missing/invalid credentials=401 with WWW-Authenticate;
		// insufficient role=403. Never log bearer strings.
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "security TODO: access denied", http.StatusUnauthorized)
	})
}
