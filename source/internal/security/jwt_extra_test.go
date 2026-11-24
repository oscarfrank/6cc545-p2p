package security

import (
	"errors"
	"strings"
	"testing"
	"time"

	jwt "github.com/golang-jwt/jwt/v5"
)

// Named differently from the acceptance file's helpers so both build under
// -tags acceptance.
var unitNow = time.Unix(1800000000, 0)
var unitKey = []byte("01234567890123456789012345678901") // exactly 32 bytes

func unitValidator() TokenValidator {
	return TokenValidator{Key: unitKey, Issuer: "cw2-lab", Audience: "cw2-api", Now: func() time.Time { return unitNow }}
}

func unitClaims(role string) Claims {
	return Claims{Role: role, RegisteredClaims: jwt.RegisteredClaims{
		Subject:   "student",
		Issuer:    "cw2-lab",
		Audience:  jwt.ClaimStrings{"cw2-api"},
		ExpiresAt: jwt.NewNumericDate(unitNow.Add(time.Minute)),
		NotBefore: jwt.NewNumericDate(unitNow.Add(-time.Minute)),
	}}
}

func unitSigned(t *testing.T, c Claims, key []byte, method jwt.SigningMethod) string {
	t.Helper()
	s, err := jwt.NewWithClaims(method, c).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestValidateAcceptsValidTokens(t *testing.T) {
	v := unitValidator()
	for _, role := range []string{"reader", "writer"} {
		c, err := v.Validate(unitSigned(t, unitClaims(role), unitKey, jwt.SigningMethodHS256), "reader")
		if err != nil || c.Subject != "student" || c.Role != role {
			t.Fatalf("role %s: %v %+v", role, err, c)
		}
	}
	// A writer token also satisfies a reader requirement (writer includes
	// read), and a reader token satisfies a reader requirement.
	if _, err := v.Validate(unitSigned(t, unitClaims("writer"), unitKey, jwt.SigningMethodHS256), "writer"); err != nil {
		t.Fatalf("writer for writer: %v", err)
	}
}

func TestValidateRejectsBadCredentials(t *testing.T) {
	v := unitValidator()
	expired := unitClaims("reader")
	expired.ExpiresAt = jwt.NewNumericDate(unitNow.Add(-time.Second))
	future := unitClaims("reader")
	future.NotBefore = jwt.NewNumericDate(unitNow.Add(time.Minute))
	wrongAud := unitClaims("reader")
	wrongAud.Audience = jwt.ClaimStrings{"other"}
	wrongIss := unitClaims("reader")
	wrongIss.Issuer = "other"
	noSub := unitClaims("reader")
	noSub.Subject = ""
	noExp := unitClaims("reader")
	noExp.ExpiresAt = nil
	// A token signed with alg=none: the algorithm allow-list must refuse it.
	noneTok, err := jwt.NewWithClaims(jwt.SigningMethodNone, unitClaims("reader")).SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"empty":           "",
		"garbage":         "not-a-jwt",
		"expired":         unitSigned(t, expired, unitKey, jwt.SigningMethodHS256),
		"no expiry":       unitSigned(t, noExp, unitKey, jwt.SigningMethodHS256),
		"future nbf":      unitSigned(t, future, unitKey, jwt.SigningMethodHS256),
		"wrong audience":  unitSigned(t, wrongAud, unitKey, jwt.SigningMethodHS256),
		"wrong issuer":    unitSigned(t, wrongIss, unitKey, jwt.SigningMethodHS256),
		"empty subject":   unitSigned(t, noSub, unitKey, jwt.SigningMethodHS256),
		"wrong signature": unitSigned(t, unitClaims("reader"), []byte("12345678901234567890123456789012"), jwt.SigningMethodHS256),
		"wrong algorithm": unitSigned(t, unitClaims("reader"), unitKey, jwt.SigningMethodHS384),
		"alg=none":        noneTok,
	}
	for name, raw := range cases {
		if _, err := v.Validate(raw, "reader"); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestValidateRolePolicy(t *testing.T) {
	v := unitValidator()
	reader := unitSigned(t, unitClaims("reader"), unitKey, jwt.SigningMethodHS256)
	// A valid reader against a writer requirement: 403, not 401.
	if _, err := v.Validate(reader, "writer"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("reader-for-writer: %v", err)
	}
	// An unrecognised role is not a recognised credential.
	admin := unitClaims("administrator")
	if _, err := v.Validate(unitSigned(t, admin, unitKey, jwt.SigningMethodHS256), "reader"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("unknown role: %v", err)
	}
	// The required role is configuration: a typo or an empty value must not
	// silently widen access.
	for _, bad := range []string{"", "Writer", "writter", "admin"} {
		if _, err := v.Validate(reader, bad); err == nil {
			t.Errorf("required role %q accepted", bad)
		}
	}
}

func TestValidateConfigurationAndBounds(t *testing.T) {
	v := unitValidator()
	good := unitSigned(t, unitClaims("reader"), unitKey, jwt.SigningMethodHS256)
	// A short key or missing issuer/audience grants nothing, even for a
	// correctly signed token.
	short := v
	short.Key = []byte("0123456789012345678901234567890") // 31 bytes: the boundary
	if _, err := short.Validate(good, "reader"); err == nil {
		t.Error("31-byte key accepted")
	}
	noIss := v
	noIss.Issuer = ""
	if _, err := noIss.Validate(good, "reader"); err == nil {
		t.Error("missing issuer accepted")
	}
	noAud := v
	noAud.Audience = ""
	if _, err := noAud.Validate(good, "reader"); err == nil {
		t.Error("missing audience accepted")
	}
	// Bearer input is bounded before parsing: 8 KiB + 1 is over.
	if _, err := v.Validate(strings.Repeat("a", 8*1024+1), "reader"); err == nil {
		t.Error("8 KiB + 1 bearer accepted")
	}
	if _, err := v.Validate(strings.Repeat("a", 9*1024), "reader"); err == nil {
		t.Error("oversized bearer accepted")
	}
	// Missing nbf is a rejection, not a default.
	noNBF := unitClaims("reader")
	noNBF.NotBefore = nil
	if _, err := v.Validate(unitSigned(t, noNBF, unitKey, jwt.SigningMethodHS256), "reader"); err == nil {
		t.Error("missing nbf accepted")
	}
}
