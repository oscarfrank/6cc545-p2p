package app

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"example.edu/6cc545/cw1/internal/security"
)

// A rejected request logs node, operation and a reason category — and never
// the bearer token. The categories follow the workbook: missing, malformed,
// invalid, forbidden.
func TestAuthRejectLogLines(t *testing.T) {
	key := []byte("01234567890123456789012345678901") // exactly 32
	v := security.TokenValidator{Key: key, Issuer: "cw2-lab", Audience: "cw2-api"}
	reader := signToken(t, key, "reader")
	writer := signToken(t, key, "writer")

	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	h := tokenGate("node-a", v, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	do := func(method, path string, headers ...string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		for _, hv := range headers {
			req.Header.Add("Authorization", hv)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	// missing: no Authorization header at all
	if w := do(http.MethodGet, "/v1/files"); w.Code != http.StatusUnauthorized {
		t.Fatalf("missing: %d", w.Code)
	}
	// malformed: two Authorization headers - never the same as none.
	// Its own path, so the line itself can be asserted, not just any
	// malformed line.
	if w := do(http.MethodGet, "/v1/two", "Bearer "+reader, "Bearer "+reader); w.Code != http.StatusUnauthorized {
		t.Fatalf("two headers: %d", w.Code)
	}
	// malformed: wrong scheme
	if w := do(http.MethodGet, "/v1/files", "Basic dXNlcg=="); w.Code != http.StatusUnauthorized {
		t.Fatalf("malformed: %d", w.Code)
	}
	// invalid: well-formed bearer, garbage token
	if w := do(http.MethodGet, "/v1/files", "Bearer not-a-jwt"); w.Code != http.StatusUnauthorized {
		t.Fatalf("invalid: %d", w.Code)
	}
	// forbidden: a valid reader on a writer route
	if w := do(http.MethodPut, "/v1/files/x.txt", "Bearer "+reader); w.Code != http.StatusForbidden {
		t.Fatalf("forbidden: %d", w.Code)
	}
	// success logs nothing here
	if w := do(http.MethodPut, "/v1/files/x.txt", "Bearer "+writer); w.Code != http.StatusNoContent {
		t.Fatalf("success: %d", w.Code)
	}
	// log forging: a %0A in the request path must not become a real
	// newline, or an unauthenticated client could write a fake line
	if w := do(http.MethodGet, "/v1/x%0Anode=node-a%20auth%20reject%20op=PUT%20/v1/files/fake%20reason=forbidden"); w.Code != http.StatusUnauthorized {
		t.Fatalf("forged path: %d", w.Code)
	}

	out := buf.String()
	for _, want := range []struct{ reason, header string }{
		{"missing", ""},
		{"malformed", "Basic dXNlcg=="},
		{"invalid", "not-a-jwt"},
		{"forbidden", reader},
	} {
		line := "reason=" + want.reason
		if !strings.Contains(out, line) {
			t.Fatalf("no %s line in log:\n%s", line, out)
		}
		if want.header != "" && strings.Contains(out, want.header) {
			t.Fatalf("%s line leaks its credential:\n%s", want.reason, out)
		}
	}
	if !strings.Contains(out, "node=node-a auth reject op=GET /v1/files reason=missing") {
		t.Fatalf("missing line not in workbook shape:\n%s", out)
	}
	if !strings.Contains(out, "node=node-a auth reject op=PUT /v1/files/x.txt reason=forbidden") {
		t.Fatalf("forbidden line not in workbook shape:\n%s", out)
	}
	if !strings.Contains(out, "node=node-a auth reject op=GET /v1/two reason=malformed") {
		t.Fatalf("two-header line not logged as malformed:\n%s", out)
	}
	if n := strings.Count(out, "auth reject"); n != 6 {
		t.Fatalf("want exactly 6 reject lines, got %d:\n%s", n, out)
	}
	// the forged path stays escaped: one line, no newline inside it
	if strings.Count(out, "/v1/x%0Anode=node-a") != 1 {
		t.Fatalf("forged path not logged escaped:\n%s", out)
	}
	if strings.Contains(out, "/v1/x\nnode=node-a") {
		t.Fatalf("forged path injected a newline:\n%s", out)
	}
	if strings.Contains(out, "op=PUT /v1/files/fake") {
		t.Fatalf("forged line present in log:\n%s", out)
	}
}
