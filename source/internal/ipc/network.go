package ipc

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"sync"
	"time"
)

type OnMessage func(Message)

func deadline(ctx context.Context, timeout time.Duration) time.Time {
	d := time.Now().Add(timeout)
	if cd, ok := ctx.Deadline(); ok && cd.Before(d) {
		return cd
	}
	return d
}
func makeAck(id string, m Message) Ack {
	return Ack{Version: Version, RequestID: m.RequestID, Receiver: id, Accepted: true}
}
func checkAck(a Ack, m Message) error {
	if a.Version != Version || a.RequestID != m.RequestID || !a.Accepted || a.Receiver == "" {
		return errors.New("invalid or unrelated acknowledgement")
	}
	return nil
}

// maxConns caps concurrent TCP handlers. Connections over the cap are closed
// straight away rather than queued. A variable so tests can lower it.
var maxConns = 32

// ServeTCP accepts connections until ctx is cancelled, then closes the
// listener and waits for every handler to finish. Cancellation is a normal
// stop and returns nil. A bad connection never stops the listener.
func ServeTCP(ctx context.Context, ln net.Listener, id string, timeout time.Duration, on OnMessage) error {
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	log.Printf("node=%s tcp=%s ready (max %d bytes per message)", id, ln.Addr(), MaxMessage)
	slots := make(chan struct{}, maxConns)
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				log.Printf("node=%s tcp listener closed", id)
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				return fmt.Errorf("tcp accept: %w", err)
			}
			// e.g. out of file descriptors: back off rather than spin or quit.
			log.Printf("ipc tcp accept: %v (retrying)", err)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(50 * time.Millisecond):
			}
			continue
		}
		select {
		case slots <- struct{}{}:
		default:
			log.Printf("ipc tcp refused %s: %d handlers busy", conn.RemoteAddr(), maxConns)
			conn.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			handleTCP(ctx, conn, id, timeout, on)
		}()
	}
}

// handleTCP runs one request/ack exchange. Any problem closes this
// connection only, and bad input never reaches on.
func handleTCP(ctx context.Context, conn net.Conn, id string, timeout time.Duration, on OnMessage) {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	// One deadline for the whole exchange, so a peer that trickles bytes
	// can't keep the handler alive by resetting a per-read timer.
	_ = conn.SetDeadline(time.Now().Add(timeout))
	payload, err := ReadFrame(conn)
	if err != nil {
		log.Printf("ipc tcp rejected %s: %v", conn.RemoteAddr(), err)
		return
	}
	m, err := receive(payload)
	if err != nil {
		log.Printf("ipc tcp rejected %s: %v", conn.RemoteAddr(), err)
		return
	}
	if on != nil {
		on(m)
	}
	log.Printf("ipc tcp from=%s req=%s accepted", m.NodeID, m.RequestID)
	reply, err := Encode(makeAck(id, m))
	if err == nil {
		err = WriteFrame(conn, reply)
	}
	if err != nil {
		log.Printf("ipc tcp ack to %s failed: %v", conn.RemoteAddr(), err)
	}
}

// opErr prefers the context's reason when the context is what ended the
// operation, so callers can tell a timeout or cancel from a network error.
func opErr(ctx context.Context, step string, err error) error {
	if cerr := ctx.Err(); cerr != nil {
		return fmt.Errorf("%s: %w", step, cerr)
	}
	return fmt.Errorf("%s: %w", step, err)
}

// SendTCP does one bounded round trip: dial, send one frame, read one ack.
// The budget is the earlier of the caller's deadline and timeout, and
// cancelling ctx closes the socket so a blocked read returns at once. There
// is no retry; a timeout is returned to the caller.
func SendTCP(ctx context.Context, address string, m Message, timeout time.Duration) (Ack, error) {
	if err := m.Validate(); err != nil {
		return Ack{}, err
	}
	payload, err := Encode(m)
	if err != nil {
		return Ack{}, err
	}
	ctx, cancel := context.WithDeadline(ctx, deadline(ctx, timeout))
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", address)
	if err != nil {
		return Ack{}, opErr(ctx, "dial", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	dl, _ := ctx.Deadline()
	_ = conn.SetDeadline(dl)
	if err := WriteFrame(conn, payload); err != nil {
		return Ack{}, opErr(ctx, "send", err)
	}
	reply, err := ReadFrame(conn)
	if err != nil {
		return Ack{}, opErr(ctx, "read ack", err)
	}
	return readAck(reply, m)
}

// ServeUDP reads datagrams until ctx is cancelled. Bad datagrams are logged
// and dropped; the sender gets no reply and will see its own timeout.
func ServeUDP(ctx context.Context, c *net.UDPConn, id string, timeout time.Duration, on OnMessage) error {
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	log.Printf("node=%s udp=%s ready (max %d bytes per message)", id, c.LocalAddr(), MaxMessage)
	// One byte more than allowed: a datagram that fills it was too big. With
	// a buffer of exactly MaxMessage, truncation would be invisible.
	buf := make([]byte, MaxMessage+1)
	for {
		n, addr, err := c.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil {
				log.Printf("node=%s udp socket closed", id)
				return nil
			}
			return fmt.Errorf("udp read: %w", err)
		}
		if n > MaxMessage {
			log.Printf("ipc udp dropped from %s: datagram over %d bytes", addr, MaxMessage)
			continue
		}
		m, err := receive(buf[:n])
		if err != nil {
			log.Printf("ipc udp dropped from %s: %v", addr, err)
			continue
		}
		if on != nil {
			on(m)
		}
		log.Printf("ipc udp from=%s req=%s accepted", m.NodeID, m.RequestID)
		reply, err := Encode(makeAck(id, m))
		if err == nil {
			_ = c.SetWriteDeadline(time.Now().Add(timeout))
			_, err = c.WriteToUDP(reply, addr)
		}
		if err != nil {
			log.Printf("ipc udp ack to %s failed: %v", addr, err)
		}
	}
}

// SendUDP sends one datagram and waits for one ack within the budget. The
// socket is connected, so only replies from address are delivered, and an
// ICMP "port unreachable" can surface as an immediate error.
func SendUDP(ctx context.Context, address string, m Message, timeout time.Duration) (Ack, error) {
	if err := m.Validate(); err != nil {
		return Ack{}, err
	}
	payload, err := Encode(m)
	if err != nil {
		return Ack{}, err
	}
	ctx, cancel := context.WithDeadline(ctx, deadline(ctx, timeout))
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "udp", address)
	if err != nil {
		return Ack{}, opErr(ctx, "dial", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	dl, _ := ctx.Deadline()
	_ = conn.SetDeadline(dl)
	if _, err := conn.Write(payload); err != nil {
		return Ack{}, opErr(ctx, "send", err)
	}
	buf := make([]byte, MaxMessage+1)
	n, err := conn.Read(buf)
	if err != nil {
		return Ack{}, opErr(ctx, "read ack", err)
	}
	return readAck(buf[:n], m)
}

// IsTimeout reports whether err came from running out of time rather than
// from a refusal or bad reply.
func IsTimeout(err error) bool {
	var ne net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout())
}
