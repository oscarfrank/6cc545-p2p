package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/config"
)

// populatedRoot writes n files into dir so recovery — which re-hashes every
// file — takes long enough to observe the wiring window.
func populatedRoot(t *testing.T, dir string, n int) {
	t.Helper()
	body := make([]byte, 8192)
	for i := 0; i < n; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%05d.txt", i)), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func startRun(t *testing.T, c config.Config) (addr string, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr = ln.Addr().String()
	ln.Close()
	c.HTTP = addr
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan error, 1)
	go func() { ch <- Run(ctx, c) }()
	return addr, cancel, ch
}

// TestReadyWindowObservable runs the real lifecycle against a populated
// storage root: recovery re-hashes every file, which makes the wiring
// phase long enough to observe. Liveness must answer 200 while readiness
// still answers 503 — and every other route must answer 503 too, so a
// client that does not check /readyz gets "not ready", not a confident
// wrong answer from half-wired routes.
func TestReadyWindowObservable(t *testing.T) {
	dir := t.TempDir()
	populatedRoot(t, dir, 4000)
	c := config.Config{ID: "node-a", Timeout: 2 * time.Second, DataDir: dir}
	addr, cancel, done := startRun(t, c)
	defer cancel()

	sawHealth, sawNotReady, sawFilesGated := false, false, false
	filesServedEarly := false
	deadline := time.Now().Add(20 * time.Second)
	ready := false
	for !ready {
		// Ask the gated route first: readiness only turns false -> true, so
		// a 200 from /v1/files can only ever be followed by a 200 from
		// /readyz. The real bug is the reverse pair.
		if f, err := http.Get("http://" + addr + "/v1/files"); err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(f.Body, 4096))
			f.Body.Close()
			if f.StatusCode == http.StatusServiceUnavailable {
				sawFilesGated = true
			}
			filesServedEarly = f.StatusCode == http.StatusOK
		}
		if h, err := http.Get("http://" + addr + "/healthz"); err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(h.Body, 4096))
			h.Body.Close()
			if h.StatusCode == http.StatusOK {
				sawHealth = true
			}
		}
		if r, err := http.Get("http://" + addr + "/readyz"); err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 4096))
			r.Body.Close()
			switch r.StatusCode {
			case http.StatusServiceUnavailable:
				sawNotReady = true
				if filesServedEarly {
					t.Fatal("gate broken: /v1/files answered 200 while /readyz said 503")
				}
			case http.StatusOK:
				ready = true
			}
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("node never became ready (health=%v notReady=%v filesGated=%v)", sawHealth, sawNotReady, sawFilesGated)
		}
		time.Sleep(2 * time.Millisecond)
	}
	if !sawHealth {
		t.Error("/healthz never answered 200 during the wiring window")
	}
	if !sawNotReady {
		t.Error("/readyz never answered 503 during the wiring window")
	}
	if !sawFilesGated {
		t.Error("/v1/files never answered 503 during the wiring window")
	}
	// After readiness, the recovered files are served for real.
	f, err := http.Get("http://" + addr + "/v1/files")
	if err != nil {
		t.Fatalf("/v1/files after readiness: %v", err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(f.Body, 1<<20))
	f.Body.Close()
	if f.StatusCode != http.StatusOK {
		t.Errorf("/v1/files after readiness: %s", f.Status)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop")
	}
}

// Stopping the node while it is still recovering (a SIGTERM into a long
// recovery, docker compose stop on a slow volume) is an early stop, not a
// fault: Run must report a clean stop, so compose does not record a
// failed container.
func TestStopDuringRecoveryIsClean(t *testing.T) {
	dir := t.TempDir()
	populatedRoot(t, dir, 4000)
	c := config.Config{ID: "node-a", Timeout: 2 * time.Second, DataDir: dir}
	addr, cancel, done := startRun(t, c)
	defer cancel()

	// Wait until the node is up enough to observe the window, then stop.
	deadline := time.Now().Add(20 * time.Second)
	for {
		if r, err := http.Get("http://" + addr + "/readyz"); err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 4096))
			r.Body.Close()
			if r.StatusCode == http.StatusServiceUnavailable {
				break
			}
			if r.StatusCode == http.StatusOK {
				t.Fatal("recovery finished before the stop: test window too small")
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("node never showed the recovery window")
		}
		time.Sleep(2 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("early stop reported as failure: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop")
	}
}
