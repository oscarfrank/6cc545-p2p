// Command ipcraw sends a file's bytes to a node with no client-side checks,
// so the receiver's rejection paths can be exercised by hand: over TCP as
// one frame carrying the file's real length (even over the limit), over UDP
// as one datagram. The supplied ipcclient only ever sends valid messages.
package main

import (
	"context"
	"encoding/binary"
	"example.edu/6cc545/cw1/internal/ipc"
	"flag"
	"fmt"
	"net"
	"os"
	"time"
)

func main() {
	network := flag.String("network", "tcp", "tcp or udp")
	target := flag.String("target", "127.0.0.1:7002", "target socket")
	file := flag.String("file", "", "bytes to send, unchecked")
	timeout := flag.Duration("timeout", 2*time.Second, "overall timeout")
	flag.Parse()
	if *file == "" || (*network != "tcp" && *network != "udp") {
		fmt.Fprintln(os.Stderr, "usage: ipcraw -network tcp|udp -target host:port -file path")
		os.Exit(2)
	}
	start := time.Now()
	reply, err := send(*network, *target, *file, *timeout)
	took := time.Since(start).Round(time.Millisecond)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s %s: %v (after %s)\n", *network, *target, err, took)
		os.Exit(1)
	}
	fmt.Printf("%s reply after %s: %s\n", *network, took, reply)
}

func send(network, target, path string, timeout time.Duration) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, network, target)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	dl, _ := ctx.Deadline()
	_ = conn.SetDeadline(dl)
	if network == "tcp" {
		frame := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
		if _, err := conn.Write(append(frame, data...)); err != nil {
			return nil, fmt.Errorf("sent %d-byte frame, write failed: %w", len(data), err)
		}
		reply, err := ipc.ReadFrame(conn)
		if err != nil {
			return nil, fmt.Errorf("sent %d-byte frame, no ack: %w", len(data), err)
		}
		return reply, nil
	}
	if _, err := conn.Write(data); err != nil {
		return nil, fmt.Errorf("sent %d-byte datagram, write failed: %w", len(data), err)
	}
	buf := make([]byte, ipc.MaxMessage+1)
	n, err := conn.Read(buf)
	if err != nil {
		return nil, fmt.Errorf("sent %d-byte datagram, no reply: %w", len(data), err)
	}
	return buf[:n], nil
}
