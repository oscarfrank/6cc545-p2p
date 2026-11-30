package rpcfiles

import (
	"context"
	"errors"
	pb "example.edu/6cc545/cw1/api/files/v1"
	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/model"
	"example.edu/6cc545/cw1/internal/security"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"log"
	"strings"
	"time"
)

type Catalog interface{ Snapshot() []model.FileMetadata }
type Service struct {
	pb.UnimplementedFileServiceServer
	NodeID  string
	Catalog Catalog
	// Validator enables Week 9 checks: the caller's bearer token must
	// arrive with the call, and the claimed requester must match the
	// certificate the mTLS handshake verified. Nil keeps CW1 behaviour.
	Validator *security.TokenValidator
	// Versions fills the Week 10 fields (5 and 6): the committed
	// (Version, WriterID) for a name. Nil keeps CW1 behaviour — fields
	// stay zero and ToVersioned refuses such replies as old-style.
	Versions func(name string) (version uint64, writerID string, ok bool)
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
	if s.Validator != nil {
		// The per-call token travels as the authorization metadata — the
		// node forwards the caller's own validated credential.
		token := ""
		if md, ok := metadata.FromIncomingContext(ctx); ok {
			if vs := md.Get("authorization"); len(vs) == 1 && strings.HasPrefix(vs[0], "Bearer ") {
				token = strings.TrimPrefix(vs[0], "Bearer ")
			}
		}
		if _, err := s.Validator.Validate(token, "reader"); err != nil {
			if errors.Is(err, security.ErrForbidden) {
				return nil, status.Error(codes.PermissionDenied, "credential lacks the reader role")
			}
			return nil, status.Error(codes.Unauthenticated, "missing or invalid bearer credential")
		}
		// Certificate trust is not authorisation: the claimed requester
		// must match the SPIFFE identity the handshake verified. With a
		// validator set, a call that arrived without a verified client
		// certificate is refused — a body string is never identity, so
		// there is no skip path.
		p, ok := peer.FromContext(ctx)
		if !ok {
			return nil, status.Error(codes.Unauthenticated, "no peer information on the call")
		}
		ti, ok := p.AuthInfo.(credentials.TLSInfo)
		if !ok || len(ti.State.PeerCertificates) == 0 {
			return nil, status.Error(codes.Unauthenticated, "no verified client certificate on the call")
		}
		id, ok := security.PeerIDFromCert(ti.State.PeerCertificates[0])
		if !ok || id != r.GetRequesterId() {
			return nil, status.Error(codes.PermissionDenied, "requester_id does not match the verified certificate")
		}
	}
	snap := s.Catalog.Snapshot()
	files := make([]*pb.FileMetadata, len(snap))
	for i, f := range snap {
		files[i] = &pb.FileMetadata{Name: f.Name, Size: f.Size, Sha256: f.SHA256, ModifiedUnix: f.ModifiedUnix}
		if s.Versions != nil {
			if v, w, ok := s.Versions(f.Name); ok {
				files[i].Version, files[i].WriterId = v, w
			}
		}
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
