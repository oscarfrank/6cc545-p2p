package httpapi

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"example.edu/6cc545/cw1/internal/model"
	"example.edu/6cc545/cw1/internal/state"
	"example.edu/6cc545/cw1/internal/storage"
)

// MaxStoreBytes is the teaching limit for one stored file. It bounds the
// request body as well, so an upload cannot stream more than one byte past
// the store's own maximum.
const MaxStoreBytes = 1 << 20

// CatalogueHook returns the store commit hook that keeps the catalogue in
// step with the store: it upserts the committed record inside the store's
// commit critical section. The application wiring and the tests share this
// one function, so the wiring cannot drift from what is tested. A Set error
// cannot happen for a name the store accepted, but it is logged, not
// dropped.
func CatalogueHook(cat *state.Catalog) func(storage.Metadata) {
	return func(m storage.Metadata) {
		f := model.FileMetadata{
			Name:         m.Name,
			Size:         m.Size,
			SHA256:       m.SHA256,
			ModifiedUnix: time.Now().Unix(),
		}
		if err := cat.Set(f); err != nil {
			log.Printf("catalogue set after commit failed name=%q: %v", m.Name, err)
		}
	}
}

// FileContent serves /v1/files/{name}: PUT streams the request body into the
// store as real content, and only after the store has committed the verified
// bytes does the added hook run (Task 7.6: file.added is published after a
// successful commit, never before). GET returns the committed bytes with
// their metadata in headers.
//
// The client declares its expectations in headers — X-File-Size and
// X-File-SHA256 — and the store verifies them against the bytes that arrive.
// The catalogue is not written here: the store's commit hook (wired by the
// application with CatalogueHook) updates it inside the commit critical
// section, so it can never lag or invert against the store. cat is read
// only, to echo the committed record's descriptive timestamp. A store of nil
// means storage is disabled (-data-dir empty): the routes answer 503
// rather than writing nowhere.
// ContentStore is the commit path the content route uses. The store
// itself satisfies it; the Week 10 synchronisation wiring substitutes a
// versioning implementation that holds per-name commit ownership and
// stamps (Version, WriterID).
type ContentStore interface {
	PutReport(ctx context.Context, name string, r io.Reader, size int64, sha string) (storage.Metadata, bool, error)
	Open(name string) (io.ReadCloser, storage.Metadata, error)
}

func FileContent(cat *state.Catalog, s ContentStore, added func(model.FileMetadata)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		switch r.Method {
		case http.MethodPut:
			if s == nil {
				ErrorJSON(w, http.StatusServiceUnavailable, "storage_disabled")
				return
			}
			size, err := strconv.ParseInt(r.Header.Get("X-File-Size"), 10, 64)
			if err != nil || size < 0 {
				ErrorJSON(w, http.StatusBadRequest, "invalid_claim")
				return
			}
			sha := r.Header.Get("X-File-SHA256")
			if sha == "" {
				ErrorJSON(w, http.StatusBadRequest, "invalid_claim")
				return
			}
			// Backstop: the store stops reading at the claim plus one byte,
			// and this stops the whole request at the store maximum plus one,
			// so even a lying claim cannot stream unbounded bytes.
			body := http.MaxBytesReader(w, r.Body, MaxStoreBytes+1)
			m, created, err := s.PutReport(r.Context(), name, body, size, sha)
			if err != nil {
				writeStorageError(w, "put", name, err)
				return
			}
			// The commit has happened, catalogue included, so the event can
			// follow: a failed write is never advertised, and a committed
			// write is never rolled back for an event failure. The response
			// echoes the record the hook wrote when it is still this commit's
			// record; under a same-name race it falls back to this request's
			// own timestamp rather than echoing another version's.
			f := model.FileMetadata{
				Name:   m.Name,
				Size:   m.Size,
				SHA256: m.SHA256,
			}
			if rec, ok := cat.Get(m.Name); ok && rec.SHA256 == m.SHA256 {
				f.ModifiedUnix = rec.ModifiedUnix
			} else {
				f.ModifiedUnix = time.Now().Unix()
			}
			if added != nil {
				added(f)
			}
			// RFC 9110: 201 when the PUT created the resource, 200 when it
			// replaced one. The store reports which, from inside the commit
			// critical section, so the answer is exact rather than guessed.
			if created {
				WriteJSON(w, http.StatusCreated, f)
			} else {
				WriteJSON(w, http.StatusOK, f)
			}

		case http.MethodGet:
			if s == nil {
				ErrorJSON(w, http.StatusServiceUnavailable, "storage_disabled")
				return
			}
			rc, m, err := s.Open(name)
			if err != nil {
				writeStorageError(w, "get", name, err)
				return
			}
			defer rc.Close()
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("X-File-Size", strconv.FormatInt(m.Size, 10))
			w.Header().Set("X-File-SHA256", m.SHA256)
			w.WriteHeader(http.StatusOK)
			if _, err := io.Copy(w, rc); err != nil {
				// Headers are already sent; the client sees a short body.
				log.Printf("file content copy failed name=%q: %v", m.Name, err)
			}

		default:
			w.Header().Set("Allow", "GET, PUT")
			ErrorJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
		}
	}
}

// writeStorageError maps store errors to short labels. Put's ErrIntegrity is
// the client's bytes not matching their claim (409); Open's ErrIntegrity is
// this node's own stored copy found damaged (500). The two wrap the same
// sentinel, so the direction — which call returned it — decides the status.
// Detail goes to the log, never to the client.
func writeStorageError(w http.ResponseWriter, direction, name string, err error) {
	switch {
	case errors.Is(err, storage.ErrInvalidName):
		ErrorJSON(w, http.StatusBadRequest, "invalid_name")
	case errors.Is(err, storage.ErrInvalidClaim):
		ErrorJSON(w, http.StatusBadRequest, "invalid_claim")
	case errors.Is(err, storage.ErrTooLarge):
		ErrorJSON(w, http.StatusRequestEntityTooLarge, "file_too_large")
	case errors.Is(err, storage.ErrIntegrity) && direction == "put":
		ErrorJSON(w, http.StatusConflict, "integrity_mismatch")
	case errors.Is(err, storage.ErrIntegrity):
		ErrorJSON(w, http.StatusInternalServerError, "storage_integrity")
	case errors.Is(err, context.Canceled):
		ErrorJSON(w, http.StatusBadRequest, "request_cancelled")
	case errors.Is(err, storage.ErrSourceFailed):
		ErrorJSON(w, http.StatusBadRequest, "unreadable_body")
	case errors.Is(err, os.ErrNotExist):
		ErrorJSON(w, http.StatusNotFound, "file_not_found")
	default:
		ErrorJSON(w, http.StatusInternalServerError, "internal_error")
	}
	log.Printf("storage %s failed name=%q: %v", direction, name, err)
}
