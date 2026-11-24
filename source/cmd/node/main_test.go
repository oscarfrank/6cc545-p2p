package main

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestSigtermStopsNodeCleanly exercises the real signal wiring: it builds
// this package's binary, starts it as a process, waits until /healthz
// answers, then sends SIGTERM — what docker compose stop sends. The node
// must exit with code 0, with the clean-stop log line, within the
// documented drain budget (2 x the operation timeout) plus a small
// margin; Compose's 10 s stop_grace_period is the outer bound, after
// which Docker would SIGKILL it.
func TestSigtermStopsNodeCleanly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("delivering SIGTERM to a process is not supported on windows")
	}
	bin := filepath.Join(t.TempDir(), "node")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	const timeout = "500ms" // drain budget 2 x timeout = 1 s
	var out bytes.Buffer
	cmd := exec.Command(bin, "-id", "sigterm-test", "-http", addr, "-data-dir", t.TempDir(), "-timeout", timeout)
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	defer func() { _ = cmd.Process.Kill() }()
	// On failure paths the process may still be writing to out, and -race
	// would report the read as a race instead of the real message: kill
	// and wait first, then print.
	settle := func() string {
		_ = cmd.Process.Kill()
		select {
		case <-done:
		case <-time.After(time.Second):
		}
		return out.String()
	}

	deadline := time.Now().Add(20 * time.Second)
	for {
		resp, err := http.Get("http://" + addr + "/healthz")
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("node never listened:\n%s", settle())
		}
		time.Sleep(20 * time.Millisecond)
	}

	start := time.Now()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	// 2 x timeout = 1 s drain budget, plus a margin for process exit.
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("exit: %v\n%s", err, out.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("SIGTERM shutdown overran the drain budget:\n%s", settle())
	}
	if d := time.Since(start); d > 2500*time.Millisecond {
		t.Fatalf("shutdown took %s, over 2 x timeout + margin:\n%s", d, out.String())
	}
	if !strings.Contains(out.String(), "stopped, http listener closed") {
		t.Fatalf("no clean-stop log line:\n%s", out.String())
	}
}
