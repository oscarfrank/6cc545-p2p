package ipc

import (
	"context"
	"io"
	"log"
	"net"
	"os"
	"testing"
	"time"
)

// Loopback numbers for comparing the two transports as this protocol uses
// them. They say nothing about a real network.

func benchServer(b *testing.B) (string, string) {
	log.SetOutput(io.Discard) // one log line per message would dominate the timing
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	uc, _ := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 2)
	go func() { done <- ServeTCP(ctx, ln, "bench-server", time.Second, nil) }()
	go func() { done <- ServeUDP(ctx, uc, "bench-server", time.Second, nil) }()
	b.Cleanup(func() {
		cancel()
		<-done
		<-done // both servers have logged their last line; only now restore logging
		log.SetOutput(os.Stderr)
	})
	return ln.Addr().String(), uc.LocalAddr().String()
}

var benchMsg = Message{Version: 1, RequestID: "bench-1", NodeID: "node-a", Text: "hello"}

// One message per connection, as the protocol specifies: dial, frame, ack, close.
func BenchmarkTCPRoundTrip(b *testing.B) {
	addr, _ := benchServer(b)
	payload, _ := Encode(benchMsg)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SendTCP(context.Background(), addr, benchMsg, time.Second); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(len(payload)+4), "req-bytes") // after ResetTimer, which clears metrics
}

// Just the connection setup and teardown, to see how much of the round trip
// is the handshake rather than the message.
func BenchmarkTCPDialOnly(b *testing.B) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	for i := 0; i < b.N; i++ {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			b.Fatal(err)
		}
		c.Close()
	}
}

func BenchmarkUDPRoundTrip(b *testing.B) {
	_, addr := benchServer(b)
	payload, _ := Encode(benchMsg)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SendUDP(context.Background(), addr, benchMsg, time.Second); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(len(payload)), "req-bytes")
}
