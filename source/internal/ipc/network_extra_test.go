package ipc

import (
	"context"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"
)

// recorder stands in for the inbox: it keeps what OnMessage was given.
type recorder struct {
	mu  sync.Mutex
	got []Message
}

func (r *recorder) on(m Message) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, m)
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.got)
}

// serve starts both servers for node-b on free loopback ports and checks,
// when the test ends, that each returns nil promptly after cancel.
func serve(t *testing.T, rec *recorder, timeout time.Duration) (tcpAddr, udpAddr string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	uc, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 2)
	go func() { done <- ServeTCP(ctx, ln, "node-b", timeout, rec.on) }()
	go func() { done <- ServeUDP(ctx, uc, "node-b", timeout, rec.on) }()
	t.Cleanup(func() {
		cancel()
		for i := 0; i < 2; i++ {
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("server returned %v on cancel", err)
				}
			case <-time.After(2 * time.Second):
				t.Error("server did not stop after cancel")
			}
		}
	})
	return ln.Addr().String(), uc.LocalAddr().String()
}

// The supplied round-trip test passes a nil callback; this checks that the
// accepted message itself is what reaches the inbox, on both transports.
func TestRoundTripsStoreTheMessage(t *testing.T) {
	rec := &recorder{}
	tcpAddr, udpAddr := serve(t, rec, time.Second)
	for _, tc := range []struct {
		addr string
		send func(context.Context, string, Message, time.Duration) (Ack, error)
		m    Message
	}{
		{tcpAddr, SendTCP, Message{Version: 1, RequestID: "tcp-1", NodeID: "node-a", Text: "hello over tcp"}},
		{udpAddr, SendUDP, Message{Version: 1, RequestID: "udp-1", NodeID: "node-a", Text: "hello over udp"}},
	} {
		ack, err := tc.send(context.Background(), tc.addr, tc.m, time.Second)
		if err != nil || ack.Receiver != "node-b" || ack.RequestID != tc.m.RequestID {
			t.Fatalf("%s: ack %+v, %v", tc.m.RequestID, ack, err)
		}
	}
	if rec.count() != 2 || rec.got[0].Text != "hello over tcp" || rec.got[1].Text != "hello over udp" {
		t.Fatalf("stored %+v", rec.got)
	}
}

func TestConcurrentTCPClients(t *testing.T) {
	rec := &recorder{}
	tcpAddr, _ := serve(t, rec, 2*time.Second)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			m := Message{Version: 1, RequestID: fmt.Sprintf("c%02d", i), NodeID: "node-a", Text: "x"}
			if _, err := SendTCP(context.Background(), tcpAddr, m, 2*time.Second); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	if rec.count() != 20 {
		t.Fatalf("stored %d of 20", rec.count())
	}
}
