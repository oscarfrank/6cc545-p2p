package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"example.edu/6cc545/cw1/internal/state"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode"
)

const MaxBody = 4096

// DecodeOne enforces a single bounded JSON object. No state is mutated here.
// Order: media type, size, shape, duplicate keys, decode, trailing data.
func DecodeOne(w http.ResponseWriter, r *http.Request, dst any) error {
	mt, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		return &InputError{http.StatusUnsupportedMediaType, "unsupported_media_type"}
	}
	if cs, ok := params["charset"]; ok && !strings.EqualFold(cs, "utf-8") {
		return &InputError{http.StatusUnsupportedMediaType, "unsupported_charset"}
	}
	// Read through the limit, not Content-Length: a chunked body has none.
	body, err := io.ReadAll(http.MaxBytesReader(baseWriter(w), r.Body, MaxBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return &InputError{http.StatusRequestEntityTooLarge, "body_too_large"}
		}
		return &InputError{http.StatusBadRequest, "unreadable_body"}
	}
	if label := decodeStrict(body, dst); label != "" {
		return &InputError{http.StatusBadRequest, label}
	}
	return nil
}

type InputError struct {
	Status int
	Label  string
}

func (e *InputError) Error() string { return e.Label }
func RejectInput(w http.ResponseWriter, e error) {
	var in *InputError
	if errors.As(e, &in) {
		ErrorJSON(w, in.Status, in.Label)
		return
	}
	ErrorJSON(w, 400, "invalid_input")
}

type statusBody struct {
	Status string `json:"status"`
}

// StatusResource serves /v1/status. POST updates an existing resource and
// returns its new representation, so a success is 200, not 201.
func StatusResource(s *state.Status) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			WriteJSON(w, http.StatusOK, statusBody{Status: s.Get()})
		case http.MethodPost:
			var req statusBody // per request, never shared
			if err := DecodeOne(w, r, &req); err != nil {
				RejectInput(w, err)
				return
			}
			if err := s.Set(req.Status); err != nil {
				ErrorJSON(w, http.StatusBadRequest, "invalid_status")
				return
			}
			WriteJSON(w, http.StatusOK, statusBody{Status: req.Status})
		default:
			w.Header().Set("Allow", "GET, POST")
			ErrorJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
		}
	}
}

// decodeStrict decodes one JSON object into dst and returns "" or an error
// label. Beyond DisallowUnknownFields it rejects null, arrays, trailing data
// and duplicate keys.
func decodeStrict(data []byte, dst any) string {
	trimmed := bytes.TrimLeft(data, " \t\r\n")
	if len(trimmed) == 0 {
		return "empty_body"
	}
	if trimmed[0] != '{' {
		return "expected_object"
	}
	if label := rejectDupKeys(trimmed); label != "" {
		return label
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var typeErr *json.UnmarshalTypeError
		switch {
		case errors.As(err, &typeErr):
			return "invalid_field_type"
		case strings.HasPrefix(err.Error(), "json: unknown field "):
			return "unknown_field"
		default:
			return "malformed_json"
		}
	}
	if _, err := dec.Token(); err != io.EOF {
		return "trailing_data"
	}
	return ""
}

// rejectDupKeys walks the top-level keys. encoding/json keeps the last of
// repeated keys and matches names with Unicode case folding, so "status"
// and "ſtatus" would both fill the same field.
func rejectDupKeys(data []byte) string {
	dec := json.NewDecoder(bytes.NewReader(data))
	if _, err := dec.Token(); err != nil {
		return "malformed_json"
	}
	seen := make(map[string]bool)
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok {
			return "malformed_json"
		}
		k := foldKey(key)
		if seen[k] {
			return "duplicate_field"
		}
		seen[k] = true
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return "malformed_json"
		}
	}
	return ""
}

func foldKey(s string) string {
	return strings.Map(func(r rune) rune {
		min := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f < min {
				min = f
			}
		}
		return min
	}, s)
}
