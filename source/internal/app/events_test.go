package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/config"
)

func wireTestNode(t *testing.T) (*http.ServeMux, func()) {
	t.Helper()
	mux := http.NewServeMux()
	c := config.Config{ID: "node-a", Timeout: 2 * time.Second, DataDir: t.TempDir()}
	stop, err := Wire(context.Background(), c, mux)
	if err != nil {
		t.Fatal(err)
	}
	return mux, stop
}

func readStats(t *testing.T, mux *http.ServeMux) eventStats {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/events/stats", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("stats: %d %s", rec.Code, rec.Body.String())
	}
	var stats eventStats
	if err := json.Unmarshal(rec.Body.Bytes(), &stats); err != nil {
		t.Fatalf("stats body: %v (%s)", err, rec.Body.String())
	}
	return stats
}

func shaHexOf(s string) string {
	x := sha256.Sum256([]byte(s))
	return hex.EncodeToString(x[:])
}

// putFile uploads real content through the application route, the way the
// Week 7 workbook asks the event wiring to be checked: not by calling Put
// directly.
func putFile(t *testing.T, mux *http.ServeMux, name, content, sha string) *httptest.ResponseRecorder {
	t.Helper()
	if sha == "" {
		sha = shaHexOf(content)
	}
	req := httptest.NewRequest(http.MethodPut, "/v1/files/"+name, strings.NewReader(content))
	req.Header.Set("X-File-Size", strconv.Itoa(len(content)))
	req.Header.Set("X-File-SHA256", sha)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestFileAddedReachesBothConsumers(t *testing.T) {
	mux, stop := wireTestNode(t)
	defer stop()
	rec := putFile(t, mux, "report.txt", "temperature=18.5", "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("post: %d %s", rec.Code, rec.Body.String())
	}
	deadline := time.Now().Add(time.Second)
	var stats eventStats
	for {
		stats = readStats(t, mux)
		if stats.CounterReceived == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("counter_received = %d after 1s (%+v)", stats.CounterReceived, stats)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if stats.Published != 1 || stats.Delivered != 3 || stats.Dropped != 0 || stats.PublishErrors != 0 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestFailedFilePostPublishesNothing(t *testing.T) {
	mux, stop := wireTestNode(t)
	defer stop()
	// A failed verification must publish nothing; a replacement is a new
	// version, not a duplicate.
	bad := putFile(t, mux, "bad.txt", "abc", shaHexOf("xyz"))
	if bad.Code != http.StatusConflict {
		t.Fatalf("bad digest: %d %s", bad.Code, bad.Body.String())
	}
	created := putFile(t, mux, "ok.txt", "first", "")
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	replaced := putFile(t, mux, "ok.txt", "second", "")
	if replaced.Code != http.StatusOK {
		t.Fatalf("replace: %d %s", replaced.Code, replaced.Body.String())
	}
	if stats := readStats(t, mux); stats.Published != 2 {
		t.Fatalf("published = %d, want 2 (%+v)", stats.Published, stats)
	}
}

func TestEventConsumersStopOnShutdown(t *testing.T) {
	mux, stop := wireTestNode(t)
	rec := putFile(t, mux, "stop.txt", "last words", "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("post: %d %s", rec.Code, rec.Body.String())
	}
	done := make(chan struct{})
	go func() {
		stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("stop did not return")
	}
	if stats := readStats(t, mux); stats.CounterReceived != 1 {
		t.Fatalf("counter_received = %d after stop, want 1", stats.CounterReceived)
	}
}

func TestEventStatsMethodNotAllowed(t *testing.T) {
	mux, stop := wireTestNode(t)
	defer stop()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/events/stats", nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET" {
		t.Fatalf("POST stats: %d Allow=%q %s", rec.Code, rec.Header().Get("Allow"), rec.Body.String())
	}
}
