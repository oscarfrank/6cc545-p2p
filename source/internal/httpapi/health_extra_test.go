package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestHealthRejectsAllNonGetMethods(t *testing.T) {
	methods := []string{"POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS"}
	for _, method := range methods {
		rr := httptest.NewRecorder()
		Health("node-test").ServeHTTP(rr, httptest.NewRequest(method, "/healthz", nil))
		if rr.Code != 405 {
			t.Errorf("%s: want 405, got %d", method, rr.Code)
		}
		if rr.Header().Get("Allow") != "GET" {
			t.Errorf("%s: missing Allow header", method)
		}
		var body struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil || body.Error == "" {
			t.Errorf("%s: bad error body", method)
		}
	}
}

func TestHealthWithDifferentID(t *testing.T) {
	rr := httptest.NewRecorder()
	Health("node-custom").ServeHTTP(rr, httptest.NewRequest("GET", "/healthz", nil))
	var got struct {
		NodeID string `json:"node_id"`
		Status string `json:"status"`
	}
	json.Unmarshal(rr.Body.Bytes(), &got)
	if got.NodeID != "node-custom" || got.Status != "ok" {
		t.Fatalf("got node_id=%q status=%q", got.NodeID, got.Status)
	}
}
