package rpcfiles

import (
	"context"
	pb "example.edu/6cc545/cw1/api/files/v1"
	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/model"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"log"
	"time"
)

type Catalog interface{ Snapshot() []model.FileMetadata }
type Service struct {
	pb.UnimplementedFileServiceServer
	NodeID  string
	Catalog Catalog
}

// ListFiles returns this node's catalogue: the same snapshot /v1/files
// serves, never a directory walk. An empty catalogue is a normal, successful
// answer. requester_id is checked for format only; it is not authentication.
func (s *Service) ListFiles(ctx context.Context, r *pb.ListFilesRequest) (*pb.ListFilesResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	if !config.ValidID(r.GetRequesterId()) {
		return nil, status.Error(codes.InvalidArgument, "requester_id must be 1-32 letters, digits, '-' or '_'")
	}
	snap := s.Catalog.Snapshot()
	files := make([]*pb.FileMetadata, len(snap))
	for i, f := range snap {
		files[i] = &pb.FileMetadata{Name: f.Name, Size: f.Size, Sha256: f.SHA256, ModifiedUnix: f.ModifiedUnix}
	}
	return &pb.ListFilesResponse{Files: files, NodeId: s.NodeID}, nil
}

// LogCalls records the method, the claimed requester, the result code and
// how much of the caller's deadline was left when the call arrived, which
// shows the deadline travelling with the request.
func LogCalls(nodeID string) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		budget := "none"
		if dl, ok := ctx.Deadline(); ok {
			budget = time.Until(dl).Round(time.Millisecond).String()
		}
		resp, err := handler(ctx, req)
		requester := ""
		if r, ok := req.(*pb.ListFilesRequest); ok {
			requester = r.GetRequesterId()
		}
		// %q keeps an unvalidated requester ID from breaking the log line.
		log.Printf("node=%s grpc %s requester=%q deadline_left=%s -> %s (%s)",
			nodeID, info.FullMethod, requester, budget, status.Code(err), time.Since(start).Round(time.Microsecond))
		return resp, err
	}
}
