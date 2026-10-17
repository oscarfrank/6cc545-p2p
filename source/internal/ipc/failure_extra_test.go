package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

var okMsg = Message{Version: 1, RequestID: "after-1", NodeID: "node-a", Text: "still working?"}

func dialRaw(t *testing.T, network, addr string) net.Conn {
	t.Helper()
	c, err := net.Dial(network, addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// expectClosed waits for the server to close the connection without
// sending an ack.
func expectClosed(t *testing.T, c net.Conn, within time.Duration) time.Duration {
	t.Helper()
	start := time.Now()
	_ = c.SetReadDeadline(start.Add(within))
	n, err := c.Read(make([]byte, 64))
	if n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("want server to close with no reply, got n=%d err=%v", n, err)
	}
	return time.Since(start)
}

// expectNoReply checks a UDP sender hears nothing back.
func expectNoReply(t *testing.T, c net.Conn) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if n, err := c.Read(make([]byte, MaxMessage+1)); !IsTimeout(err) {
		t.Fatalf("want silence, got n=%d err=%v", n, err)
	}
}

// The supplied test shows an oversized frame is refused; this one also shows
// the listener is still usable afterwards.
func TestOversizedTCPFrameKeepsListener(t *testing.T) {
	rec := &recorder{}
	tcpAddr, _ := serve(t, rec, time.Second)
	c := dialRaw(t, "tcp", tcpAddr)
	if _, err := c.Write(header(MaxMessage + 904)); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, c, time.Second)
	if rec.count() != 0 {
		t.Fatal("oversized frame reached the inbox")
	}
	if _, err := SendTCP(context.Background(), tcpAddr, okMsg, time.Second); err != nil {
		t.Fatalf("listener unusable after bad frame: %v", err)
	}
}

func TestUnsupportedVersionOverTCP(t *testing.T) {
	rec := &recorder{}
	tcpAddr, _ := serve(t, rec, time.Second)
	c := dialRaw(t, "tcp", tcpAddr)
	if err := WriteFrame(c, []byte(`{"version":2,"request_id":"v2","node_id":"node-a","text":"from the future"}`)); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, c, time.Second)
	if rec.count() != 0 {
		t.Fatal("version 2 message was stored")
	}
}

func TestMalformedUDPKeepsSocket(t *testing.T) {
	rec := &recorder{}
	_, udpAddr := serve(t, rec, time.Second)
	c := dialRaw(t, "udp", udpAddr)
	if _, err := c.Write([]byte(`{"version":1,"request_id":`)); err != nil {
		t.Fatal(err)
	}
	expectNoReply(t, c)
	if rec.count() != 0 {
		t.Fatal("malformed datagram reached the inbox")
	}
	if _, err := SendUDP(context.Background(), udpAddr, okMsg, time.Second); err != nil {
		t.Fatalf("socket unusable after bad datagram: %v", err)
	}
}

// A datagram over the limit fills the MaxMessage+1 buffer and is dropped,
// even though its first 4096 bytes alone would be valid JSON plus padding.
func TestOversizedUDPDatagram(t *testing.T) {
	rec := &recorder{}
	_, udpAddr := serve(t, rec, time.Second)
	b, _ := json.Marshal(okMsg)
	big := append(b, []byte(strings.Repeat(" ", 5000))...)
	c := dialRaw(t, "udp", udpAddr)
	if _, err := c.Write(big); err != nil {
		t.Fatal(err)
	}
	expectNoReply(t, c)
	if rec.count() != 0 {
		t.Fatal("oversized datagram reached the inbox")
	}
	if _, err := SendUDP(context.Background(), udpAddr, okMsg, time.Second); err != nil {
		t.Fatal(err)
	}
}

// Slowloris: half a header, then nothing. The server must give up after its
// budget, close that connection and keep serving others.
func TestServerTimesOutIncompleteFrame(t *testing.T) {
	rec := &recorder{}
	tcpAddr, _ := serve(t, rec, 200*time.Millisecond)
	c := dialRaw(t, "tcp", tcpAddr)
	if _, err := c.Write([]byte{0, 0}); err != nil {
		t.Fatal(err)
	}
	took := expectClosed(t, c, 2*time.Second)
	if took < 150*time.Millisecond || took > time.Second {
		t.Fatalf("server closed after %s, want about its 200ms budget", took)
	}
	t.Logf("stalled connection closed after %s", took.Round(time.Millisecond))
	if _, err := SendTCP(context.Background(), tcpAddr, okMsg, time.Second); err != nil {
		t.Fatal(err)
	}
}

func closedPort(t *testing.T, network string) string {
	t.Helper()
	if network == "udp" {
		pc, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := pc.LocalAddr().String()
		pc.Close()
		return addr
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

// Nobody listening: fail within the budget, never hang. Which error shows up
// (refused or timeout) depends on the transport and OS.
func TestUnavailableServiceIsBounded(t *testing.T) {
	for _, tc := range []struct {
		network string
		send    func(context.Context, string, Message, time.Duration) (Ack, error)
	}{{"tcp", SendTCP}, {"udp", SendUDP}} {
		start := time.Now()
		_, err := tc.send(context.Background(), closedPort(t, tc.network), okMsg, 500*time.Millisecond)
		took := time.Since(start)
		if err == nil || took > time.Second {
			t.Fatalf("%s: err=%v after %s", tc.network, err, took)
		}
		t.Logf("%s to a closed port: %v (after %s)", tc.network, err, took.Round(time.Millisecond))
	}
}

// silentServer accepts connections and never answers.
func silentServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { c.Close() })
		}
	}()
	return ln.Addr().String()
}

// Cancelling mid-exchange (not before it, as the supplied test does) must
// end a blocked read at once, not after the 5s timeout.
func TestCancelUnblocksSend(t *testing.T) {
	addr := silentServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	_, err := SendTCP(ctx, addr, okMsg, 5*time.Second)
	if !errors.Is(err, context.Canceled) || time.Since(start) > time.Second {
		t.Fatalf("err=%v after %s; cancel must end the wait well before the 5s timeout", err, time.Since(start))
	}
}

// The caller's deadline wins when it is earlier than the local timeout.
func TestCallerDeadlineIsRespected(t *testing.T) {
	addr := silentServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := SendTCP(ctx, addr, okMsg, 5*time.Second)
	if !IsTimeout(err) || time.Since(start) > time.Second {
		t.Fatalf("err=%v after %s", err, time.Since(start))
	}
}

// Shutdown must not wait out a stalled client's 10s budget, and must leave
// both ports free.
func TestShutdownWithStalledClient(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	uc, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	tcpAddr, udpAddr := ln.Addr().String(), uc.LocalAddr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 2)
	go func() { done <- ServeTCP(ctx, ln, "node-b", 10*time.Second, nil) }()
	go func() { done <- ServeUDP(ctx, uc, "node-b", 10*time.Second, nil) }()

	c := dialRaw(t, "tcp", tcpAddr)
	_, _ = c.Write([]byte{0})
	time.Sleep(50 * time.Millisecond) // let the handler start

	start := time.Now()
	cancel()
	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("server returned %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("shutdown waited on the stalled client")
		}
	}
	t.Logf("both servers stopped %s after cancel", time.Since(start).Round(time.Millisecond))
	ln2, err := net.Listen("tcp", tcpAddr)
	if err != nil {
		t.Fatalf("tcp port not released: %v", err)
	}
	ln2.Close()
	pc2, err := net.ListenPacket("udp", udpAddr)
	if err != nil {
		t.Fatalf("udp port not released: %v", err)
	}
	pc2.Close()
}

// With the cap at 1, a second connection is closed at once instead of
// queuing behind the stalled first one.
func TestConnectionCap(t *testing.T) {
	old := maxConns
	maxConns = 1
	defer func() { maxConns = old }()
	rec := &recorder{}
	tcpAddr, _ := serve(t, rec, 400*time.Millisecond)
	first := dialRaw(t, "tcp", tcpAddr)
	_, _ = first.Write([]byte{0})
	time.Sleep(50 * time.Millisecond)
	second := dialRaw(t, "tcp", tcpAddr)
	if took := expectClosed(t, second, time.Second); took > 200*time.Millisecond {
		t.Fatalf("over-cap connection held for %s", took)
	}
	expectClosed(t, first, 2*time.Second) // first times out and frees the slot
	if _, err := SendTCP(context.Background(), tcpAddr, okMsg, time.Second); err != nil {
		t.Fatalf("slot not freed: %v", err)
	}
}

// A reply that doesn't match the request ID is an error, not a success.
func TestForgedUDPAckRejected(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	go func() {
		buf := make([]byte, MaxMessage+1)
		_, addr, err := pc.ReadFrom(buf)
		if err == nil {
			_, _ = pc.WriteTo([]byte(`{"version":1,"request_id":"someone-else","receiver":"node-x","accepted":true}`), addr)
		}
	}()
	if _, err := SendUDP(context.Background(), pc.LocalAddr().String(), okMsg, time.Second); !errors.Is(err, ErrBadAck) {
		t.Fatalf("got %v, want ErrBadAck", err)
	}
}
