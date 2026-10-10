package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"example.edu/6cc545/cw1/internal/model"
	"example.edu/6cc545/cw1/internal/state"
)

func postPeer(t *testing.T, h http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", "/v1/peers", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../../testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestPeersHTTPContract(t *testing.T) {
	reg := state.NewRegistry()
	reg.SetSelf("node-a")
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/peers", Peers(reg))
	mux.HandleFunc("/v1/peers/{id}", PeerByID(reg))

	// Created: 201, Location, and the stored record with the server's time.
	w := postPeer(t, mux, fixture(t, "peer-b.json"))
	if w.Code != 201 || w.Header().Get("Location") != "/v1/peers/node-b" {
		t.Fatalf("create: %d Location=%q %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	var stored model.Peer
	if err := json.Unmarshal(w.Body.Bytes(), &stored); err != nil || stored.RecordedUnix == 0 {
		t.Fatalf("created body %s: %v", w.Body, err)
	}

	rejects := []struct {
		fixture, label string
		code           int
	}{
		{"peer-b.json", "duplicate_peer", 409},
		{"peer-a.json", "peer_is_self", 400},
		{"peer-invalid.json", "invalid_id", 400},
		{"peer-bad-status.json", "invalid_status", 400},
		{"peer-z-wrong-address.json", "invalid_http_address", 400},
		{"peer-recorded-unix.json", "unknown_field", 400},
	}
	for _, tc := range rejects {
		w := postPeer(t, mux, fixture(t, tc.fixture))
		var got map[string]string
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		if w.Code != tc.code || got["error"] != tc.label {
			t.Errorf("%s: %d %q, want %d %q", tc.fixture, w.Code, got["error"], tc.code, tc.label)
		}
	}
	if n := len(reg.Snapshot()); n != 1 {
		t.Fatalf("rejected posts changed the registry: %d peers", n)
	}

	// A second valid peer, then a sorted listing.
	if w := postPeer(t, mux, fixture(t, "peer-c-no-grpc.json")); w.Code != 201 {
		t.Fatalf("node-c: %d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/v1/peers", nil))
	var list []model.Peer
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 2 || list[0].ID != "node-b" || list[1].ID != "node-c" {
		t.Fatalf("list %s: %v", w.Body, err)
	}

	for path, code := range map[string]int{"/v1/peers/node-b": 200, "/v1/peers/node-z": 404} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != code {
			t.Errorf("GET %s = %d, want %d", path, w.Code, code)
		}
	}
}

func TestPeerRecordedInADoesNotReachB(t *testing.T) {
	regA, regB := state.NewRegistry(), state.NewRegistry()
	if w := postPeer(t, Peers(regA), fixture(t, "peer-b.json")); w.Code != 201 {
		t.Fatalf("record B in A: %d %s", w.Code, w.Body)
	}
	if len(regB.Snapshot()) != 0 {
		t.Fatal("recording B in A changed B's registry")
	}
}
