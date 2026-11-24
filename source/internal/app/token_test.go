package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/config"

	jwt "github.com/golang-jwt/jwt/v5"
)

// signToken builds a teaching token with the test key, the same shape
// devtoken produces.
func signToken(t *testing.T, key []byte, role string) string {
	t.Helper()
	now := time.Now()
	c := jwt.MapClaims{
		"sub":  "student",
		"role": role,
		"iss":  "cw2-lab",
		"aud":  "cw2-api",
		"iat":  now.Unix(),
		"nbf":  now.Add(-time.Second).Unix(),
		"exp":  now.Add(5 * time.Minute).Unix(),
	}
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// The real node with JWT_KEY_FILE set: the workbook's own test — a reader's
// write must be refused AND leave no file in the store; without a token the
// route is 401; a writer's upload succeeds; health stays open; and an
// unknown path is 401 for an unauthenticated client (route discovery).
func TestRoutesRequireTokens(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i * 7)
	}
	// The last byte is a whitespace value: buildValidator must use the
	// file's bytes exactly as read. A TrimSpace fault either shortens the
	// key below 32 bytes — the node refuses to start — or changes it so
	// the tokens below stop matching; the test catches it either way.
	key[31] = '\n'
	keyFile := filepath.Join(t.TempDir(), "jwt.key")
	if err := os.WriteFile(keyFile, key, 0o600); err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	c := config.Config{ID: "node-a", HTTP: addr, Timeout: 2 * time.Second, DataDir: dataDir,
		JWTKeyFile: keyFile, JWTIssuer: "cw2-lab", JWTAudience: "cw2-api"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, c) }()

	deadline := time.Now().Add(10 * time.Second)
	for {
		// If Run exits during startup, report its real error at once
		// instead of waiting out the deadline.
		select {
		case err := <-done:
			t.Fatalf("node stopped during startup: %v", err)
		default:
		}
		resp, err := http.Get("http://" + addr + "/readyz")
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("node never became ready")
		}
		time.Sleep(20 * time.Millisecond)
	}

	base := "http://" + addr
	call := func(method, path, token, body string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != "" {
			// A real upload carries its claims: exact size and digest.
			sum := sha256.Sum256([]byte(body))
			req.Header.Set("Content-Type", "application/octet-stream")
			req.Header.Set("X-File-Size", strconv.Itoa(len(body)))
			req.Header.Set("X-File-SHA256", hex.EncodeToString(sum[:]))
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		return resp
	}

	reader := signToken(t, key, "reader")
	writer := signToken(t, key, "writer")

	// No token: 401, before the handler runs.
	if resp := call(http.MethodPut, "/v1/files/x.txt", "", "temperature=18.5\n"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no token: %d", resp.StatusCode)
	}
	// A reader's PUT: 403, and the store must be untouched.
	if resp := call(http.MethodPut, "/v1/files/x.txt", reader, "temperature=18.5\n"); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("reader PUT: %d", resp.StatusCode)
	}
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("rejected PUT changed state: %v", entries)
	}
	// A reader's read works.
	if resp := call(http.MethodGet, "/v1/files", reader, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("reader GET: %d", resp.StatusCode)
	}
	// A writer's upload succeeds and the file exists.
	if resp := call(http.MethodPut, "/v1/files/x.txt", writer, "temperature=18.5\n"); resp.StatusCode != http.StatusCreated {
		t.Fatalf("writer PUT: %d", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "x.txt")); err != nil {
		t.Fatalf("writer PUT left no file: %v", err)
	}
	// Health stays open without a token.
	if resp := call(http.MethodGet, "/healthz", "", ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz: %d", resp.StatusCode)
	}
	// An unknown path is 401 without a token: no route discovery.
	if resp := call(http.MethodGet, "/v1/secret/route", "", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unknown path without token: %d", resp.StatusCode)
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
