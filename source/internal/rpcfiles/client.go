package rpcfiles

import (
	"context"
	"errors"
	pb "example.edu/6cc545/cw1/api/files/v1"
	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/model"
	"fmt"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"time"
)

// Fetch asks the node at address for its files. The call is bounded by the
// earlier of ctx's deadline and timeout, and gRPC sends that deadline to the
// server with the request. Every failure is an error with a gRPC status; a
// nil error with no files means the peer answered and has none.
func Fetch(ctx context.Context, address, requester string, timeout time.Duration) (*pb.ListFilesResponse, error) {
	if !config.ValidPeerAddress(address) {
		return nil, status.Errorf(codes.InvalidArgument, "gRPC address %q is not a well-formed host:port", address)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// NewClient only builds the client; nothing is dialled until the call,
	// so an absent server shows up as the RPC's error, not here.
	conn, err := grpc.NewClient(address,
		// Plain text on loopback for CW1 only; CW2 replaces this with TLS.
		grpc.WithTransportCredentials(insecure.NewCredentials()),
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
