package app

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/config"
)

// Task 8.5: a peer that starts later produces a clear, bounded transient
// failure — never a hang and never a wrong answer — and the same request
// succeeds once the peer is up. Equal peers tolerate another node starting
// late; nothing retries forever.
func TestRemoteFilesRecoversWhenPeerStartsLater(t *testing.T) {
	// Node A, running.
	aMux := http.NewServeMux()
	cA := config.Config{ID: "node-a", Timeout: 2 * time.Second, DataDir: t.TempDir()}
	stopA, err := Wire(context.Background(), cA, aMux)
	if err != nil {
		t.Fatal(err)
	}
	defer stopA()

	// Node B's future gRPC address: reserved now, listening later.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	bGrpc := ln.Addr().String()
	ln.Close()

	// Register B on A the way POST /v1/peers does, with that address.
	reg := httptest.NewRequest(http.MethodPost, "/v1/peers", strings.NewReader(
		`{"id":"node-b","http_address":"127.0.0.1:8082","grpc_address":"`+bGrpc+`","status":"unknown"}`))
	reg.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	aMux.ServeHTTP(rec, reg)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register peer: %d %s", rec.Code, rec.Body)
	}

	// While B is down: a clear transient failure, bounded by the call
	// timeout. The failure is visible quickly, labelled, and final —
	// the caller decides whether to try again.
	start := time.Now()
	rec = httptest.NewRecorder()
	aMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/remote-files?peer_id=node-b", nil))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "peer_unavailable") {
		t.Fatalf("peer down: %d %s (want 503 peer_unavailable)", rec.Code, rec.Body)
	}
	if d := time.Since(start); d > 2500*time.Millisecond {
		t.Fatalf("failure was not bounded: %s", d)
	}

	// The other realistic failure: the port accepts TCP but the process
	// behind it never answers — a container that is up but whose
	// application is not serving yet. Here the call deadline is the outer
	// bound: the request must fail at the deadline, not before it and not
	// after it.
	silent, err := net.Listen("tcp", bGrpc)
	if err != nil {
		t.Fatal(err)
	}
	start = time.Now()
	rec = httptest.NewRecorder()
	aMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/remote-files?peer_id=node-b", nil))
	if rec.Code != http.StatusGatewayTimeout || !strings.Contains(rec.Body.String(), "peer_timeout") {
		silent.Close()
		t.Fatalf("peer silent: %d %s (want 504 peer_timeout)", rec.Code, rec.Body)
	}
	if d := time.Since(start); d < 1500*time.Millisecond || d > 2500*time.Millisecond {
		silent.Close()
		t.Fatalf("timeout not bounded by the call deadline: %s", d)
	}
	silent.Close()

	// B starts later, with a file to list.
	bMux := http.NewServeMux()
	cB := config.Config{ID: "node-b", Timeout: 2 * time.Second, DataDir: t.TempDir(), GRPC: bGrpc}
	stopB, err := Wire(context.Background(), cB, bMux)
	if err != nil {
		t.Fatal(err)
	}
	defer stopB()
	if rec := putFile(t, bMux, "later.txt", "peer starts later", ""); rec.Code != http.StatusCreated {
		t.Fatalf("upload on B: %d %s", rec.Code, rec.Body)
	}

	// The same request now succeeds: the failure was transient.
	rec = httptest.NewRecorder()
	aMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/remote-files?peer_id=node-b", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "later.txt") {
		t.Fatalf("peer up: %d %s (want 200 with later.txt)", rec.Code, rec.Body)
	}
}
