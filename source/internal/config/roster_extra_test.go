package config

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// PEER_ROSTER validation: bad entries, the 128 bound, the node's own
// enrolment, and flag over environment over the teaching default.
func TestPeerRosterValidation(t *testing.T) {
	build := func(roster []string, id string) Config {
		return Config{ID: id, Timeout: 2 * time.Second, SecurityMode: "required",
			DataDir: "/data", PeerRoster: roster, JWTKeyFile: "/keys/jwt",
			JWTIssuer: "cw2-lab", JWTAudience: "cw2-api",
			HTTP: "127.0.0.1:8080", HTTPAdvertise: "http://node-a:8080",
			TLSCertFile: "c", TLSKeyFile: "k", CAFile: "ca", PeerHTTPAddr: "127.0.0.1:9444",
			PeerHTTPAdvert: "https://node-a:9444"}
	}
	if err := build([]string{"node-a", "bad id!"}, "node-a").Validate(); err == nil {
		t.Fatal("bad entry accepted")
	}
	big := []string{"node-a"}
	for i := 0; i < 128; i++ {
		big = append(big, fmt.Sprintf("node-b%03d", i))
	}
	if err := build(big, "node-a").Validate(); err == nil {
		t.Fatal("over-128 roster accepted")
	}
	if err := build([]string{"node-b", "node-c"}, "node-a").Validate(); err == nil {
		t.Fatal("own ID missing accepted")
	}
	if err := build([]string{"node-a", "node-b"}, "node-a").Validate(); err != nil {
		t.Fatalf("valid roster rejected: %v", err)
	}

	// flag beats environment
	t.Setenv("PEER_ROSTER", "node-b,node-c")
	c, err := Parse([]string{"-peer-roster", "node-a,node-b"}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.PeerRoster) != 2 || c.PeerRoster[0] != "node-a" {
		t.Fatalf("flag did not win: %v", c.PeerRoster)
	}
	// environment beats the default
	c2, err := Parse([]string{}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	if len(c2.PeerRoster) != 2 || c2.PeerRoster[0] != "node-b" {
		t.Fatalf("environment did not win: %v", c2.PeerRoster)
	}
	// the teaching default when neither is set
	t.Setenv("PEER_ROSTER", "")
	c3, err := Parse([]string{}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	if len(c3.PeerRoster) != 3 || c3.PeerRoster[0] != "node-a" || c3.PeerRoster[2] != "node-c" {
		t.Fatalf("teaching default missing: %v", c3.PeerRoster)
	}
	// local mode: no roster check at all (CW1 regression scope)
	local := Config{ID: "n1", Timeout: 2 * time.Second}
	if err := local.Validate(); err != nil {
		t.Fatalf("local mode must not check the roster: %v", err)
	}
}
