package rpcfiles

import (
	"context"
	pb "example.edu/6cc545/cw1/api/files/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"time"
)

func Fetch(ctx context.Context, address, requester string, timeout time.Duration) (*pb.ListFilesResponse, error) {
	// TODO W05_CLIENT: derive an operation context; create grpc.NewClient using
	// grpc.WithTransportCredentials(insecure.NewCredentials()) ONLY for loopback;
	// defer connection.Close(); invoke generated client with the operation context.
	// Set MaxCallSendMsgSize(4096) and MaxCallRecvMsgSize(65536), using
	// grpc.WithDefaultCallOptions. Do not call an empty/invalid address.
	// NewClient does not prove the server is reachable: the RPC does the I/O.
	return nil, status.Error(codes.Unimplemented, "TODO W05_CLIENT")
}

var _ = grpc.NewClient
var _ = insecure.NewCredentials
