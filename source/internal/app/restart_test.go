package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/httpapi"
)

// A restart is a second Wire over the same DATA_DIR: the catalogue and the
// store both start empty, and Week 8's Recover must bring the committed
// files back before anything is served.
func TestRestartServesCommittedFilesAgain(t *testing.T) {
	dir := t.TempDir()
	c := config.Config{ID: "node-a", Timeout: 2 * time.Second, DataDir: dir}

	mux := http.NewServeMux()
	stop, err := Wire(context.Background(), c, mux)
	if err != nil {
		t.Fatal(err)
	}
	if rec := putFile(t, mux, "keep.txt", "persist", ""); rec.Code != http.StatusCreated {
		t.Fatalf("first upload: %d %s", rec.Code, rec.Body)
	}
	stop()

	mux2 := http.NewServeMux()
	stop2, err := Wire(context.Background(), c, mux2)
	if err != nil {
		t.Fatal(err)
	}
	defer stop2()

	// The catalogue lists the recovered file again.
	rec := httptest.NewRecorder()
	mux2.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/files", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list after restart: %d %s", rec.Code, rec.Body)
	}
	var listed []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0]["name"] != "keep.txt" {
		t.Fatalf("recovered file not listed: %s", rec.Body)
	}

	// The store serves the same bytes with the same metadata.
	rec = httptest.NewRecorder()
	mux2.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/files/keep.txt", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "persist" {
		t.Fatalf("read after restart: %d %q", rec.Code, rec.Body)
	}
	if rec.Header().Get("X-File-Size") != "7" {
		t.Fatalf("size header after restart: %q", rec.Header().Get("X-File-Size"))
	}

	// A re-upload is a replacement, exactly as before the restart: the
	// recovered index knows the name existed.
	if rec := putFile(t, mux2, "keep.txt", "persist2", ""); rec.Code != http.StatusOK {
		t.Fatalf("re-upload after restart: %d %s (want 200 replaced)", rec.Code, rec.Body)
	}
}

// Readiness and liveness are different questions (Task 8.5): liveness is
// answered by httpapi.Health at the process level, readiness only once
// wiring — including Recover — has finished. Run's lifecycle sets the flag
// after Wire returns; until then /readyz answers 503.
func TestReadyHandlerGate(t *testing.T) {
	var ready atomic.Bool
	h := httpapi.Ready("node-a", &ready)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("before wiring: %d %s (want 503)", rec.Code, rec.Body)
	}
	ready.Store(true)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "\"ready\"") {
		t.Fatalf("after wiring: %d %s (want 200 ready)", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/readyz", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /readyz: %d (want 405)", rec.Code)
	}
}
