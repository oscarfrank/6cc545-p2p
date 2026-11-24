package security

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	jwt "github.com/golang-jwt/jwt/v5"
)

// recording builds a handler that records whether it ran — an HTTP error is
// not enough if the protected action already happened before it.
func recording() (http.Handler, *bool) {
	called := false
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		if _, ok := ClaimsFromContext(r.Context()); !ok {
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return h, &called
}

func TestRequireMiddleware(t *testing.T) {
	v := unitValidator()
	reader := unitSigned(t, unitClaims("reader"), unitKey, jwt.SigningMethodHS256)
	writer := unitSigned(t, unitClaims("writer"), unitKey, jwt.SigningMethodHS256)

	t.Run("valid reader reaches handler with claims", func(t *testing.T) {
		h, called := recording()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/v1/files", nil)
		r.Header.Set("Authorization", "Bearer "+reader)
		Require(v, "reader", h).ServeHTTP(w, r)
		if !*called || w.Code != http.StatusNoContent {
			t.Fatalf("reader: code %d called %v", w.Code, *called)
		}
	})

	t.Run("valid writer reaches handler", func(t *testing.T) {
		h, called := recording()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPut, "/v1/files/x", strings.NewReader("x"))
		r.Header.Set("Authorization", "Bearer "+writer)
		Require(v, "writer", h).ServeHTTP(w, r)
		if !*called || w.Code != http.StatusNoContent {
			t.Fatalf("writer: code %d called %v", w.Code, *called)
		}
		if got := w.Header().Get("WWW-Authenticate"); got != "" {
			t.Fatalf("WWW-Authenticate on success: %q", got)
		}
	})

	t.Run("reader on a writer route is 403, handler not run", func(t *testing.T) {
		h, called := recording()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPut, "/v1/files/x", strings.NewReader("x"))
		r.Header.Set("Authorization", "Bearer "+reader)
		Require(v, "writer", h).ServeHTTP(w, r)
		if *called || w.Code != http.StatusForbidden {
			t.Fatalf("reader-for-writer: code %d called %v", w.Code, *called)
		}
		if got := w.Header().Get("WWW-Authenticate"); got != "" {
			t.Fatalf("WWW-Authenticate on 403: %q", got)
		}
		if ct := w.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
			t.Fatalf("403 content type %q", ct)
		}
		var body struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Error != "forbidden" {
			t.Fatalf("403 body %q (%v)", w.Body.String(), err)
		}
	})

	rejects := []struct {
		name   string
		header []string
	}{
		{"no header", nil},
		{"two headers", []string{"Bearer " + reader, "Bearer " + reader}},
		{"wrong scheme", []string{"Basic dXNlcjpwYXNz"}},
		{"lowercase scheme", []string{"bearer " + reader}},
		{"empty bearer", []string{"Bearer "}},
		{"prefix only", []string{"Bearer"}},
		{"garbage token", []string{"Bearer not-a-jwt"}},
	}
	for _, tc := range rejects {
		t.Run(tc.name, func(t *testing.T) {
			h, called := recording()
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/v1/files", nil)
			for _, h2 := range tc.header {
				r.Header.Add("Authorization", h2)
			}
			Require(v, "reader", h).ServeHTTP(w, r)
			if *called || w.Code != http.StatusUnauthorized {
				t.Fatalf("%s: code %d called %v", tc.name, w.Code, *called)
			}
			if w.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Fatalf("%s: missing WWW-Authenticate", tc.name)
			}
			if ct := w.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
				t.Fatalf("%s: content type %q", tc.name, ct)
			}
			var body struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Error != "unauthenticated" {
				t.Fatalf("%s: body %q (%v)", tc.name, w.Body.String(), err)
			}
		})
	}
}

// A misspelled required role is a wiring error and must stop the node at
// construction, not produce per-request surprises.
func TestRequireRejectsUnknownRoleAtConstruction(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("unknown required role did not panic at construction")
		}
	}()
	_ = Require(unitValidator(), "writter", http.NotFoundHandler())
}
