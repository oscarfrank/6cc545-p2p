package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"example.edu/6cc545/cw1/internal/model"
	"example.edu/6cc545/cw1/internal/state"
	"example.edu/6cc545/cw1/internal/storage"
)

func shaHex(b []byte) string {
	x := sha256.Sum256(b)
	return hex.EncodeToString(x[:])
}

// newTestHandler wires the store the way the application does, through the
// same shared CatalogueHook, so the wiring under test cannot drift from the
// wiring that ships.
func newTestHandler(t *testing.T, added func(model.FileMetadata)) (http.Handler, *state.Catalog, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := storage.New(dir, MaxStoreBytes)
	if err != nil {
		t.Fatal(err)
	}
	cat := state.NewCatalog()
	s.SetCommitHook(CatalogueHook(cat))
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/files", Files(cat))
	mux.HandleFunc("/v1/files/{name}", FileContent(cat, s, added))
	return mux, cat, dir
}

func put(t *testing.T, h http.Handler, name, content, size, sha string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/v1/files/"+name, strings.NewReader(content))
	if size != "" {
		req.Header.Set("X-File-Size", size)
	}
	if sha != "" {
		req.Header.Set("X-File-SHA256", sha)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func get(t *testing.T, h http.Handler, name string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/files/"+name, nil))
	return rec
}

func TestPutStoresContentAndCallsHookOnce(t *testing.T) {
	var got []model.FileMetadata
	h, cat, dir := newTestHandler(t, func(f model.FileMetadata) { got = append(got, f) })
	body := "temperature=18.5\n"
	rec := put(t, h, "notes.txt", body, strconv.Itoa(len(body)), shaHex([]byte(body)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("put: %d %s", rec.Code, rec.Body.String())
	}
	var stored model.FileMetadata
	if err := json.Unmarshal(rec.Body.Bytes(), &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Name != "notes.txt" || stored.Size != int64(len(body)) || stored.SHA256 != shaHex([]byte(body)) {
		t.Fatalf("body = %+v", stored)
	}
	if len(got) != 1 || got[0].Name != "notes.txt" || got[0].Size != int64(len(body)) {
		t.Fatalf("hook = %+v", got)
	}
	// The catalogue and the disk both hold the committed file.
	list := cat.Snapshot()
	if len(list) != 1 || list[0].Size != int64(len(body)) {
		t.Fatalf("catalogue = %+v", list)
	}
	onDisk, err := os.ReadFile(filepath.Join(dir, "notes.txt"))
	if err != nil || string(onDisk) != body {
		t.Fatalf("disk = %q (%v)", onDisk, err)
	}
}

func TestPutReplacesFileAndCatalogueEntry(t *testing.T) {
	var got []model.FileMetadata
	h, cat, _ := newTestHandler(t, func(f model.FileMetadata) { got = append(got, f) })
	v1 := "first version"
	v2 := "second version, longer"
	if rec := put(t, h, "doc.txt", v1, strconv.Itoa(len(v1)), shaHex([]byte(v1))); rec.Code != http.StatusCreated {
		t.Fatalf("put 1 (create): %d %s", rec.Code, rec.Body.String())
	}
	if rec := put(t, h, "doc.txt", v2, strconv.Itoa(len(v2)), shaHex([]byte(v2))); rec.Code != http.StatusOK {
		t.Fatalf("put 2 (replace): %d %s", rec.Code, rec.Body.String())
	}
	if len(got) != 2 || got[1].Size != int64(len(v2)) {
		t.Fatalf("hook = %+v", got)
	}
	list := cat.Snapshot()
	if len(list) != 1 || list[0].Size != int64(len(v2)) || list[0].SHA256 != shaHex([]byte(v2)) {
		t.Fatalf("catalogue = %+v", list)
	}
	rec := get(t, h, "doc.txt")
	if rec.Code != http.StatusOK || rec.Body.String() != v2 {
		t.Fatalf("get: %d %q", rec.Code, rec.Body.String())
	}
}

// TestConcurrentUploadsKeepCatalogueAgreeingWithStore hammers one name from
// many goroutines. Every catalogue read must describe a version that was
// really committed (never a mixture), and at the end the catalogue must
// describe exactly the version the store serves. Before the commit hook
// moved the catalogue update inside the store's commit critical section, the
// Set calls could invert and leave the catalogue on an old version for good.
func TestConcurrentUploadsKeepCatalogueAgreeingWithStore(t *testing.T) {
	h, cat, _ := newTestHandler(t, nil)
	const writers = 12
	const rounds = 20
	known := make(map[string]bool)
	for i := 0; i < writers*rounds; i++ {
		known[shaHex([]byte("version "+strconv.Itoa(i)))] = true
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			for _, f := range cat.Snapshot() {
				if !known[f.SHA256] {
					t.Errorf("catalogue advertised a version that was never committed: %+v", f)
					return
				}
			}
		}
	}()
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for r := 0; r < rounds; r++ {
				body := "version " + strconv.Itoa(i*rounds+r)
				if rec := put(t, h, "shared.txt", body, strconv.Itoa(len(body)), shaHex([]byte(body))); rec.Code != http.StatusOK && rec.Code != http.StatusCreated {
					t.Errorf("put: %d %s", rec.Code, rec.Body.String())
					return
				}
			}
		}(i)
	}
	wg.Wait()
	close(stop)
	<-done
	// The final catalogue entry describes exactly what the store serves.
	rec := get(t, h, "shared.txt")
	if rec.Code != http.StatusOK {
		t.Fatalf("get: %d %s", rec.Code, rec.Body.String())
	}
	served := shaHex(rec.Body.Bytes())
	list := cat.Snapshot()
	if len(list) != 1 || list[0].SHA256 != served {
		t.Fatalf("catalogue = %+v, store serves %s", list, served)
	}
}

// shortBody closes early: it delivers part of the claimed body and then
// fails, the way a disconnected client does.
type shortBody struct {
	data []byte
	sent bool
}

func (s *shortBody) Read(p []byte) (int, error) {
	if !s.sent {
		s.sent = true
		return copy(p, s.data), nil
	}
	return 0, io.ErrUnexpectedEOF
}

func TestPutDisconnectedClientAnswers400(t *testing.T) {
	h, cat, dir := newTestHandler(t, nil)
	req := httptest.NewRequest(http.MethodPut, "/v1/files/gone.txt", &shortBody{data: []byte("partial bo")})
	req.Header.Set("X-File-Size", "100")
	req.Header.Set("X-File-SHA256", shaHex([]byte("partial body that never arrives")))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || errorLabel(t, rec) != "unreadable_body" {
		t.Fatalf("disconnect: %d %s", rec.Code, rec.Body.String())
	}
	// Nothing was committed or advertised.
	if len(cat.Snapshot()) != 0 {
		t.Fatalf("catalogue = %+v", cat.Snapshot())
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("failed upload left files: %v", entries)
	}
}

func TestPutFailedVerificationPublishesNothing(t *testing.T) {
	var got []model.FileMetadata
	h, cat, dir := newTestHandler(t, func(f model.FileMetadata) { got = append(got, f) })
	// A wrong digest: the bytes arrive, the claim does not match, the write
	// must fail and nothing may be advertised.
	rec := put(t, h, "safe.txt", "abc", "3", shaHex([]byte("xyz")))
	if rec.Code != http.StatusConflict || errorLabel(t, rec) != "integrity_mismatch" {
		t.Fatalf("bad digest: %d %s", rec.Code, rec.Body.String())
	}
	// A short body against a larger claim.
	rec = put(t, h, "safe.txt", "ab", "3", shaHex([]byte("ab")))
	if rec.Code != http.StatusConflict || errorLabel(t, rec) != "integrity_mismatch" {
		t.Fatalf("short: %d %s", rec.Code, rec.Body.String())
	}
	if len(got) != 0 || len(cat.Snapshot()) != 0 {
		t.Fatalf("hook = %+v catalogue = %+v", got, cat.Snapshot())
	}
	// Nothing was written to the storage root either.
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("rejected writes left files: %v", entries)
	}
	// The store still works afterwards.
	if rec := put(t, h, "safe.txt", "abc", "3", shaHex([]byte("abc"))); rec.Code != http.StatusCreated {
		t.Fatalf("recovery put: %d %s", rec.Code, rec.Body.String())
	}
	if len(got) != 1 {
		t.Fatalf("hook = %+v", got)
	}
}

func TestPutRejectsBadClaimsAndNames(t *testing.T) {
	h, cat, _ := newTestHandler(t, nil)
	body := "abc"
	good := shaHex([]byte(body))
	for _, tc := range []struct {
		name, size, sha string
		wantCode        int
		wantErr         string
	}{
		{"ok.txt", "", good, 400, "invalid_claim"},         // missing size
		{"ok.txt", "abc", good, 400, "invalid_claim"},      // not a number
		{"ok.txt", "-1", good, 400, "invalid_claim"},       // negative
		{"ok.txt", "3", "", 400, "invalid_claim"},          // missing digest
		{"ok.txt", "3", "zz", 400, "invalid_claim"},        // malformed digest
		{"CON", "3", good, 400, "invalid_name"},            // reserved name
		{".hidden", "3", good, 400, "invalid_name"},        // leading dot
		{"ok.txt", "1048577", good, 413, "file_too_large"}, // above the store maximum
	} {
		rec := put(t, h, tc.name, body, tc.size, tc.sha)
		if rec.Code != tc.wantCode || errorLabel(t, rec) != tc.wantErr {
			t.Errorf("%s/%s/%s: want %d %s, got %d %s", tc.name, tc.size, tc.sha, tc.wantCode, tc.wantErr, rec.Code, rec.Body.String())
		}
	}
	if len(cat.Snapshot()) != 0 {
		t.Fatalf("catalogue = %+v", cat.Snapshot())
	}
}

func TestGetReturnsContentAndMetadataHeaders(t *testing.T) {
	h, _, _ := newTestHandler(t, nil)
	body := "hello world"
	if rec := put(t, h, "data.bin", body, "11", shaHex([]byte(body))); rec.Code != http.StatusCreated {
		t.Fatalf("put: %d %s", rec.Code, rec.Body.String())
	}
	rec := get(t, h, "data.bin")
	if rec.Code != http.StatusOK {
		t.Fatalf("get: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != body {
		t.Fatalf("body = %q", rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "application/octet-stream" ||
		rec.Header().Get("X-File-Size") != "11" ||
		rec.Header().Get("X-File-SHA256") != shaHex([]byte(body)) {
		t.Fatalf("headers = %v", rec.Header())
	}
}

func TestGetMissingAndCorrupted(t *testing.T) {
	h, _, dir := newTestHandler(t, nil)
	rec := get(t, h, "missing.txt")
	if rec.Code != http.StatusNotFound || errorLabel(t, rec) != "file_not_found" {
		t.Fatalf("missing: %d %s", rec.Code, rec.Body.String())
	}
	body := "hello"
	if rec := put(t, h, "gone.txt", body, "5", shaHex([]byte(body))); rec.Code != http.StatusCreated {
		t.Fatalf("put: %d %s", rec.Code, rec.Body.String())
	}
	// Corrupt the committed file behind the store's back: a read must
	// report it as the server's own integrity, not serve wrong bytes.
	if err := os.WriteFile(filepath.Join(dir, "gone.txt"), []byte("HELLO"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec = get(t, h, "gone.txt")
	if rec.Code != http.StatusInternalServerError || errorLabel(t, rec) != "storage_integrity" {
		t.Fatalf("corrupted: %d %s", rec.Code, rec.Body.String())
	}
}

func TestStorageDisabledAnswers503(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/files/{name}", FileContent(state.NewCatalog(), nil, nil))
	put := httptest.NewRequest(http.MethodPut, "/v1/files/x.txt", strings.NewReader("x"))
	put.Header.Set("X-File-Size", "1")
	put.Header.Set("X-File-SHA256", shaHex([]byte("x")))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, put)
	if rec.Code != http.StatusServiceUnavailable || errorLabel(t, rec) != "storage_disabled" {
		t.Fatalf("put disabled: %d %s", rec.Code, rec.Body.String())
	}
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/v1/files/x.txt", nil))
	if rec2.Code != http.StatusServiceUnavailable || errorLabel(t, rec2) != "storage_disabled" {
		t.Fatalf("get disabled: %d %s", rec2.Code, rec2.Body.String())
	}
}

func TestContentMethodNotAllowed(t *testing.T) {
	h, _, _ := newTestHandler(t, nil)
	req := httptest.NewRequest(http.MethodPost, "/v1/files/x.txt", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, PUT" {
		t.Fatalf("post: %d Allow=%q %s", rec.Code, rec.Header().Get("Allow"), rec.Body.String())
	}
}
