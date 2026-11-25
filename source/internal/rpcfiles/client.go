package rpcfiles

import (
	"context"
	"crypto/tls"
	"errors"
	pb "example.edu/6cc545/cw1/api/files/v1"
	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/model"
	"example.edu/6cc545/cw1/internal/storage"
	"example.edu/6cc545/cw1/internal/syncstate"
	"fmt"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"time"
)

// Fetch asks the node at address for its files. The call is bounded by the
// earlier of ctx's deadline and timeout, and gRPC sends that deadline to the
// server with the request. Every failure is an error with a gRPC status; a
// nil error with no files means the peer answered and has none.
//
// Week 9: a non-nil tlsCfg replaces the CW1 plaintext credentials with TLS —
// the config carries this node's client certificate, the trusted CA and the
// dialled host as the server name — and a non-empty token is forwarded as
// the per-call authorization metadata.
func Fetch(ctx context.Context, address, requester string, timeout time.Duration, tlsCfg *tls.Config, token string) (*pb.ListFilesResponse, error) {
	if !config.ValidPeerAddress(address) {
		return nil, status.Errorf(codes.InvalidArgument, "gRPC address %q is not a well-formed host:port", address)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// The caller's own credential travels with the call; the serving node
	// checks it and the certificate identity together.
	if token != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
	}
	var creds credentials.TransportCredentials = insecure.NewCredentials()
	if tlsCfg != nil {
		creds = credentials.NewTLS(tlsCfg)
	}
	// NewClient only builds the client; nothing is dialled until the call,
	// so an absent server shows up as the RPC's error, not here.
	conn, err := grpc.NewClient(address,
		grpc.WithTransportCredentials(creds),
		grpc.WithDefaultCallOptions(grpc.MaxCallSendMsgSize(4096), grpc.MaxCallRecvMsgSize(65536)),
	)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	return pb.NewFileServiceClient(conn).ListFiles(ctx, &pb.ListFilesRequest{RequesterId: requester})
}

// ErrBadResponse means the peer answered, but with data that breaks the
// contract. It is never turned into an empty or partial list.
var ErrBadResponse = errors.New("invalid response from peer")

// ToVersioned checks a reply into the Week 10 records: every entry is
// validated with the syncstate rule (positive version, valid writer,
// name, size, digest), so a response from a node that does not carry the
// new fields — version 0, empty writer — is refused here rather than
// compared as a valid record. FromVersioned is the sending side of the
// same adapter; the wire fields are 5 and 6, new numbers, never
// repurposed.
func ToVersioned(resp *pb.ListFilesResponse) (string, []syncstate.Versioned, error) {
	if !config.ValidID(resp.GetNodeId()) {
		return "", nil, fmt.Errorf("%w: node_id %q", ErrBadResponse, resp.GetNodeId())
	}
	if len(resp.GetFiles()) > syncstate.MaxRecords {
		return "", nil, fmt.Errorf("%w: %d files exceeds the %d-record bound", ErrBadResponse, len(resp.GetFiles()), syncstate.MaxRecords)
	}
	files := make([]syncstate.Versioned, 0, len(resp.GetFiles()))
	for i, f := range resp.GetFiles() {
		v := syncstate.Versioned{
			Metadata: storage.Metadata{Name: f.GetName(), Size: f.GetSize(), SHA256: f.GetSha256()},
			Version:  f.GetVersion(), WriterID: f.GetWriterId(),
		}
		if err := v.Validate(); err != nil {
			return "", nil, fmt.Errorf("%w: file %d: %v", ErrBadResponse, i, err)
		}
		files = append(files, v)
	}
	return resp.GetNodeId(), files, nil
}

// FromVersioned maps records onto the wire shape.
func FromVersioned(nodeID string, files []syncstate.Versioned) *pb.ListFilesResponse {
	out := &pb.ListFilesResponse{NodeId: nodeID}
	for _, f := range files {
		out.Files = append(out.GetFiles(), &pb.FileMetadata{
			Name: f.Name, Size: f.Size, Sha256: f.SHA256,
			Version: f.Version, WriterId: f.WriterID,
		})
	}
	return out
}

// ToModel checks a reply like any other untrusted input: a well-formed
// node ID and every record valid. Generated types carry no business rules.
func ToModel(resp *pb.ListFilesResponse) (string, []model.FileMetadata, error) {
	if !config.ValidID(resp.GetNodeId()) {
		return "", nil, fmt.Errorf("%w: node_id %q", ErrBadResponse, resp.GetNodeId())
	}
	files := make([]model.FileMetadata, 0, len(resp.GetFiles()))
	for i, f := range resp.GetFiles() {
		m := model.FileMetadata{Name: f.GetName(), Size: f.GetSize(), SHA256: f.GetSha256(), ModifiedUnix: f.GetModifiedUnix()}
		if err := m.Validate(); err != nil {
			return "", nil, fmt.Errorf("%w: file %d: %v", ErrBadResponse, i, err)
		}
		files = append(files, m)
	}
	return resp.GetNodeId(), files, nil
}
