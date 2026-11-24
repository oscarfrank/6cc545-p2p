package config

import (
	"os"
	"testing"
	"time"
)

func TestEnvironmentBeatsLocalDefaults(t *testing.T) {
	t.Setenv("NODE_ID", "node-x")
	t.Setenv("HTTP_ADDR", "0.0.0.0:8080")
	t.Setenv("GRPC_ADDR", "0.0.0.0:9090")
	t.Setenv("DATA_DIR", "/tmp/node-x")
	// Wildcard listens must be advertised, so the deployment names a host.
	t.Setenv("HTTP_ADVERTISE", "http://node-x:8080")
	t.Setenv("GRPC_ADVERTISE", "node-x:9090")
	c, err := Parse([]string{}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	if c.ID != "node-x" || c.HTTP != "0.0.0.0:8080" || c.GRPC != "0.0.0.0:9090" || c.DataDir != "/tmp/node-x" {
		t.Fatalf("environment not applied: %+v", c)
	}
	if !c.Container {
		t.Fatal("listen addresses from the environment should mark container mode")
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("container addresses rejected: %v", err)
	}
}

func TestExplicitFlagBeatsEnvironment(t *testing.T) {
	t.Setenv("HTTP_ADDR", "0.0.0.0:8080")
	t.Setenv("DATA_DIR", "/tmp/node-x")
	c, err := Parse([]string{"-http", "127.0.0.1:9999", "-data-dir", ""}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	if c.HTTP != "127.0.0.1:9999" {
		t.Fatalf("flag did not win: %q", c.HTTP)
	}
	if c.Container {
		t.Fatal("a flag-given listen address must not imply container mode")
	}
	// An explicitly emptied flag means "disabled on purpose" and must not
	// fall through to the environment either.
	if c.DataDir != "" {
		t.Fatalf("explicitly emptied -data-dir fell through to DATA_DIR: %q", c.DataDir)
	}
}

func TestLocalDefaultsWithoutEnvironment(t *testing.T) {
	c, err := Parse([]string{}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	if c.ID != "node-a" || c.HTTP != "127.0.0.1:8081" {
		t.Fatalf("local defaults changed: %+v", c)
	}
	if c.Container {
		t.Fatal("no environment, no container mode")
	}
}

// Seeds and advertised addresses are what other nodes dial; on their own
// they do not widen this node's listen policy.
func TestSeedsAndAdvertiseDoNotWidenListenPolicy(t *testing.T) {
	t.Setenv("PEER_SEEDS", "node-b:9090")
	t.Setenv("HTTP_ADVERTISE", "http://node-a:8080")
	c, err := Parse([]string{}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	if c.Container {
		t.Fatal("advertise/seed environment must not imply container mode")
	}
	if len(c.PeerSeeds) != 1 || c.PeerSeeds[0] != "node-b:9090" || c.HTTPAdvertise != "http://node-a:8080" {
		t.Fatalf("advertise/seed environment not applied: %+v", c)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestJWTConfiguration(t *testing.T) {
	t.Setenv("JWT_KEY_FILE", "/tmp/jwt.key")
	c, err := Parse([]string{}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	if c.JWTKeyFile != "/tmp/jwt.key" {
		t.Fatalf("JWT_KEY_FILE not applied: %q", c.JWTKeyFile)
	}
	// Teaching defaults, matching devtoken.
	if c.JWTIssuer != "cw2-lab" || c.JWTAudience != "cw2-api" {
		t.Fatalf("issuer/audience defaults: %q %q", c.JWTIssuer, c.JWTAudience)
	}
	// Explicit values win over the defaults.
	c2, err := Parse([]string{"-jwt-issuer", "other", "-jwt-audience", "else"}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	if c2.JWTIssuer != "other" || c2.JWTAudience != "else" {
		t.Fatalf("flags did not win: %q %q", c2.JWTIssuer, c2.JWTAudience)
	}
	// Environment beats the default too.
	t.Setenv("JWT_ISSUER", "env-iss")
	t.Setenv("JWT_AUDIENCE", "env-aud")
	c3, err := Parse([]string{}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	if c3.JWTIssuer != "env-iss" || c3.JWTAudience != "env-aud" {
		t.Fatalf("environment did not win: %q %q", c3.JWTIssuer, c3.JWTAudience)
	}
}

func TestPeerSeedsParsing(t *testing.T) {
	t.Setenv("PEER_SEEDS", "node-b:9090, node-c:9090,,")
	c, err := Parse([]string{}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.PeerSeeds) != 2 {
		t.Fatalf("seeds not parsed: %v", c.PeerSeeds)
	}
}

func TestContainerAndLocalListenRules(t *testing.T) {
	// Container mode may bind any interface, including the wildcard and
	// the empty host (":8080" is the workbook's own example).
	base := Config{ID: "n1", Timeout: 2 * time.Second, DataDir: "/data", Container: true, HTTPAdvertise: "http://node-a:8080"}
	for _, addr := range []string{"0.0.0.0:8080", ":8080", "[::]:8080", "127.0.0.1:8081"} {
		c := base
		c.HTTP = addr
		if err := c.Validate(); err != nil {
			t.Errorf("container listen %q rejected: %v", addr, err)
		}
	}
	// Local mode keeps the CW1 loopback policy.
	local := Config{ID: "n1", Timeout: 2 * time.Second}
	local.HTTP = "0.0.0.0:8081"
	if err := local.Validate(); err == nil {
		t.Error("local mode accepted a wildcard listener")
	}
	local.HTTP = ":8081"
	if err := local.Validate(); err == nil {
		t.Error("local mode accepted an empty host")
	}
}

// The workbook asks for missing values to be tested (Task 8.2): container
// mode requires the deployment's identity and storage, and a wildcard
// listen must be advertised.
func TestContainerModeRequiredValues(t *testing.T) {
	full := Config{ID: "n1", Timeout: 2 * time.Second, DataDir: "/data", Container: true, HTTP: "0.0.0.0:8080", HTTPAdvertise: "http://node-a:8080"}
	if err := full.Validate(); err != nil {
		t.Fatalf("complete container config rejected: %v", err)
	}
	cases := []struct {
		name string
		c    Config
	}{
		{"no NODE_ID", Config{Timeout: 2 * time.Second, DataDir: "/data", Container: true, HTTP: "127.0.0.1:8080"}},
		{"no DATA_DIR", Config{ID: "n1", Timeout: 2 * time.Second, Container: true, HTTP: "127.0.0.1:8080"}},
		{"wildcard HTTP without advertise", Config{ID: "n1", Timeout: 2 * time.Second, DataDir: "/data", Container: true, HTTP: "0.0.0.0:8080"}},
		{"empty-host HTTP without advertise", Config{ID: "n1", Timeout: 2 * time.Second, DataDir: "/data", Container: true, HTTP: ":8080"}},
		{"wildcard gRPC without advertise", Config{ID: "n1", Timeout: 2 * time.Second, DataDir: "/data", Container: true, HTTP: "127.0.0.1:8080", GRPC: "0.0.0.0:9090"}},
	}
	for _, tc := range cases {
		if err := tc.c.Validate(); err == nil {
			t.Errorf("%s: accepted", tc.name)
		}
	}
}

// The same requirements through Parse: an environment that turns on
// container mode but leaves identity or storage unset fails at startup,
// before any listener binds.
func TestContainerModeRequiredValuesFromEnvironment(t *testing.T) {
	t.Setenv("HTTP_ADDR", "0.0.0.0:8080")
	t.Setenv("HTTP_ADVERTISE", "http://node-a:8080")
	// No NODE_ID: the default identity is local-only, so this must fail.
	if _, err := Parse([]string{}, os.Stderr); err == nil {
		t.Error("missing NODE_ID in container mode accepted")
	}
	t.Setenv("NODE_ID", "node-a")
	// DATA_DIR still unset: container mode requires a storage root.
	if _, err := Parse([]string{}, os.Stderr); err == nil {
		t.Error("missing DATA_DIR in container mode accepted")
	}
}

func TestAdvertiseAndSeedValidation(t *testing.T) {
	good := []Config{
		{ID: "n1", Timeout: 2 * time.Second, HTTP: "127.0.0.1:8081", DataDir: "/data", Container: true, HTTPAdvertise: "http://node-a:8080", GRPCAdvertise: "node-a:9090", PeerSeeds: []string{"node-b:9090", "node-c:9090"}},
		{ID: "n1", Timeout: 2 * time.Second, HTTP: "127.0.0.1:8081", HTTPAdvertise: "https://node-a:8443"},
		{ID: "n1", Timeout: 2 * time.Second, HTTP: "127.0.0.1:8081", PeerSeeds: []string{"localhost:9090"}},
	}
	for _, c := range good {
		if err := c.Validate(); err != nil {
			t.Errorf("valid advertise config rejected: %v (%+v)", err, c)
		}
	}
	bad := []Config{
		{ID: "n1", Timeout: 2 * time.Second, HTTP: "127.0.0.1:8081", DataDir: "/data", Container: true, HTTPAdvertise: "http://0.0.0.0:8080"},
		{ID: "n1", Timeout: 2 * time.Second, HTTP: "127.0.0.1:8081", HTTPAdvertise: "node-a:8080"},
		{ID: "n1", Timeout: 2 * time.Second, HTTP: "127.0.0.1:8081", HTTPAdvertise: "http://node-a"},
		{ID: "n1", Timeout: 2 * time.Second, HTTP: "127.0.0.1:8081", HTTPAdvertise: "http://node-a:8080/files"},
		{ID: "n1", Timeout: 2 * time.Second, HTTP: "127.0.0.1:8081", HTTPAdvertise: "http://node_a:8080"},
		{ID: "n1", Timeout: 2 * time.Second, HTTP: "127.0.0.1:8081", HTTPAdvertise: "http://-x:8080"},
		{ID: "n1", Timeout: 2 * time.Second, HTTP: "127.0.0.1:8081", HTTPAdvertise: "http://a..b:8080"},
		{ID: "n1", Timeout: 2 * time.Second, HTTP: "127.0.0.1:8081", GRPCAdvertise: "0.0.0.0:9090"},
		{ID: "n1", Timeout: 2 * time.Second, HTTP: "127.0.0.1:8081", GRPCAdvertise: "node-a:0"},
		{ID: "n1", Timeout: 2 * time.Second, HTTP: "127.0.0.1:8081", PeerSeeds: []string{"node-b"}},
		{ID: "n1", Timeout: 2 * time.Second, HTTP: "127.0.0.1:8081", PeerSeeds: []string{"0.0.0.0:9090"}},
		// A host that is not an IP or a DNS name is not a peer address.
		{ID: "n1", Timeout: 2 * time.Second, HTTP: "127.0.0.1:8081", PeerSeeds: []string{"a b:9090"}},
		{ID: "n1", Timeout: 2 * time.Second, HTTP: "127.0.0.1:8081", PeerSeeds: []string{"node_b:9090"}},
	}
	for _, c := range bad {
		if err := c.Validate(); err == nil {
			t.Errorf("invalid advertise config accepted: %+v", c)
		}
	}
}

// PEER_HTTP_ADDR equal to HTTP_ADDR or GRPC_ADDR must fail in Validate,
// not at bind time when the node is half-started.
func TestPeerListenerClashCaughtInValidate(t *testing.T) {
	base := Config{ID: "n1", Timeout: 2 * time.Second, DataDir: "/data",
		Container: true, HTTP: "0.0.0.0:8080", GRPC: "0.0.0.0:9090", HTTPAdvertise: "http://node-a:8080",
		GRPCAdvertise: "node-a:9090"}
	for _, tc := range []struct {
		name string
		addr string
	}{
		{"same as HTTP", "0.0.0.0:8080"},
		{"same as gRPC", "0.0.0.0:9090"},
	} {
		c := base
		c.PeerHTTPAddr = tc.addr
		if err := c.Validate(); err == nil {
			t.Fatalf("%s: PEER_HTTP_ADDR clash was not caught", tc.name)
		}
	}
	// Negative control: the base passes without a peer listener, and a
	// different address passes with one — only the clash fails.
	if err := base.Validate(); err != nil {
		t.Fatalf("base config should pass: %v", err)
	}
	base.PeerHTTPAddr = "0.0.0.0:9444"
	if err := base.Validate(); err != nil {
		t.Fatalf("different peer address should pass: %v", err)
	}
}
