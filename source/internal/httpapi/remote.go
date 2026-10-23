package httpapi

import (
	"example.edu/6cc545/cw1/internal/rpcfiles"
	"example.edu/6cc545/cw1/internal/state"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"net/http"
	"time"
)

func RemoteFiles(reg *state.Registry, nodeID string, timeout time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// TODO W05_REMOTE: allow GET; obtain peer_id query value; look up the peer
		// in reg (missing -> 404); invoke rpcfiles.Fetch using r.Context(); return
		// JSON containing remote node_id and files; map InvalidArgument -> 400,
		// Unavailable -> 503, DeadlineExceeded -> 504; preserve earlier routes.
		ErrorJSON(w, http.StatusNotImplemented, "TODO W05_REMOTE")
	}
}

var _ = rpcfiles.Fetch
var _ = codes.Unavailable
var _ = status.Code
