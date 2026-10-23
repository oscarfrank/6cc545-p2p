package rpcfiles

import (
	"context"
	pb "example.edu/6cc545/cw1/api/files/v1"
	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/model"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type Catalog interface{ Snapshot() []model.FileMetadata }
type Service struct {
	pb.UnimplementedFileServiceServer
	NodeID  string
	Catalog Catalog
}

func (s *Service) ListFiles(ctx context.Context, r *pb.ListFilesRequest) (*pb.ListFilesResponse, error) {
	// TODO W05_SERVICE: check ctx.Err(); validate requester_id; snapshot the shared
	// catalogue; map every metadata field; return s.NodeID; no filesystem traversal.
	// Invalid requester -> codes.InvalidArgument; cancellation -> status.FromContextError.
	return nil, status.Error(codes.Unimplemented, "TODO W05_SERVICE")
}

var _ = config.ValidID
