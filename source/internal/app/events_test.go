package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/config"
)

func wireTestNode(t *testing.T) (*http.ServeMux, func()) {
	t.Helper()
	mux := http.NewServeMux()
	c := config.Config{ID: "node-a", Timeout: 2 * time.Second}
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

func postFileJSON(t *testing.T, mux *http.ServeMux, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/files", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func fileJSON(name, sha string) string {
	return `{"name":"` + name + `","size":1,"sha256":"` + sha + `","modified_unix":1700000000}`
}

func TestFileAddedReachesBothConsumers(t *testing.T) {
	mux, stop := wireTestNode(t)
	defer stop()
	rec := postFileJSON(t, mux, fileJSON("report.txt", strings.Repeat("ab", 32)))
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
	if stats.Published != 1 || stats.Delivered != 2 || stats.Dropped != 0 || stats.PublishErrors != 0 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestFailedFilePostPublishesNothing(t *testing.T) {
	mux, stop := wireTestNode(t)
	defer stop()
	bad := postFileJSON(t, mux, fileJSON("bad.txt", "not-a-hash"))
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("bad hash: %d %s", bad.Code, bad.Body.String())
	}
	body := fileJSON("ok.txt", strings.Repeat("ab", 32))
	created := postFileJSON(t, mux, body)
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	dup := postFileJSON(t, mux, body)
	if dup.Code != http.StatusConflict {
		t.Fatalf("duplicate: %d %s", dup.Code, dup.Body.String())
	}
	if stats := readStats(t, mux); stats.Published != 1 {
		t.Fatalf("published = %d, want 1 (%+v)", stats.Published, stats)
	}
}

func TestEventConsumersStopOnShutdown(t *testing.T) {
	mux, stop := wireTestNode(t)
	rec := postFileJSON(t, mux, fileJSON("stop.txt", strings.Repeat("ab", 32)))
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
