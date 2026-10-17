package httpapi

import (
	"errors"
	"example.edu/6cc545/cw1/internal/state"
	"example.edu/6cc545/cw1/internal/strictjson"
	"io"
	"mime"
	"net/http"
	"strings"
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
	if err := strictjson.Decode(body, dst); err != nil {
		var je *strictjson.Error
		if errors.As(err, &je) {
			return &InputError{http.StatusBadRequest, je.Label}
		}
		return &InputError{http.StatusBadRequest, "malformed_json"}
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
