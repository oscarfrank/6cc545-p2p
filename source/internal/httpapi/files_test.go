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

func seededFile(name string) model.FileMetadata {
	return model.FileMetadata{
		Name:         name,
		Size:         17,
		SHA256:       strings.Repeat("ab", 32),
		ModifiedUnix: 1700000000,
	}
}

func TestFilesListReturnsSortedCatalogue(t *testing.T) {
	cat := state.NewCatalog()
	for _, n := range []string{"c.txt", "a.txt", "b.txt"} {
		if err := cat.Add(seededFile(n)); err != nil {
			t.Fatal(err)
		}
	}
	h := Files(cat)
	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/v1/files", nil))
	if get.Code != http.StatusOK {
		t.Fatalf("get: %d %s", get.Code, get.Body.String())
	}
	var listed []model.FileMetadata
	if err := json.Unmarshal(get.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed) != 3 || listed[0].Name != "a.txt" || listed[1].Name != "b.txt" || listed[2].Name != "c.txt" {
		t.Fatalf("list = %+v", listed)
	}
}

func TestFilesMetadataPostRetiredInWeek7(t *testing.T) {
	// The Week 1-6 JSON metadata POST is retired: a local file can only
	// enter the catalogue through a verified storage commit now. The route
	// still lists, and POST is a plain 405.
	h := Files(state.NewCatalog())
	body := `{"name":"week6.txt","size":17,"sha256":"` + strings.Repeat("ab", 32) + `","modified_unix":1700000000}`
	post := httptest.NewRecorder()
	h.ServeHTTP(post, httptest.NewRequest(http.MethodPost, "/v1/files", strings.NewReader(body)))
	if post.Code != http.StatusMethodNotAllowed || post.Header().Get("Allow") != "GET" {
		t.Fatalf("post: %d Allow=%q %s", post.Code, post.Header().Get("Allow"), post.Body.String())
	}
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
