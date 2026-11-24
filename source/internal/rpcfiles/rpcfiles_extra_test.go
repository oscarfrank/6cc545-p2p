package rpcfiles

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	pb "example.edu/6cc545/cw1/api/files/v1"
	"example.edu/6cc545/cw1/internal/model"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fixedCatalog []model.FileMetadata

func (c fixedCatalog) Snapshot() []model.FileMetadata { return append([]model.FileMetadata{}, c...) }

// serve runs srv on a free loopback port until the test ends.
func serve(t *testing.T, srv *grpc.Server) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	t.Cleanup(srv.Stop)
	return ln.Addr().String()
}

func serviceAt(t *testing.T, svc pb.FileServiceServer, opts ...grpc.ServerOption) string {
	t.Helper()
	srv := grpc.NewServer(opts...)
	pb.RegisterFileServiceServer(srv, svc)
	return serve(t, srv)
}

func TestEmptyCatalogueIsASuccess(t *testing.T) {
	addr := serviceAt(t, &Service{NodeID: "node-b", Catalog: fixedCatalog{}})
	resp, err := Fetch(context.Background(), addr, "node-a", time.Second, nil, "")
	if err != nil || resp.GetNodeId() != "node-b" || len(resp.GetFiles()) != 0 {
		t.Fatalf("resp=%v err=%v; an empty catalogue must be a successful answer", resp, err)
	}
}

// The deadline set by the caller travels with the request: the server sees
// roughly the same budget, not "no deadline".
func TestDeadlinePropagatesToServer(t *testing.T) {
	seen := make(chan time.Duration, 1)
	probe := func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
		left := time.Duration(-1)
		if dl, ok := ctx.Deadline(); ok {
			left = time.Until(dl)
		}
		seen <- left
		return h(ctx, req)
	}
	addr := serviceAt(t, &Service{NodeID: "node-b", Catalog: fixedCatalog{}}, grpc.UnaryInterceptor(probe))
	if _, err := Fetch(context.Background(), addr, "node-a", 1500*time.Millisecond, nil, ""); err != nil {
		t.Fatal(err)
	}
	left := <-seen
	if left < time.Second || left > 1500*time.Millisecond {
		t.Fatalf("server saw %s of deadline, want just under 1.5s", left)
	}
	t.Logf("client budget 1.5s, server saw %s left", left.Round(time.Millisecond))
}

type slowCatalog struct{ delay time.Duration }

func (s slowCatalog) Snapshot() []model.FileMetadata {
	time.Sleep(s.delay)
	return nil
}

func TestSlowServerHitsDeadline(t *testing.T) {
	addr := serviceAt(t, &Service{NodeID: "node-b", Catalog: slowCatalog{300 * time.Millisecond}})
	start := time.Now()
	_, err := Fetch(context.Background(), addr, "node-a", 100*time.Millisecond, nil, "")
	if status.Code(err) != codes.DeadlineExceeded || time.Since(start) > 250*time.Millisecond {
		t.Fatalf("err=%v after %s", err, time.Since(start))
	}
}

func TestCancelledCallerFailsAtOnce(t *testing.T) {
	addr := serviceAt(t, &Service{NodeID: "node-b", Catalog: fixedCatalog{}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Fetch(ctx, addr, "node-a", time.Second, nil, ""); status.Code(err) != codes.Canceled {
		t.Fatalf("client with cancelled context: %v", err)
	}
}

// The client's 4096-byte send limit stops an oversized request before it
// leaves the process.
func TestOversizedRequestRejected(t *testing.T) {
	addr := serviceAt(t, &Service{NodeID: "node-b", Catalog: fixedCatalog{}})
	_, err := Fetch(context.Background(), addr, strings.Repeat("x", 5000), time.Second, nil, "")
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("got %v", err)
	}
}

func TestFetchRefusesBadAddress(t *testing.T) {
	// Week 8: a routable peer address is valid form, so only malformed or
	// unspecified addresses are refused here; reaching the dial is the
	// caller's choice.
	for _, addr := range []string{"", "not-an-address", "0.0.0.0:9092", ":nope"} {
		if _, err := Fetch(context.Background(), addr, "node-a", time.Second, nil, ""); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%q: %v", addr, err)
		}
	}
}

// A peer that answers with data breaking the contract is an error, not a
// partial or empty list.
func TestToModelRejectsBadResponses(t *testing.T) {
	for name, resp := range map[string]*pb.ListFilesResponse{
		"missing node id": {Files: nil},
		"bad hash":        {NodeId: "node-b", Files: []*pb.FileMetadata{{Name: "a.txt", Size: 1, Sha256: "nothex"}}},
		"path as name":    {NodeId: "node-b", Files: []*pb.FileMetadata{{Name: "../etc/passwd", Size: 1, Sha256: strings.Repeat("0", 64)}}},
	} {
		if _, files, err := ToModel(resp); !errors.Is(err, ErrBadResponse) || files != nil {
			t.Errorf("%s: files=%v err=%v", name, files, err)
		}
	}
	node, files, err := ToModel(&pb.ListFilesResponse{NodeId: "node-b"})
	if err != nil || node != "node-b" || files == nil || len(files) != 0 {
		t.Fatalf("empty answer: %q %v %v", node, files, err)
	}
}
