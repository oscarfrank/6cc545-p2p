package httpapi

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// A %0A in the request path must stay escaped in the request-ID log line:
// a decoded newline would let an unauthenticated client forge a line.
func TestRequestIDPathStaysEscaped(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	h := WithRequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/v1/x%0Afake", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	out := buf.String()
	if n := strings.Count(out, "\n"); n != 1 {
		t.Fatalf("want one log line, got %d:\n%s", n, out)
	}
	if !strings.Contains(out, "/v1/x%0Afake -> 200") {
		t.Fatalf("escaped path not on the line:\n%s", out)
	}
	if strings.Contains(out, "/v1/x\nfake") {
		t.Fatalf("path decoded into a newline:\n%s", out)
	}
}
