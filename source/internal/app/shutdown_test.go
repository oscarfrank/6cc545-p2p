package app

import (
	"context"
	"net"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/config"
)

// A connection that has sent nothing yet is not "idle" to http.Server.Shutdown;
// ReadHeaderTimeout closes it after one Timeout. With a drain budget of only
// one Timeout the two race and Run reports a failed shutdown. Opening such a
// connection just before cancelling reproduces it every time.
//
// The 500ms timeout matters: Shutdown polls for idle connections at doubling
// intervals (about 1, 3, 7 ... 255, 511ms). The silent connection closes about
// 450ms after cancel, so with a 500ms budget the next poll lands past the
// deadline. With 300ms the 255ms poll happens to see it closed and the bug
// hides. Checked: 5/5 failures with the old budget, 5/5 passes with the fix.
func TestShutdownWithSilentConnection(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	c := config.Config{ID: "node-a", HTTP: addr, Timeout: 500 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, c) }()

	var conn net.Conn
	for i := 0; i < 50; i++ {
		if conn, err = net.Dial("tcp", addr); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		cancel()
		t.Fatalf("node never listened: %v", err)
	}
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown with a silent connection: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return")
	}
}
