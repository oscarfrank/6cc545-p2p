package model

import (
	"strings"
	"testing"
)

func TestPeerValidationCases(t *testing.T) {
	valid := Peer{ID: "node-b", HTTPAddress: "127.0.0.1:8082", Status: PeerUnknown}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid peer rejected: %v", err)
	}
	tests := []struct {
		name string
		p    Peer
	}{
		{"empty id", Peer{HTTPAddress: "127.0.0.1:8081", Status: PeerUnknown}},
		{"invalid id chars", Peer{ID: "node b", HTTPAddress: "127.0.0.1:8081", Status: PeerUnknown}},
		{"missing http address", Peer{ID: "n1", Status: PeerUnknown}},
		{"unspecified http", Peer{ID: "n1", HTTPAddress: "0.0.0.0:8081", Status: PeerUnknown}},
		{"no host", Peer{ID: "n1", HTTPAddress: ":8081", Status: PeerUnknown}},
		{"invalid grpc", Peer{ID: "n1", HTTPAddress: "127.0.0.1:8081", GRPCAddress: ":0", Status: PeerUnknown}},
		{"bad status", Peer{ID: "n1", HTTPAddress: "127.0.0.1:8081", Status: "running"}},
	}
	validCases := []Peer{
		{ID: "n1", HTTPAddress: "127.0.0.1:8081", GRPCAddress: "127.0.0.1:9091", Status: PeerOnline},
		{ID: "n1", HTTPAddress: "127.0.0.1:8081", Status: PeerOffline},
		{ID: "ipv6", HTTPAddress: "[::1]:8081", Status: PeerUnknown},
		// Week 8: an advertised address may be a lab DNS name or a routable
		// IP; only the unspecified address is rejected.
		{ID: "dns", HTTPAddress: "node-a:8080", GRPCAddress: "node-a:9090", Status: PeerUnknown},
		{ID: "routable", HTTPAddress: "8.8.8.8:8081", Status: PeerUnknown},
	}
	for _, p := range validCases {
		if err := p.Validate(); err != nil {
			t.Errorf("valid peer rejected: %v", err)
		}
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.p.Validate(); err == nil {
				t.Error("expected error")
			}
		})
	}
}

func TestFileValidationCases(t *testing.T) {
	valid := FileMetadata{Name: "notes.txt", Size: 73, SHA256: strings.Repeat("a", 64), ModifiedUnix: 1790589600}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid file rejected: %v", err)
	}
	tests := []struct {
		name string
		f    FileMetadata
	}{
		{"empty name", FileMetadata{Size: 1, SHA256: strings.Repeat("a", 64), ModifiedUnix: 0}},
		{"name with slash", FileMetadata{Name: "a/b", Size: 1, SHA256: strings.Repeat("a", 64), ModifiedUnix: 0}},
		{"name backslash", FileMetadata{Name: "a\\b", Size: 1, SHA256: strings.Repeat("a", 64), ModifiedUnix: 0}},
		{"name is dot", FileMetadata{Name: ".", Size: 1, SHA256: strings.Repeat("a", 64), ModifiedUnix: 0}},
		{"name is dotdot", FileMetadata{Name: "..", Size: 1, SHA256: strings.Repeat("a", 64), ModifiedUnix: 0}},
		{"negative size", FileMetadata{Name: "f", Size: -1, SHA256: strings.Repeat("a", 64), ModifiedUnix: 0}},
		{"short hash", FileMetadata{Name: "f", Size: 1, SHA256: "abc", ModifiedUnix: 0}},
		{"uppercase hash", FileMetadata{Name: "f", Size: 1, SHA256: strings.Repeat("A", 64), ModifiedUnix: 0}},
		{"negative modified", FileMetadata{Name: "f", Size: 1, SHA256: strings.Repeat("a", 64), ModifiedUnix: -1}},
		{"name with NUL", FileMetadata{Name: "f\x00", Size: 1, SHA256: strings.Repeat("a", 64), ModifiedUnix: 0}},
		{"name too long", FileMetadata{Name: strings.Repeat("x", 129), Size: 1, SHA256: strings.Repeat("a", 64), ModifiedUnix: 0}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.f.Validate(); err == nil {
				t.Error("expected error")
			}
		})
	}
}
