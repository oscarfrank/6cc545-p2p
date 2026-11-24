package httpapi

import (
	"crypto/tls"
	"errors"
	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/model"
	"example.edu/6cc545/cw1/internal/rpcfiles"
	"example.edu/6cc545/cw1/internal/state"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"log"
	"net"
	"net/http"
	"strings"
	"time"
)

type remoteFiles struct {
	NodeID string               `json:"node_id"`
	Files  []model.FileMetadata `json:"files"`
}

// PeerTLSFactory builds the mTLS client config for one dialled peer host.
// Nil in local teaching mode, where the CW1 plaintext transport is kept.
type PeerTLSFactory func(host string) (*tls.Config, error)

// RemoteFiles serves /v1/remote-files?peer_id=<id>: find the peer in this
// node's registry, call its FileService and return the answer. The request's
// context goes into the call, so an HTTP client that gives up also cancels
// the RPC. The reply is checked like untrusted input before it is returned.
// Week 9: the caller's own bearer token is forwarded with the RPC, and a
// non-nil peerTLS turns the transport into mTLS.
func RemoteFiles(reg *state.Registry, nodeID string, timeout time.Duration, peerTLS PeerTLSFactory) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			ErrorJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		ids := r.URL.Query()["peer_id"]
		if len(ids) != 1 || !config.ValidID(ids[0]) {
			ErrorJSON(w, http.StatusBadRequest, "invalid_peer_id")
			return
		}
		peer, err := reg.Get(ids[0])
		if err != nil {
			ErrorJSON(w, http.StatusNotFound, "peer_not_found")
			return
		}
		if peer.GRPCAddress == "" {
			ErrorJSON(w, http.StatusConflict, "peer_has_no_grpc_address")
			return
		}
		var tlsCfg *tls.Config
		if peerTLS != nil {
			host, _, e := net.SplitHostPort(peer.GRPCAddress)
			if e == nil {
				tlsCfg, e = peerTLS(host)
			}
			if e != nil {
				log.Printf("remote-files peer=%s addr=%s TLS: %v", peer.ID, peer.GRPCAddress, e)
				ErrorJSON(w, http.StatusBadGateway, "peer_tls_error")
				return
			}
		}
		// Forward the caller's own validated credential: Require has
		// already checked the header, so strip the Bearer prefix and pass
		// the raw token — Fetch re-adds the prefix as gRPC metadata.
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		resp, err := rpcfiles.Fetch(r.Context(), peer.GRPCAddress, nodeID, timeout, tlsCfg, token)
		if err != nil {
			log.Printf("remote-files peer=%s addr=%s grpc=%s: %v", peer.ID, peer.GRPCAddress, status.Code(err), err)
			writeRemoteError(w, r, err)
			return
		}
		node, files, err := rpcfiles.ToModel(resp)
		if err != nil {
			log.Printf("remote-files peer=%s addr=%s: %v", peer.ID, peer.GRPCAddress, err)
			writeRemoteError(w, r, err)
			return
		}
		// Something answered at the recorded address, but not the peer we
		// asked for: a stale or wrong registry entry. Don't pass it off as
		// that peer's files.
		if node != peer.ID {
			log.Printf("remote-files peer=%s addr=%s answered as %q", peer.ID, peer.GRPCAddress, node)
			ErrorJSON(w, http.StatusBadGateway, "peer_identity_mismatch")
			return
		}
		WriteJSON(w, http.StatusOK, remoteFiles{NodeID: node, Files: files})
	}
}

func writeRemoteError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return // the HTTP client has gone; there is nobody to answer
	}
	if errors.Is(err, rpcfiles.ErrBadResponse) {
		ErrorJSON(w, http.StatusBadGateway, "bad_peer_response")
		return
	}
	switch status.Code(err) {
	case codes.InvalidArgument:
		ErrorJSON(w, http.StatusBadRequest, "remote_invalid_argument")
	case codes.Unavailable:
		ErrorJSON(w, http.StatusServiceUnavailable, "peer_unavailable")
	case codes.DeadlineExceeded:
		ErrorJSON(w, http.StatusGatewayTimeout, "peer_timeout")
	default:
		ErrorJSON(w, http.StatusBadGateway, "peer_error")
	}
}
