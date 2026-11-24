package httpapi

import (
	"context"
	"encoding/json"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	pb "example.edu/6cc545/cw1/api/files/v1"
	"example.edu/6cc545/cw1/internal/model"
	"example.edu/6cc545/cw1/internal/state"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fakePeer answers ListFiles with a fixed reply or error after an optional
// delay, so each adapter mapping runs over a real gRPC connection.
type fakePeer struct {
	pb.UnimplementedFileServiceServer
	resp  *pb.ListFilesResponse
	err   error
	delay time.Duration
}

func (f fakePeer) ListFiles(ctx context.Context, r *pb.ListFilesRequest) (*pb.ListFilesResponse, error) {
	time.Sleep(f.delay)
	return f.resp, f.err
}

func startPeer(t *testing.T, f fakePeer) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	pb.RegisterFileServiceServer(srv, f)
	go srv.Serve(ln)
	t.Cleanup(srv.Stop)
	return ln.Addr().String()
}

func closedAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

func TestRemoteFilesMapping(t *testing.T) {
	good := &pb.ListFilesResponse{NodeId: "node-b", Files: []*pb.FileMetadata{
		{Name: "notes.txt", Size: 18, Sha256: strings.Repeat("a", 64), ModifiedUnix: 1},
	}}
	cases := []struct {
		name, query string
		peer        *fakePeer // nil: record the peer at a closed port
		noGRPC      bool
		code        int
		label       string
	}{
		{"success", "peer_id=node-b", &fakePeer{resp: good}, false, 200, ""},
		{"missing peer_id", "", nil, false, 400, "invalid_peer_id"},
		{"repeated peer_id", "peer_id=node-b&peer_id=node-b", nil, false, 400, "invalid_peer_id"},
		{"malformed peer_id", "peer_id=node%20b", nil, false, 400, "invalid_peer_id"},
		{"unknown peer", "peer_id=node-z", nil, false, 404, "peer_not_found"},
		{"peer without grpc", "peer_id=node-b", nil, true, 409, "peer_has_no_grpc_address"},
		{"remote invalid argument", "peer_id=node-b", &fakePeer{err: status.Error(codes.InvalidArgument, "x")}, false, 400, "remote_invalid_argument"},
		{"remote unavailable", "peer_id=node-b", nil, false, 503, "peer_unavailable"},
		{"remote deadline", "peer_id=node-b", &fakePeer{resp: good, delay: 300 * time.Millisecond}, false, 504, "peer_timeout"},
		{"remote internal", "peer_id=node-b", &fakePeer{err: status.Error(codes.Internal, "x")}, false, 502, "peer_error"},
		{"bad response", "peer_id=node-b", &fakePeer{resp: &pb.ListFilesResponse{NodeId: "node-b", Files: []*pb.FileMetadata{{Name: "../x", Sha256: "no"}}}}, false, 502, "bad_peer_response"},
		{"wrong node answered", "peer_id=node-b", &fakePeer{resp: &pb.ListFilesResponse{NodeId: "node-x"}}, false, 502, "peer_identity_mismatch"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			addr := closedAddr(t)
			if tc.peer != nil {
				addr = startPeer(t, *tc.peer)
			}
			if tc.noGRPC {
				addr = ""
			}
			reg := state.NewRegistry()
			if err := reg.Add(model.Peer{ID: "node-b", HTTPAddress: "127.0.0.1:8082", GRPCAddress: addr, Status: "unknown"}); err != nil {
				t.Fatal(err)
			}
			rr := httptest.NewRecorder()
			RemoteFiles(reg, "node-a", 100*time.Millisecond, nil).ServeHTTP(rr, httptest.NewRequest("GET", "/v1/remote-files?"+tc.query, nil))
			if rr.Code != tc.code {
				t.Fatalf("code %d, want %d: %s", rr.Code, tc.code, rr.Body)
			}
			var body map[string]any
			if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
				t.Fatalf("body not JSON: %s", rr.Body)
			}
			if tc.label != "" && body["error"] != tc.label {
				t.Fatalf("label %v, want %q", body["error"], tc.label)
			}
			if tc.label == "" && (body["node_id"] != "node-b" || len(body["files"].([]any)) != 1) {
				t.Fatalf("body %s", rr.Body)
			}
		})
	}
}

func TestRemoteFilesMethod(t *testing.T) {
	rr := httptest.NewRecorder()
	RemoteFiles(state.NewRegistry(), "node-a", time.Second, nil).ServeHTTP(rr, httptest.NewRequest("POST", "/v1/remote-files", nil))
	if rr.Code != 405 || rr.Header().Get("Allow") != "GET" {
		t.Fatalf("POST: %d Allow=%q", rr.Code, rr.Header().Get("Allow"))
	}
}
