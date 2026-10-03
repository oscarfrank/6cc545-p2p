package config

import (
	"testing"
	"time"
)

func TestValidateBoundaries(t *testing.T) {
	tests := []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{"valid basic", Config{ID: "node-a", HTTP: "127.0.0.1:8081", Timeout: 2 * time.Second}, false},
		{"valid IPv6 loopback", Config{ID: "node-z", HTTP: "[::1]:8081", Timeout: 5 * time.Second}, false},
		{"valid localhost", Config{ID: "test-1", HTTP: "localhost:9999", Timeout: 1 * time.Second}, false},
		{"timeout exactly 30s", Config{ID: "n1", HTTP: "127.0.0.1:8081", Timeout: 30 * time.Second}, false},
		{"timeout just over 30s", Config{ID: "n1", HTTP: "127.0.0.1:8081", Timeout: 30*time.Second + 1}, true},
		{"timeout zero", Config{ID: "n1", HTTP: "127.0.0.1:8081", Timeout: 0}, true},
		{"timeout negative", Config{ID: "n1", HTTP: "127.0.0.1:8081", Timeout: -1 * time.Second}, true},
		{"empty ID", Config{ID: "", HTTP: "127.0.0.1:8081", Timeout: 2 * time.Second}, true},
		{"ID too long", Config{ID: "abcdefghijklmnopqrstuvwxyz0123456", HTTP: "127.0.0.1:8081", Timeout: 2 * time.Second}, true},
		{"ID with spaces", Config{ID: "node a", HTTP: "127.0.0.1:8081", Timeout: 2 * time.Second}, true},
		{"missing host", Config{HTTP: ":8081", ID: "n1", Timeout: 2 * time.Second}, true},
		{"port zero", Config{HTTP: "127.0.0.1:0", ID: "n1", Timeout: 2 * time.Second}, true},
		{"non-loopback", Config{HTTP: "0.0.0.0:8081", ID: "n1", Timeout: 2 * time.Second}, true},
		{"optional addresses valid", Config{ID: "n1", HTTP: "127.0.0.1:8081", TCP: "127.0.0.1:7001", UDP: "127.0.0.1:7101", GRPC: "127.0.0.1:9091", Timeout: time.Second}, false},
		{"optional tcp non-loopback", Config{ID: "n1", HTTP: "127.0.0.1:8081", TCP: "0.0.0.0:7001", Timeout: time.Second}, true},
		{"optional udp malformed", Config{ID: "n1", HTTP: "127.0.0.1:8081", UDP: "localhost", Timeout: time.Second}, true},
		{"optional grpc port zero", Config{ID: "n1", HTTP: "127.0.0.1:8081", GRPC: "127.0.0.1:0", Timeout: time.Second}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr = %v", err, tt.wantErr)
			}
		})
	}
}

func TestParseRejectsBadInput(t *testing.T) {
	// Unknown flag should produce an error
	if _, err := Parse([]string{"-bogus"}, nil); err == nil {
		t.Fatal("unknown flag accepted")
	}
}
