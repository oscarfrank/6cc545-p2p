// Command rpcclient calls FileService.ListFiles on one node directly and
// prints the files or the gRPC status code. It is a test probe; nodes use
// the same rpcfiles.Fetch through /v1/remote-files.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"google.golang.org/grpc/status"

	"example.edu/6cc545/cw1/internal/rpcfiles"
)

func main() {
	target := flag.String("target", "127.0.0.1:9092", "gRPC address of the node to ask")
	requester := flag.String("requester", "node-a", "requester_id to send (an unverified claim)")
	timeout := flag.Duration("timeout", 2*time.Second, "deadline for the call, sent to the server")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	start := time.Now()
	// The CW1 teaching client stays plaintext with no token; the secure
	// deployment reaches the same service through TLS and a credential.
	resp, err := rpcfiles.Fetch(ctx, *target, *requester, *timeout, nil, "")
	took := time.Since(start).Round(time.Microsecond)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ListFiles %s failed after %s: code=%s: %v\n", *target, took, status.Code(err), err)
		os.Exit(1)
	}
	node, files, err := rpcfiles.ToModel(resp)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ListFiles %s answered after %s, but: %v\n", *target, took, err)
		os.Exit(1)
	}
	fmt.Printf("ListFiles from %s: %d files (%s)\n", node, len(files), took)
	for _, f := range files {
		fmt.Printf("  %-14s %6d bytes  sha256=%s…  modified_unix=%d\n", f.Name, f.Size, f.SHA256[:12], f.ModifiedUnix)
	}
}
