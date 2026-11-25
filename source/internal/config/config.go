package config

import (
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Config is process-local. Ports must differ between simultaneously running nodes.
type Config struct {
	ID      string
	HTTP    string
	TCP     string
	UDP     string
	GRPC    string
	Seed    string
	DataDir string
	Timeout time.Duration

	// Week 8: deployment configuration. Advertised addresses are what
	// other nodes dial, so they must name this node and never use the
	// unspecified address (0.0.0.0 or [::] names no host). Seeds are
	// bootstrap peer gRPC addresses; lab DNS names are permitted.
	HTTPAdvertise string // e.g. http://node-a:8080
	GRPCAdvertise string // e.g. node-a:9090
	PeerSeeds     []string

	// Container is true when a listen address or DATA_DIR came from the
	// environment. Local mode keeps the CW1 loopback policy; container
	// mode may bind non-loopback listeners (HTTP_ADDR=0.0.0.0:8080 is
	// normal there) but never widens the advertise rules.
	Container bool

	// Week 9: token authentication. A non-empty JWTKeyFile turns the
	// token gate on for every route except health; the key file's bytes
	// are used exactly as read, never trimmed. Issuer and audience have
	// the teaching defaults from devtoken.
	JWTKeyFile  string
	JWTIssuer   string
	JWTAudience string

	// Week 9: secure operation. SECURITY_MODE=required turns the client
	// API into HTTPS, the gRPC service into mTLS and starts the
	// mandatory-mTLS peer HTTPS listener. All material must be present,
	// or startup fails — a secure node never runs unprotected.
	SecurityMode   string
	TLSCertFile    string
	TLSKeyFile     string
	CAFile         string
	PeerHTTPAddr   string // the 9444 peer listener, host:port
	PeerHTTPAdvert string // e.g. https://node-a:9444

	// Week 10: the closed roster of enrolled peer identities. Membership
	// accepts announcements only from these IDs, and the node's own ID
	// must be among them. The default is the teaching set the CA signs.
	PeerRoster []string
}

// Parse is provided infrastructure; students implement Validate.
// Precedence: an explicit CLI flag beats the environment, which beats the
// documented local default. Flags stay loopback-oriented for local use;
// the environment carries the deployment values.
func Parse(args []string, out io.Writer) (Config, error) {
	var c Config
	var seeds, roster string
	f := flag.NewFlagSet("node", flag.ContinueOnError)
	f.SetOutput(out)
	f.StringVar(&c.ID, "id", "", "unique local node ID")
	f.StringVar(&c.HTTP, "http", "", "HTTP listen address")
	f.StringVar(&c.TCP, "tcp", "", "Week 4: TCP address; empty disables")
	f.StringVar(&c.UDP, "udp", "", "Week 4: UDP address; empty disables")
	f.StringVar(&c.GRPC, "grpc", "", "Week 5: gRPC address; empty disables")
	f.StringVar(&c.Seed, "seed", "", "Week 3: synthetic metadata JSON file")
	f.StringVar(&c.DataDir, "data-dir", "", "Week 7: local storage directory; empty disables file content")
	f.DurationVar(&c.Timeout, "timeout", 2*time.Second, "network operation timeout")
	f.StringVar(&c.HTTPAdvertise, "http-advertise", "", "Week 8: advertised HTTP origin peers dial, e.g. http://node-a:8080")
	f.StringVar(&c.GRPCAdvertise, "grpc-advertise", "", "Week 8: advertised gRPC address peers dial, e.g. node-a:9090")
	f.StringVar(&seeds, "peer-seeds", "", "Week 8: comma-separated bootstrap peer gRPC addresses")
	f.StringVar(&c.JWTKeyFile, "jwt-key-file", "", "Week 9: JWT signing key file; empty disables token authentication")
	f.StringVar(&c.JWTIssuer, "jwt-issuer", "", "Week 9: expected token issuer (default cw2-lab)")
	f.StringVar(&c.JWTAudience, "jwt-audience", "", "Week 9: expected token audience (default cw2-api)")
	f.StringVar(&c.SecurityMode, "security-mode", "", "Week 9: empty, or required for TLS, mTLS and the peer listener")
	f.StringVar(&c.TLSCertFile, "tls-cert-file", "", "Week 9: node certificate file (secure mode)")
	f.StringVar(&c.TLSKeyFile, "tls-key-file", "", "Week 9: node key file (secure mode)")
	f.StringVar(&c.CAFile, "ca-file", "", "Week 9: trusted CA file (secure mode)")
	f.StringVar(&c.PeerHTTPAddr, "peer-http-addr", "", "Week 9: mandatory-mTLS peer HTTPS listener, e.g. 0.0.0.0:9444")
	f.StringVar(&c.PeerHTTPAdvert, "peer-http-advertise", "", "Week 9: advertised peer HTTPS origin, e.g. https://node-a:9444")
	f.StringVar(&roster, "peer-roster", "", "Week 10: comma-separated enrolled peer IDs (default node-a,node-b,node-c)")
	if err := f.Parse(args); err != nil {
		return c, err
	}
	if len(f.Args()) != 0 {
		return c, fmt.Errorf("unexpected arguments: %v", f.Args())
	}
	// Which flags were given explicitly: a flag set to its empty value
	// means "disabled on purpose" and must not fall through to the
	// environment.
	explicit := map[string]bool{}
	f.Visit(func(fl *flag.Flag) { explicit[fl.Name] = true })

	// Environment, only where the flag was not given. A listen address or
	// storage path from the environment means container deployment.
	apply := func(dst *string, flagName, envName string) {
		if *dst != "" || explicit[flagName] {
			return
		}
		if v := os.Getenv(envName); v != "" {
			*dst = v
			c.Container = true
		}
	}
	// NODE_ID and the advertise fields do not by themselves widen the
	// listen policy, so they are applied without flipping Container.
	if c.ID == "" && !explicit["id"] {
		c.ID = os.Getenv("NODE_ID")
	}
	apply(&c.HTTP, "http", "HTTP_ADDR")
	apply(&c.GRPC, "grpc", "GRPC_ADDR")
	apply(&c.DataDir, "data-dir", "DATA_DIR")
	if c.HTTPAdvertise == "" && !explicit["http-advertise"] {
		c.HTTPAdvertise = os.Getenv("HTTP_ADVERTISE")
	}
	if c.GRPCAdvertise == "" && !explicit["grpc-advertise"] {
		c.GRPCAdvertise = os.Getenv("GRPC_ADVERTISE")
	}
	if seeds == "" && !explicit["peer-seeds"] {
		seeds = os.Getenv("PEER_SEEDS")
	}
	applyOpt := func(dst *string, flagName, envName string) {
		if *dst == "" && !explicit[flagName] {
			*dst = os.Getenv(envName)
		}
	}
	applyOpt(&c.JWTKeyFile, "jwt-key-file", "JWT_KEY_FILE")
	applyOpt(&c.JWTIssuer, "jwt-issuer", "JWT_ISSUER")
	applyOpt(&c.JWTAudience, "jwt-audience", "JWT_AUDIENCE")
	applyOpt(&c.SecurityMode, "security-mode", "SECURITY_MODE")
	applyOpt(&c.TLSCertFile, "tls-cert-file", "TLS_CERT_FILE")
	applyOpt(&c.TLSKeyFile, "tls-key-file", "TLS_KEY_FILE")
	applyOpt(&c.CAFile, "ca-file", "CA_FILE")
	apply(&c.PeerHTTPAddr, "peer-http-addr", "PEER_HTTP_ADDR")
	applyOpt(&c.PeerHTTPAdvert, "peer-http-advertise", "PEER_HTTP_ADVERTISE")
	if roster == "" && !explicit["peer-roster"] {
		roster = os.Getenv("PEER_ROSTER")
	}
	if roster != "" {
		for _, s := range strings.Split(roster, ",") {
			if s = strings.TrimSpace(s); s != "" {
				c.PeerRoster = append(c.PeerRoster, s)
			}
		}
	}
	for _, s := range strings.Split(seeds, ",") {
		if s = strings.TrimSpace(s); s != "" {
			c.PeerSeeds = append(c.PeerSeeds, s)
		}
	}

	// Teaching defaults for issuer and audience, matching devtoken; the
	// key file has no default — an unset key file means authentication is
	// off, which must be a deliberate choice.
	if c.JWTIssuer == "" {
		c.JWTIssuer = "cw2-lab"
	}
	if c.JWTAudience == "" {
		c.JWTAudience = "cw2-api"
	}
	// The teaching roster default: the three identities devcert signs.
	if len(c.PeerRoster) == 0 {
		c.PeerRoster = []string{"node-a", "node-b", "node-c"}
	}
	// Documented local defaults, used only where neither flag nor
	// environment supplied a value. Container mode has no default
	// identity: without NODE_ID every node would answer as node-a.
	if !c.Container && c.ID == "" {
		c.ID = "node-a"
	}
	if c.HTTP == "" {
		c.HTTP = "127.0.0.1:8081"
	}
	return c, c.Validate()
}

// ValidID and ValidAddress are small supplied helpers, also reused by later models.
var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

func ValidID(s string) bool { return idPattern.MatchString(s) }
func ValidAddress(s string) bool {
	h, p, e := net.SplitHostPort(s)
	if e != nil || h == "" {
		return false
	}
	n, e := strconv.Atoi(p)
	if e != nil || n < 1 || n > 65535 {
		return false
	}
	return h == "localhost" || (net.ParseIP(h) != nil && net.ParseIP(h).IsLoopback())
}

// ValidPeerAddress accepts a host:port where the host is a well-formed IP
// or DNS name and is never the unspecified address — an advertised address
// or seed is what another node dials, and 0.0.0.0 names no host. This is
// a syntactic check, not proof the host is routable.
func ValidPeerAddress(s string) bool {
	h, p, e := net.SplitHostPort(s)
	if e != nil || h == "" {
		return false
	}
	n, e := strconv.Atoi(p)
	if e != nil || n < 1 || n > 65535 {
		return false
	}
	if ip := net.ParseIP(h); ip != nil {
		return !ip.IsUnspecified()
	}
	return isDNSName(h)
}

// isDNSName checks RFC-1035 shape: dot-separated labels of letters, digits
// and inner hyphens. It accepts short lab names like "node-a".
func isDNSName(h string) bool {
	if len(h) == 0 || len(h) > 253 {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if len(label) < 1 || len(label) > 63 {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
			if !alnum && !(c == '-' && i > 0 && i < len(label)-1) {
				return false
			}
		}
	}
	return true
}

// isWildcardHost reports a listen host that binds every interface: an empty
// host, 0.0.0.0 or [::].
func isWildcardHost(h string) bool {
	if h == "" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsUnspecified()
	}
	return false
}

// validAdvertiseURL accepts a plain origin URL (scheme, well-formed host,
// explicit port, nothing else) for an advertised HTTP address. The host
// follows the same rule as ValidPeerAddress: an IP that is not the
// unspecified address, or a DNS name.
func validAdvertiseURL(s string) bool {
	u, e := url.Parse(s)
	if e != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	return validOrigin(u)
}

// ValidPeerOrigin reports whether s is a peer HTTPS origin: scheme https,
// host and port present (the port is required), the host a routable IP or
// DNS name — never the unspecified address — and no path, query, fragment
// or userinfo. This is the rule membership announcements (Week 10) and
// peer origins share; announcement addresses are https only because the
// peer listener is mTLS-only.
func ValidPeerOrigin(s string) bool {
	u, e := url.Parse(s)
	if e != nil || u.Scheme != "https" {
		return false
	}
	return validOrigin(u)
}

func validOrigin(u *url.URL) bool {
	h, port := u.Hostname(), u.Port()
	if h == "" || port == "" {
		return false
	}
	if u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return false
	}
	if ip := net.ParseIP(h); ip != nil {
		if ip.IsUnspecified() {
			return false
		}
	} else if !isDNSName(h) {
		return false
	}
	n, e := strconv.Atoi(port)
	return e == nil && n >= 1 && n <= 65535
}

const maxTimeout = 30 * time.Second

// Validate checks syntax only — it does not bind any ports.
func (c Config) Validate() error {
	// Container requirements come first: a missing NODE_ID gets the
	// clearer container-mode message rather than invalid -id "".
	if c.Container && c.ID == "" {
		return fmt.Errorf("container mode requires NODE_ID (-id): without it every node shares one identity")
	}
	if !ValidID(c.ID) {
		return fmt.Errorf("invalid -id %q: use 1-32 letters, digits, '-' or '_'", c.ID)
	}
	if c.Timeout <= 0 || c.Timeout > maxTimeout {
		return fmt.Errorf("invalid -timeout %s: must be above 0 and at most %s", c.Timeout, maxTimeout)
	}
	// Listen policy: local mode keeps the CW1 loopback rule; container
	// mode (a listen address or DATA_DIR from the environment) may bind
	// any interface, 0.0.0.0 included.
	listen := func(flagName, addr string) error {
		if addr == "" {
			return nil
		}
		if c.Container {
			// Container mode may bind every interface: an empty host
			// (":8080", the workbook's own example) or 0.0.0.0 listens
			// on all of them, which is what the Compose network needs.
			_, p, e := net.SplitHostPort(addr)
			if e != nil {
				return fmt.Errorf("invalid -%s %q: use [host]:port; an empty host means all interfaces", flagName, addr)
			}
			if n, e := strconv.Atoi(p); e != nil || n < 1 || n > 65535 {
				return fmt.Errorf("invalid -%s %q: use a port between 1 and 65535", flagName, addr)
			}
			return nil
		}
		if !ValidAddress(addr) {
			return fmt.Errorf("invalid -%s %q: use a loopback host:port, e.g. 127.0.0.1:8081, or set the environment for container mode", flagName, addr)
		}
		return nil
	}
	for _, o := range []struct{ flag, addr string }{{"http", c.HTTP}, {"tcp", c.TCP}, {"udp", c.UDP}, {"grpc", c.GRPC}, {"peer-http", c.PeerHTTPAddr}} {
		if err := listen(o.flag, o.addr); err != nil {
			return err
		}
	}
	// Container mode carries the deployment's storage: the local default
	// (storage off) would silently give every container no files.
	if c.Container && c.DataDir == "" {
		return fmt.Errorf("container mode requires DATA_DIR (-data-dir): the deployment must own a storage root")
	}
	// A wildcard listen is only useful if peers are told where to dial:
	// an all-interfaces bind with no advertised address names no host.
	if c.Container {
		if h, _, e := net.SplitHostPort(c.HTTP); e == nil && isWildcardHost(h) && c.HTTPAdvertise == "" {
			return fmt.Errorf("container mode requires HTTP_ADVERTISE (-http-advertise) when HTTP_ADDR listens on all interfaces")
		}
		if h, _, e := net.SplitHostPort(c.GRPC); e == nil && isWildcardHost(h) && c.GRPCAdvertise == "" {
			return fmt.Errorf("container mode requires GRPC_ADVERTISE (-grpc-advertise) when GRPC_ADDR listens on all interfaces")
		}
	}
	// Advertised addresses and seeds are what other nodes dial: a
	// well-formed host is required and the unspecified address is never
	// acceptable.
	if c.HTTPAdvertise != "" && !validAdvertiseURL(c.HTTPAdvertise) {
		return fmt.Errorf("invalid -http-advertise %q: use a plain origin URL, e.g. http://node-a:8080, never 0.0.0.0", c.HTTPAdvertise)
	}
	if c.GRPCAdvertise != "" && !ValidPeerAddress(c.GRPCAdvertise) {
		return fmt.Errorf("invalid -grpc-advertise %q: use a well-formed host:port, e.g. node-a:9090, never 0.0.0.0", c.GRPCAdvertise)
	}
	for _, s := range c.PeerSeeds {
		// Week 8 seeds are gRPC host:port; Week 9 secure seeds are the
		// peers' 9444 HTTPS origins. Both forms validate; the consumer
		// tells them apart.
		if !ValidPeerAddress(s) && !validAdvertiseURL(s) {
			return fmt.Errorf("invalid peer seed %q: use host:port (gRPC) or an https origin (peer), e.g. node-b:9090 or https://node-b:9444", s)
		}
	}
	// Secure mode: everything the deployment must supply, or nothing runs.
	// An empty JWT_KEY_FILE under SECURITY_MODE=required is the fail-closed
	// case: a secure node must not start unauthenticated.
	if c.SecurityMode != "" && c.SecurityMode != "required" {
		return fmt.Errorf("invalid SECURITY_MODE %q: leave empty or set required", c.SecurityMode)
	}
	if c.SecurityMode == "required" {
		for _, missing := range []struct{ env, val string }{
			{"JWT_KEY_FILE", c.JWTKeyFile},
			{"TLS_CERT_FILE", c.TLSCertFile},
			{"TLS_KEY_FILE", c.TLSKeyFile},
			{"CA_FILE", c.CAFile},
			{"PEER_HTTP_ADDR", c.PeerHTTPAddr},
			{"PEER_HTTP_ADVERTISE", c.PeerHTTPAdvert},
		} {
			if missing.val == "" {
				return fmt.Errorf("SECURITY_MODE=required needs %s: a secure node must not start unprotected", missing.env)
			}
		}
	}
	// Week 10: the roster is the closed group, enforced where gossip runs.
	// Every ID on it must be a valid node ID, the roster is bounded like
	// the membership table, and the node's own identity must be enrolled —
	// a node that cannot announce itself has nothing to say. Local
	// teaching mode keeps the CW1 regression scope: no roster check.
	if c.SecurityMode == "required" {
		if len(c.PeerRoster) > 128 {
			return fmt.Errorf("invalid -peer-roster: at most 128 identities")
		}
		enrolled := map[string]bool{}
		for _, id := range c.PeerRoster {
			if !ValidID(id) {
				return fmt.Errorf("invalid -peer-roster entry %q: node IDs are 1-32 letters, digits, '-' or '_'", id)
			}
			enrolled[id] = true
		}
		if !enrolled[c.ID] {
			return fmt.Errorf("invalid -peer-roster: this node's ID %q is not enrolled", c.ID)
		}
	}
	// The peer advertise origin is what other nodes dial: HTTPS only, a
	// routable host, never the unspecified address.
	if c.PeerHTTPAdvert != "" {
		if u, e := url.Parse(c.PeerHTTPAdvert); e != nil || u.Scheme != "https" || !validAdvertiseURL(c.PeerHTTPAdvert) {
			return fmt.Errorf("invalid -peer-http-advertise %q: use a plain https origin, e.g. https://node-a:9444", c.PeerHTTPAdvert)
		}
	}
	// Token material shape: the key file itself is read at startup, where a
	// missing or short key stops the node; here only the pairing is
	// checked. Parse fills the teaching defaults first, so this guards
	// configs built directly rather than through Parse.
	if c.JWTKeyFile != "" && (c.JWTIssuer == "" || c.JWTAudience == "") {
		return fmt.Errorf("invalid token configuration: JWT_ISSUER and JWT_AUDIENCE are required when JWT_KEY_FILE is set")
	}
	// HTTP, TCP, gRPC and the peer listener all bind TCP ports; they must
	// differ, or the clash only shows up at bind time. UDP is separate.
	seen := map[string]string{c.HTTP: "http"}
	for _, o := range []struct{ flag, addr string }{{"tcp", c.TCP}, {"grpc", c.GRPC}, {"peer-http", c.PeerHTTPAddr}} {
		if o.addr == "" {
			continue
		}
		if other, dup := seen[o.addr]; dup {
			return fmt.Errorf("invalid -%s %q: same address as -%s", o.flag, o.addr, other)
		}
		seen[o.addr] = o.flag
	}
	return nil
}
