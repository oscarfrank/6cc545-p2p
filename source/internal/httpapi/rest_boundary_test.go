package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"example.edu/6cc545/cw1/internal/state"
)

func TestDecodeBoundaries(t *testing.T) {
	tests := []struct {
		name      string
		ctype     string
		body      string
		wantCode  int
		wantLabel string
	}{
		{"one byte over limit", jsonType, `{"status":"d` + strings.Repeat("x", 4096) + `"}`, 413, "body_too_large"},
		{"empty body", jsonType, "", 400, "empty_body"},
		{"wrong charset", "application/json; charset=iso-8859-1", `{"status":"degraded"}`, 415, "unsupported_charset"},
		{"number instead of string", jsonType, `{"status":5}`, 400, "invalid_field_type"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := state.NewStatus()
			req := httptest.NewRequest("POST", "/v1/status", strings.NewReader(tc.body))
			if tc.ctype != "" {
				req.Header.Set("Content-Type", tc.ctype)
			}
			rr := httptest.NewRecorder()
			StatusResource(s).ServeHTTP(rr, req)
			if rr.Code != tc.wantCode {
				t.Errorf("code = %d, want %d", rr.Code, tc.wantCode)
			}
			if tc.wantLabel != "" {
				var got map[string]string
				json.Unmarshal(rr.Body.Bytes(), &got)
				if got["error"] != tc.wantLabel {
					t.Errorf("error = %q, want %q", got["error"], tc.wantLabel)
				}
			}
			// After any rejection, state must be unchanged.
			if tc.wantCode >= 400 && s.Get() != "healthy" {
				t.Errorf("rejected request changed stored status to %q", s.Get())
			}
		})
	}
}

func TestDuplicateKeysRejected(t *testing.T) {
	cases := []string{
		`{"status":"degraded","status":"healthy"}`, // exact duplicate
		`{"status":"broken","status":"degraded"}`,  // first invalid, second valid
		`{"STATUS":"degraded","status":"healthy"}`, // case-insensitive match
	}
	for i, body := range cases {
		s := state.NewStatus()
		req := httptest.NewRequest("POST", "/v1/status", strings.NewReader(body))
		req.Header.Set("Content-Type", jsonType)
		rr := httptest.NewRecorder()
		StatusResource(s).ServeHTTP(rr, req)
		if rr.Code != 400 {
			t.Errorf("case %d: code %d, want 400 (body: %s)", i, rr.Code, body)
		}
		if s.Get() != "healthy" {
			t.Errorf("case %d: stored status changed to %q", i, s.Get())
		}
	}
}

func TestTwoNodesKeepSeparateStatus(t *testing.T) {
	a := state.NewStatus()
	b := state.NewStatus()
	// Change A's status
	if err := a.Set("degraded"); err != nil {
		t.Fatal(err)
	}
	if a.Get() != "degraded" || b.Get() != "healthy" {
		t.Fatal("changing A affected B")
	}
}
