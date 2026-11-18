package config

import (
	"flag"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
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
}

// Parse is provided infrastructure; students implement Validate.
func Parse(args []string, out io.Writer) (Config, error) {
	var c Config
	f := flag.NewFlagSet("node", flag.ContinueOnError)
	f.SetOutput(out)
	f.StringVar(&c.ID, "id", "node-a", "unique local node ID")
	f.StringVar(&c.HTTP, "http", "127.0.0.1:8081", "HTTP listen address")
	f.StringVar(&c.TCP, "tcp", "", "Week 4: TCP address; empty disables")
	f.StringVar(&c.UDP, "udp", "", "Week 4: UDP address; empty disables")
	f.StringVar(&c.GRPC, "grpc", "", "Week 5: gRPC address; empty disables")
	f.StringVar(&c.Seed, "seed", "", "Week 3: synthetic metadata JSON file")
	f.StringVar(&c.DataDir, "data-dir", "", "Week 7: local storage directory; empty disables file content")
	f.DurationVar(&c.Timeout, "timeout", 2*time.Second, "network operation timeout")
	if err := f.Parse(args); err != nil {
		return c, err
	}
	if len(f.Args()) != 0 {
		return c, fmt.Errorf("unexpected arguments: %v", f.Args())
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

const maxTimeout = 30 * time.Second

// Validate checks syntax only — it does not bind any ports.
func (c Config) Validate() error {
	if !ValidID(c.ID) {
		return fmt.Errorf("invalid -id %q: use 1-32 letters, digits, '-' or '_'", c.ID)
	}
	if !ValidAddress(c.HTTP) {
		return fmt.Errorf("invalid -http %q: use a loopback host:port, e.g. 127.0.0.1:8081", c.HTTP)
	}
	if c.Timeout <= 0 || c.Timeout > maxTimeout {
		return fmt.Errorf("invalid -timeout %s: must be above 0 and at most %s", c.Timeout, maxTimeout)
	}
	// Later-stage addresses are optional: empty, or a valid loopback address.
	for _, o := range []struct{ flag, addr string }{{"tcp", c.TCP}, {"udp", c.UDP}, {"grpc", c.GRPC}} {
		if o.addr != "" && !ValidAddress(o.addr) {
			return fmt.Errorf("invalid -%s %q: leave empty or use a loopback host:port", o.flag, o.addr)
		}
	}
	// HTTP, TCP and gRPC all bind TCP ports; they must differ. UDP is separate.
	seen := map[string]string{c.HTTP: "http"}
	for _, o := range []struct{ flag, addr string }{{"tcp", c.TCP}, {"grpc", c.GRPC}} {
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
