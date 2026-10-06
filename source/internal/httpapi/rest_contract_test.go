package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"example.edu/6cc545/cw1/internal/state"
)

const jsonType = "application/json"

type restCase struct {
	name      string
	method    string
	ctype     string
	body      string
	wantCode  int
	wantLabel string
	wantAfter string
}

func runRESTCase(t *testing.T, tc restCase) {
	t.Helper()
	s := state.NewStatus()
	req := httptest.NewRequest(tc.method, "/v1/status", strings.NewReader(tc.body))
	if tc.ctype != "" {
		req.Header.Set("Content-Type", tc.ctype)
	}
	rr := httptest.NewRecorder()
	StatusResource(s).ServeHTTP(rr, req)

	if rr.Code != tc.wantCode {
		t.Fatalf("code = %d, want %d (body %s)", rr.Code, tc.wantCode, rr.Body.String())
	}
	if !strings.HasPrefix(rr.Header().Get("Content-Type"), jsonType) {
		t.Errorf("response is not JSON: %q", rr.Header().Get("Content-Type"))
	}
	var got map[string]string
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("response body not JSON: %v", err)
	}
	if tc.wantLabel != "" && got["error"] != tc.wantLabel {
		t.Errorf("error = %q, want %q", got["error"], tc.wantLabel)
	}
	if tc.wantLabel == "" && got["status"] != tc.wantAfter {
		t.Errorf("response status = %q, want %q", got["status"], tc.wantAfter)
	}
	if after := s.Get(); after != tc.wantAfter {
		t.Errorf("stored status = %q after request, want %q", after, tc.wantAfter)
	}
}

func TestStatusLabelsAndStoredState(t *testing.T) {
	cases := []restCase{
		{"get current", "GET", "", "", 200, "", "healthy"},
		{"valid update", "POST", jsonType, `{"status":"degraded"}`, 200, "", "degraded"},
		{"charset parameter accepted", "POST", "application/json; charset=utf-8", `{"status":"degraded"}`, 200, "", "degraded"},
		{"malformed json", "POST", jsonType, `{"status":`, 400, "malformed_json", "healthy"},
		{"unknown field", "POST", jsonType, `{"status":"degraded","reason":"disk"}`, 400, "unknown_field", "healthy"},
		{"invalid status", "POST", jsonType, `{"status":"broken"}`, 400, "invalid_status", "healthy"},
		{"two objects", "POST", jsonType, `{"status":"degraded"}{"status":"degraded"}`, 400, "trailing_data", "healthy"},
		{"null", "POST", jsonType, `null`, 400, "expected_object", "healthy"},
		{"array", "POST", jsonType, `[{"status":"degraded"}]`, 400, "expected_object", "healthy"},
		{"missing media type", "POST", "", `{"status":"degraded"}`, 415, "unsupported_media_type", "healthy"},
		{"wrong media type", "POST", "text/plain", `{"status":"degraded"}`, 415, "unsupported_media_type", "healthy"},
		{"oversized", "POST", jsonType, `{"status":"degraded","pad":"` + strings.Repeat("x", 5000) + `"}`, 413, "body_too_large", "healthy"},
		{"unsupported method", "DELETE", "", "", 405, "method_not_allowed", "healthy"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { runRESTCase(t, tc) })
	}
}

func TestStatusMethodNotAllowedListsMethods(t *testing.T) {
	rr := httptest.NewRecorder()
	StatusResource(state.NewStatus()).ServeHTTP(rr, httptest.NewRequest("PUT", "/v1/status", nil))
	if rr.Code != 405 || rr.Header().Get("Allow") != "GET, POST" {
		t.Fatalf("code=%d Allow=%q", rr.Code, rr.Header().Get("Allow"))
	}
}
