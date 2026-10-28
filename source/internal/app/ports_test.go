package app

import (
	"bytes"
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/config"
)

// freeConfig picks four free loopback ports. Another process could take one
// between here and Run; that is acceptable for a local test.
func freeConfig(t *testing.T) config.Config {
	t.Helper()
	tcpPort := func() string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		return ln.Addr().String()
	}
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	udp := pc.LocalAddr().String()
	pc.Close()
	return config.Config{ID: "node-a", HTTP: tcpPort(), TCP: tcpPort(), UDP: udp, GRPC: tcpPort(), Timeout: time.Second}
}

// assertAllFree fails if any of the node's ports is still held.
func assertAllFree(t *testing.T, c config.Config) {
	t.Helper()
	for _, a := range []string{c.HTTP, c.TCP, c.GRPC} {
		ln, err := net.Listen("tcp", a)
		if err != nil {
			t.Errorf("tcp %s still held: %v", a, err)
			continue
		}
		ln.Close()
	}
	pc, err := net.ListenPacket("udp", c.UDP)
	if err != nil {
		t.Errorf("udp %s still held: %v", c.UDP, err)
		return
	}
	pc.Close()
}

// All four servers run, then Ctrl+C (cancel) must release every port.
func TestShutdownReleasesAllPorts(t *testing.T) {
	c := freeConfig(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, c) }()

	deadline := time.Now().Add(3 * time.Second)
	for {
		resp, err := http.Get("http://" + c.HTTP + "/healthz")
		if err == nil {
			resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("node never answered: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	assertAllFree(t, c)
}

// A busy HTTP port stops the node before any other server starts. A busy
// TCP or gRPC port fails startup too; the supplied wiring may have started
// the earlier socket servers, but it closes them, so nothing stays bound.
func TestBusyPortLeavesNothingBound(t *testing.T) {
	for _, busy := range []string{"http", "tcp", "grpc"} {
		t.Run(busy, func(t *testing.T) {
			c := freeConfig(t)
			addr := map[string]string{"http": c.HTTP, "tcp": c.TCP, "grpc": c.GRPC}[busy]
			blocker, err := net.Listen("tcp", addr)
			if err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			log.SetOutput(&logs)
			defer log.SetOutput(os.Stderr)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			err = Run(ctx, c)
			if err == nil || !strings.Contains(err.Error(), "address already in use") {
				t.Fatalf("want a bind error for the busy %s port, got %v", busy, err)
			}
			if busy == "http" && strings.Contains(logs.String(), " ready (") {
				t.Errorf("a server started before the HTTP bind failure:\n%s", logs.String())
			}
			blocker.Close()
			assertAllFree(t, c)
		})
	}
}
