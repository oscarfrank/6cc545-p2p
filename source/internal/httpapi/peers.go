package httpapi

import (
	"errors"
	"example.edu/6cc545/cw1/internal/model"
	"example.edu/6cc545/cw1/internal/state"
	"net/http"
)

// peerRequest is the POST body, separate from model.Peer so a client cannot
// set fields owned by the node (recorded_unix): the decoder rejects it as an
// unknown field.
type peerRequest struct {
	ID          string `json:"id"`
	HTTPAddress string `json:"http_address"`
	GRPCAddress string `json:"grpc_address"`
	Status      string `json:"status"`
}

// Peers serves /v1/peers: GET lists the sorted snapshot, POST records a new
// peer (201), a duplicate (409) or an invalid record (400).
func Peers(s *state.Registry) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			WriteJSON(w, http.StatusOK, s.Snapshot())
		case http.MethodPost:
			var req peerRequest
			if err := DecodeOne(w, r, &req); err != nil {
				RejectInput(w, err)
				return
			}
			p := model.Peer{ID: req.ID, HTTPAddress: req.HTTPAddress, GRPCAddress: req.GRPCAddress, Status: req.Status}
			if err := s.Add(p); err != nil {
				writeAddError(w, err)
				return
			}
			stored, _ := s.Get(p.ID)
			w.Header().Set("Location", "/v1/peers/"+p.ID)
			WriteJSON(w, http.StatusCreated, stored)
		default:
			w.Header().Set("Allow", "GET, POST")
			ErrorJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
		}
	}
}

// PeerByID serves /v1/peers/{id}.
func PeerByID(s *state.Registry) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			ErrorJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		p, err := s.Get(r.PathValue("id"))
		if err != nil {
			ErrorJSON(w, http.StatusNotFound, "peer_not_found")
			return
		}
		WriteJSON(w, http.StatusOK, p)
	}
}

func writeAddError(w http.ResponseWriter, err error) {
	var ve *model.ValidationError
	switch {
	case errors.As(err, &ve):
		ErrorJSON(w, http.StatusBadRequest, "invalid_"+ve.Field)
	case errors.Is(err, state.ErrDuplicate):
		ErrorJSON(w, http.StatusConflict, "duplicate_peer")
	case errors.Is(err, state.ErrSelf):
		ErrorJSON(w, http.StatusBadRequest, "peer_is_self")
	default:
		ErrorJSON(w, http.StatusInternalServerError, "internal_error")
	}
}

func writeFileAddError(w http.ResponseWriter, err error) {
	var ve *model.ValidationError
	switch {
	case errors.As(err, &ve):
		ErrorJSON(w, http.StatusBadRequest, "invalid_"+ve.Field)
	case errors.Is(err, state.ErrDuplicateName):
		ErrorJSON(w, http.StatusConflict, "duplicate_file")
	default:
		ErrorJSON(w, http.StatusInternalServerError, "internal_error")
	}
}

// Files serves /v1/files. GET lists the catalogue. POST adds one record.
// added, which may be nil, runs only after a successful insert, so a rejected
// request cannot announce a change. The handler does not know about events.
func Files(c *state.Catalog, added func(model.FileMetadata)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			WriteJSON(w, http.StatusOK, c.Snapshot())
		case http.MethodPost:
			var f model.FileMetadata
			if err := DecodeOne(w, r, &f); err != nil {
				RejectInput(w, err)
				return
			}
			if err := c.Add(f); err != nil {
				writeFileAddError(w, err)
				return
			}
			if added != nil {
				added(f)
			}
			WriteJSON(w, http.StatusCreated, f)
		default:
			w.Header().Set("Allow", "GET, POST")
			ErrorJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
		}
	}
}
