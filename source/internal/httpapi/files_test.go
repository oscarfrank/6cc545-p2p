package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"example.edu/6cc545/cw1/internal/model"
	"example.edu/6cc545/cw1/internal/state"
)

func week6File() model.FileMetadata {
	return model.FileMetadata{
		Name:         "week6.txt",
		Size:         17,
		SHA256:       strings.Repeat("ab", 32),
		ModifiedUnix: 1700000000,
	}
}

func postFiles(t *testing.T, h http.Handler, method, body, contentType string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "/v1/files", strings.NewReader(body))
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func errorLabel(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("error body: %v (%s)", err, w.Body.String())
	}
	return body.Error
}

func TestFilesPostAddsRecordAndCallsHookOnce(t *testing.T) {
	cat := state.NewCatalog()
	var got []model.FileMetadata
	h := Files(cat, func(f model.FileMetadata) { got = append(got, f) })
	want := week6File()
	body, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}

	created := postFiles(t, h, http.MethodPost, string(body), "application/json")
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	var stored model.FileMetadata
	if err := json.Unmarshal(created.Body.Bytes(), &stored); err != nil {
		t.Fatal(err)
	}
	if stored != want {
		t.Fatalf("body = %+v, want %+v", stored, want)
	}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("hook = %+v", got)
	}

	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/v1/files", nil))
	if get.Code != http.StatusOK {
		t.Fatalf("get: %d %s", get.Code, get.Body.String())
	}
	var listed []model.FileMetadata
	if err := json.Unmarshal(get.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0] != want {
		t.Fatalf("list = %+v", listed)
	}

	again := postFiles(t, h, http.MethodPost, string(body), "application/json")
	if again.Code != http.StatusConflict || errorLabel(t, again) != "duplicate_file" {
		t.Fatalf("duplicate: %d %s", again.Code, again.Body.String())
	}
	if len(got) != 1 {
		t.Fatalf("hook called %d times after duplicate", len(got))
	}

	badHash := want
	badHash.SHA256 = "not-a-hash"
	badBody, err := json.Marshal(badHash)
	if err != nil {
		t.Fatal(err)
	}
	rejected := postFiles(t, h, http.MethodPost, string(badBody), "application/json")
	if rejected.Code != http.StatusBadRequest || errorLabel(t, rejected) != "invalid_sha256" {
		t.Fatalf("bad hash: %d %s", rejected.Code, rejected.Body.String())
	}

	unknown := `{"name":"other.txt","size":1,"sha256":"` + strings.Repeat("ab", 32) + `","modified_unix":1,"owner":"x"}`
	unknownResp := postFiles(t, h, http.MethodPost, unknown, "application/json")
	if unknownResp.Code != http.StatusBadRequest || errorLabel(t, unknownResp) != "unknown_field" {
		t.Fatalf("unknown field: %d %s", unknownResp.Code, unknownResp.Body.String())
	}

	malformed := postFiles(t, h, http.MethodPost, "{", "application/json")
	if malformed.Code != http.StatusBadRequest || errorLabel(t, malformed) != "malformed_json" {
		t.Fatalf("malformed: %d %s", malformed.Code, malformed.Body.String())
	}

	plain := postFiles(t, h, http.MethodPost, string(body), "text/plain")
	if plain.Code != http.StatusUnsupportedMediaType || errorLabel(t, plain) != "unsupported_media_type" {
		t.Fatalf("media type: %d %s", plain.Code, plain.Body.String())
	}

	put := postFiles(t, h, http.MethodPut, string(body), "application/json")
	if put.Code != http.StatusMethodNotAllowed || put.Header().Get("Allow") != "GET, POST" {
		t.Fatalf("put: %d Allow=%q %s", put.Code, put.Header().Get("Allow"), put.Body.String())
	}
	if len(got) != 1 {
		t.Fatalf("hook called %d times, want 1", len(got))
	}
}

func TestFilesPostWithNilHook(t *testing.T) {
	h := Files(state.NewCatalog(), nil)
	body, err := json.Marshal(week6File())
	if err != nil {
		t.Fatal(err)
	}
	w := postFiles(t, h, http.MethodPost, string(body), "application/json")
	if w.Code != http.StatusCreated {
		t.Fatalf("nil hook: %d %s", w.Code, w.Body.String())
	}
}
