package security

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	jwt "github.com/golang-jwt/jwt/v5"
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

// maxBearerBytes bounds the parsed credential: a token is a header value,
// not a file upload.
const maxBearerBytes = 8 * 1024

// Validate parses and verifies a bearer credential and applies the role
// policy. Configuration is checked first: a validator with a short key or
// an empty issuer or audience grants nothing. The algorithm is pinned to
// HS256 by allow-list (no alg=none, no attacker-selected method), the key
// is the configured bytes only, and the library enforces the expected
// issuer and audience, a mandatory expiry and a mandatory not-before,
// against the injected clock so tests are deterministic. Subject and role
// are validated after the signature and registered claims: a role claim is
// only useful once the token carrying it has been verified. A reader may
// read; a writer reads and writes; an unknown role is not a recognised
// credential. Invalid credentials answer ErrUnauthenticated; a valid
// credential without the required role answers ErrForbidden.
func (v TokenValidator) Validate(raw, requiredRole string) (Claims, error) {
	if len(v.Key) < 32 {
		return Claims{}, fmt.Errorf("%w: signing key must be at least 32 key bytes", ErrUnauthenticated)
	}
	if v.Issuer == "" || v.Audience == "" {
		return Claims{}, fmt.Errorf("%w: issuer and audience are required", ErrUnauthenticated)
	}
	if len(raw) > maxBearerBytes {
		return Claims{}, fmt.Errorf("%w: bearer credential too large", ErrUnauthenticated)
	}
	now := v.Now
	if now == nil {
		now = time.Now
	}
	var c Claims
	_, err := jwt.ParseWithClaims(raw, &c,
		func(*jwt.Token) (any, error) { return v.Key, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(v.Issuer),
		jwt.WithAudience(v.Audience),
		jwt.WithExpirationRequired(),
		jwt.WithNotBeforeRequired(),
		jwt.WithTimeFunc(now),
	)
	if err != nil {
		return Claims{}, fmt.Errorf("%w: %v", ErrUnauthenticated, err)
	}
	if c.Subject == "" {
		return Claims{}, fmt.Errorf("%w: empty subject", ErrUnauthenticated)
	}
	// The required role is program configuration, not input: a typo here
	// would silently grant readers write access, so anything but the two
	// known roles is refused rather than defaulted.
	switch requiredRole {
	case "reader", "writer":
	default:
		return Claims{}, fmt.Errorf("%w: unsupported required role %q", ErrUnauthenticated, requiredRole)
	}
	switch c.Role {
	case "reader":
		if requiredRole == "writer" {
			return Claims{}, fmt.Errorf("%w: reader cannot write", ErrForbidden)
		}
	case "writer":
		// writer includes read permission
	default:
		return Claims{}, fmt.Errorf("%w: unrecognised role %q", ErrUnauthenticated, c.Role)
	}
	return c, nil
}

// Require wraps next with token authentication and the role check. The
// required role is validated at construction, while routes are wired: a
// misspelled role stops the node at startup rather than surfacing as
// unexplained 401s per request. Per request, exactly one well-formed
// Authorization: Bearer <token> header is accepted; missing, malformed or
// invalid credentials answer 401 with WWW-Authenticate and never reach the
// protected handler, and a valid credential without permission answers 403.
// Only after success are the verified claims attached to the request context
// and the handler invoked. Bearer strings are never logged.
func Require(v TokenValidator, requiredRole string, next http.Handler) http.Handler {
	if requiredRole != "reader" && requiredRole != "writer" {
		// A programming error in the route wiring, caught at startup.
		panic(fmt.Sprintf("security: unsupported required role %q", requiredRole))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Values("Authorization")
		if len(h) != 1 {
			unauthenticated(w)
			return
		}
		const prefix = "Bearer "
		if !strings.HasPrefix(h[0], prefix) || len(h[0]) == len(prefix) {
			unauthenticated(w)
			return
		}
		claims, err := v.Validate(h[0][len(prefix):], requiredRole)
		if err != nil {
			if errors.Is(err, ErrForbidden) {
				writeError(w, http.StatusForbidden, "forbidden")
				return
			}
			unauthenticated(w)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), privateContextKey{}, claims)))
	})
}

// writeError answers with the API's JSON error shape. The security package
// writes it directly so it need not import httpapi, but the body is the
// same {"error": label} every other route uses. Encoding goes through
// encoding/json so the shape holds for any label, not just fixed ASCII.
func writeError(w http.ResponseWriter, code int, label string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": label})
}

// unauthenticated answers 401. RFC 9110 puts WWW-Authenticate on 401 only:
// a 403 or a success must not carry it.
func unauthenticated(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	writeError(w, http.StatusUnauthorized, "unauthenticated")
}
