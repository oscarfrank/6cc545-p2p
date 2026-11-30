package app

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	pb "example.edu/6cc545/cw1/api/files/v1"
	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/events"
	"example.edu/6cc545/cw1/internal/httpapi"
	"example.edu/6cc545/cw1/internal/ipc"
	"example.edu/6cc545/cw1/internal/model"
	"example.edu/6cc545/cw1/internal/rpcfiles"
	"example.edu/6cc545/cw1/internal/security"
	"example.edu/6cc545/cw1/internal/state"
	"example.edu/6cc545/cw1/internal/storage"
	"fmt"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

func loadSeed(c *state.Catalog, path string) error {
	if path == "" {
		return nil
	}
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 65537))
	if e != nil {
		return e
	}
	if len(b) > 65536 {
		return errors.New("seed exceeds 64 KiB")
	}
	var data []model.FileMetadata
	if e = json.Unmarshal(b, &data); e != nil {
		return e
	}
	return c.Replace(data)
}
func base(ctx context.Context, c config.Config, mux *http.ServeMux) (*state.Registry, *state.Catalog, *storage.Store, error) {
	reg := state.NewRegistry()
	reg.SetSelf(c.ID)
	cat := state.NewCatalog()
	if e := loadSeed(cat, c.Seed); e != nil {
		return nil, nil, nil, e
	}
	if len(c.PeerSeeds) > 0 {
		// Week 8: bootstrap seeds are addresses to try later (membership
		// gossip is Week 10); they are recorded at startup and validated
		// by the config, never dialled from here.
		log.Printf("node=%s peer seeds: %v", c.ID, c.PeerSeeds)
	}
	mux.HandleFunc("/v1/status", httpapi.StatusResource(state.NewStatus()))
	mux.HandleFunc("/v1/peers", httpapi.Peers(reg))
	mux.HandleFunc("/v1/peers/{id}", httpapi.PeerByID(reg))
	mux.HandleFunc("/v1/files", httpapi.Files(cat))
	// Week 7: one store per node, in its own directory, set from outside by
	// the -data-dir flag or DATA_DIR (Week 8). Empty disables file
	// content and the routes answer 503 rather than writing nowhere.
	var store *storage.Store
	if c.DataDir != "" {
		s, e := storage.New(c.DataDir, httpapi.MaxStoreBytes)
		if e != nil {
			return nil, nil, nil, e
		}
		// The catalogue update runs inside the store's commit critical
		// section (httpapi.CatalogueHook, shared with the tests): this is
		// the integration guide's "update the catalogue only within your
		// successful commit flow", so overlapping uploads of the same name
		// can never leave the catalogue advertising one version while the
		// store serves another.
		s.SetCommitHook(httpapi.CatalogueHook(cat))
		// Week 8: rebuild the index from disk before anything is served,
		// so a restart serves the same files as before and a re-upload of
		// a recovered name answers 200 (replaced) rather than 201. A
		// failure here stops the node rather than serving from a root the
		// store could not read.
		if e := s.Recover(ctx); e != nil {
			return nil, nil, nil, e
		}
		// The catalogue starts empty again after a restart: recovered
		// local files re-enter it here, through the same Set the commit
		// hook uses, so a listed local file is always a stored one. Seed
		// entries are untouched: they are remote metadata by design, kept
		// from the Week 3 behaviour, and a seeded name still answers 404
		// until real bytes are uploaded.
		n := 0
		ms, e := s.Snapshot()
		if e != nil {
			return nil, nil, nil, e
		}
		for _, m := range ms {
			f := model.FileMetadata{Name: m.Name, Size: m.Size, SHA256: m.SHA256, ModifiedUnix: time.Now().Unix()}
			if e := cat.Set(f); e != nil {
				log.Printf("node=%s catalogue skip after recovery name=%q: %v", c.ID, m.Name, e)
				continue
			}
			n++
		}
		store = s
		log.Printf("node=%s storage ready: root=%s recovered=%d files", c.ID, c.DataDir, n)
	} else {
		log.Printf("node=%s storage disabled: no -data-dir", c.ID)
	}

	log.Printf("node=%s state ready: %d files in catalogue, 0 peers", c.ID, len(cat.Snapshot()))
	return reg, cat, store, nil
}

// memberTLSConfig builds the per-member verified client config: the
// endpoint is proven by the dialled name, the member by the certificate's
// SPIFFE ID, checked in VerifyConnection — the dialling rule from the
// membership contract, which transfer.Fetch itself cannot apply.
func memberTLSConfig(c config.Config, host, memberID string) (*tls.Config, error) {
	cfg, err := security.ClientTLS(c.TLSCertFile, c.TLSKeyFile, c.CAFile, host)
	if err != nil {
		return nil, err
	}
	cfg = cfg.Clone()
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		id, ok := security.PeerIDFromCert(cs.PeerCertificates[0])
		if !ok || id != memberID {
			return fmt.Errorf("server identity %q is not member %q", id, memberID)
		}
		return nil
	}
	return cfg, nil
}

// buildValidator reads the JWT signing key for the token gate. The file's
// bytes are used exactly as os.ReadFile returns them — never trimmed —
// because devcert writes 32 raw random bytes and a random byte can be a
// whitespace value; trimming could silently shorten the key so it no longer
// matches devtoken's signatures. Missing or short material stops startup.
func buildValidator(c config.Config) (security.TokenValidator, error) {
	b, err := os.ReadFile(c.JWTKeyFile)
	if err != nil {
		return security.TokenValidator{}, fmt.Errorf("jwt key file: %w", err)
	}
	if len(b) < 32 {
		return security.TokenValidator{}, fmt.Errorf("jwt key file: at least 32 key bytes required, got %d", len(b))
	}
	return security.TokenValidator{Key: b, Issuer: c.JWTIssuer, Audience: c.JWTAudience}, nil
}

// methodRole maps the request's method to the role the threat-model table
// requires: every read in the table is a GET, every write a POST or PUT.
// Any other method needs writer, the stronger permission, so nothing is
// granted by default.
func methodRole(method string) string {
	if method == http.MethodGet || method == http.MethodHead {
		return "reader"
	}
	return "writer"
}

// tokenGate wraps the whole mux, including the catch-all 404 handler, so
// an unauthenticated client cannot even discover which routes exist: it gets
// 401 for everything except health. Health stays open — liveness is the
// deliberate narrow exception in the threat model. The gate sits inside the
// readiness gate, so a starting node answers 503 before it checks tokens.
func tokenGate(node string, v security.TokenValidator, next http.Handler) http.Handler {
	// Built once here, so an unsupported role would panic at startup —
	// during wiring — rather than on the first request.
	reader := authRejectLog(node, security.Require(v, "reader", next))
	writer := authRejectLog(node, security.Require(v, "writer", next))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" {
			next.ServeHTTP(w, r)
			return
		}
		if methodRole(r.Method) == "reader" {
			reader.ServeHTTP(w, r)
			return
		}
		writer.ServeHTTP(w, r)
	})
}

// statusRecorder remembers the status the wrapped handler wrote.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// authRejectLog logs a rejected request with the workbook's fields — node,
// operation and a reason category — and nothing else: never the bearer
// token, the library's error text or the request body. The categories are
// missing (no Authorization header), malformed (more than one header, or
// not one well-formed Bearer header), invalid (present and well-formed but
// not accepted) and forbidden (valid credential, insufficient role). Any
// 401/403 the wrapped chain writes is logged, including one produced by a
// protected handler itself (the only case today is /v1/peer/events
// answering 403 when a key is set without SECURITY_MODE); that is still an
// authentication-shaped rejection, so the line is honest.
func authRejectLog(node string, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w}
		h.ServeHTTP(rec, r)
		if rec.status != http.StatusUnauthorized && rec.status != http.StatusForbidden {
			return
		}
		reason := "invalid"
		switch {
		case rec.status == http.StatusForbidden:
			reason = "forbidden"
		case len(r.Header.Values("Authorization")) == 0:
			reason = "missing"
		default:
			h0 := r.Header.Get("Authorization")
			const prefix = "Bearer "
			if len(r.Header.Values("Authorization")) > 1 || !strings.HasPrefix(h0, prefix) || len(h0) == len(prefix) {
				reason = "malformed"
			}
		}
		// EscapedPath: a decoded %0A in the request path must not become a
		// real newline in the log, where it could forge a line.
		log.Printf("node=%s auth reject op=%s %s reason=%s", node, r.Method, r.URL.EscapedPath(), reason)
	})
}

// Socket setup/ownership is supplied; core protocol functions are student work.
func wireIPC(ctx context.Context, c config.Config, mux *http.ServeMux) (func(), error) {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	var closers []io.Closer
	inbox := state.NewInbox()
	mux.HandleFunc("/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			httpapi.ErrorJSON(w, 405, "method_not_allowed")
			return
		}
		httpapi.WriteJSON(w, 200, inbox.Snapshot())
	})
	cleanup := func() {
		cancel()
		for _, x := range closers {
			_ = x.Close()
		}
		wg.Wait()
	}
	if c.TCP != "" {
		ln, e := net.Listen("tcp", c.TCP)
		if e != nil {
			cleanup()
			return nil, e
		}
		closers = append(closers, ln)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if e := ipc.ServeTCP(ctx, ln, c.ID, c.Timeout, inbox.Record); e != nil && ctx.Err() == nil {
				log.Printf("TCP service stopped: %v", e)
			}
		}()
	}
	if c.UDP != "" {
		a, e := net.ResolveUDPAddr("udp", c.UDP)
		if e != nil {
			cleanup()
			return nil, e
		}
		s, e := net.ListenUDP("udp", a)
		if e != nil {
			cleanup()
			return nil, e
		}
		closers = append(closers, s)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if e := ipc.ServeUDP(ctx, s, c.ID, c.Timeout, inbox.Record); e != nil && ctx.Err() == nil {
				log.Printf("UDP service stopped: %v", e)
			}
		}()
	}
	return cleanup, nil
}

func CheckStage(c config.Config) error { return nil }
func Wire(ctx context.Context, c config.Config, mux *http.ServeMux) (func(), error) {
	bus, counts, fileAdded, syncedPub, stopEvents, e := wireEvents(c, mux)
	if e != nil {
		return nil, e
	}
	reg, cat, store, e := base(ctx, c, mux)
	if e != nil {
		stopEvents()
		return nil, e
	}
	// Week 10: the versioned commit path and the sync workers exist only
	// in secure mode, where the peer channel (9444) does. The content
	// route uses the same versioning commit path as the sync worker, so
	// local writes and synced commits serialise per name.
	var sw *syncWorker
	var vstore *versionStore
	var vlocks *nameLocks
	// Week 9 secure mode: the mandatory-mTLS peer HTTPS listener (9444 in
	// the deployment) exists before the routes are registered on it. Peer
	// events move there, so no plaintext or token-only peer route remains
	// on the client API.
	secure := c.SecurityMode == "required"
	var peerMux *http.ServeMux
	var stopPeer func()
	if secure {
		peerSrvTLS, e := security.ServerTLS(c.TLSCertFile, c.TLSKeyFile, c.CAFile, true)
		if e != nil {
			stopEvents()
			return nil, e
		}
		pln, e := net.Listen("tcp", c.PeerHTTPAddr)
		if e != nil {
			stopEvents()
			return nil, e
		}
		// mTLS from the first byte: the listener itself is wrapped, the
		// same way as the client API in Run — no plaintext path exists.
		pln = tls.NewListener(pln, peerSrvTLS)
		peerMux = http.NewServeMux()
		psrv := &http.Server{Handler: peerMux, ReadHeaderTimeout: c.Timeout, ReadTimeout: 2 * c.Timeout, WriteTimeout: 2 * c.Timeout, IdleTimeout: 30 * time.Second}
		pdone := make(chan error, 1)
		go func() { pdone <- psrv.Serve(pln) }()
		stopPeer = func() {
			_ = psrv.Close()
			<-pdone
		}
		log.Printf("node=%s peer https=%s mTLS required", c.ID, pln.Addr())

		// Week 10: the gossip adapter on 9444. The incarnation counter
		// is durably advanced BEFORE the first announcement, and the
		// store fails closed; watermarks restore before network traffic.
		// Membership state lives in its own dot-directory: Recover
		// skips it, and no stored file name can collide with it.
		if e := os.MkdirAll(membershipStateDir(c.DataDir), 0o700); e != nil {
			stopPeer()
			stopEvents()
			return nil, e
		}
		inc, e := newIncarnationStore(c.DataDir).next()
		if e != nil {
			stopPeer()
			stopEvents()
			return nil, e
		}
		g, e := newGossip(c, inc, func(host string) (*tls.Config, error) {
			return security.ClientTLS(c.TLSCertFile, c.TLSKeyFile, c.CAFile, host)
		}, membershipStateDir(c.DataDir))
		if e != nil {
			stopPeer()
			stopEvents()
			return nil, e
		}
		if e := g.restoreWatermarks(); e != nil {
			stopPeer()
			stopEvents()
			return nil, e
		}
		peerMux.HandleFunc(announcePath, g.handleAnnounce)
		mux.HandleFunc("/v1/membership", g.handleView)
		gctx, gcancel := context.WithCancel(ctx)
		gdone := make(chan struct{})
		go func() {
			defer close(gdone)
			g.run(gctx)
		}()
		stopGossip := func() {
			gcancel()
			<-gdone
		}
		oldStopPeer := stopPeer
		stopPeer = func() {
			stopGossip()
			oldStopPeer()
		}
		log.Printf("node=%s gossip incarnation=%d advertise=%s heartbeat=%s ttl=%s", c.ID, inc, c.PeerHTTPAdvert, gossipHeartbeat, gossipTTL)

		if store != nil {
			// Week 10: the durable per-name (Version, WriterID) store,
			// restored before traffic. It lives in the .sync
			// dot-directory: Recover skips it, and no stored file name
			// can collide with it. Anything invalid fails closed.
			vstore = newVersionStore(c.DataDir)
			if e := vstore.load(); e != nil {
				stopPeer()
				stopEvents()
				return nil, e
			}
			vlocks = newNameLocks()
			sw = newSyncWorker(c, g, store, vstore, vlocks, reg, func(host, memberID string) (*tls.Config, error) {
				return memberTLSConfig(c, host, memberID)
			})
			peerMux.HandleFunc("/v1/peer/catalogue", sw.handlePeerCatalogue)
			peerMux.HandleFunc("/v1/peer/files/", sw.handlePeerFile)
			// The completion event: local only, its own kind, so it
			// cannot bounce between nodes.
			sw.onSynced = syncedPub
			// An inbound peer event wakes the loop: a peer's new file is
			// fetched without waiting for the ticker.
			peerSub, e := bus.Subscribe(events.KindPeerFileAdded)
			if e != nil {
				stopPeer()
				stopEvents()
				return nil, e
			}
			sw.peerSynced = peerSub.C
			// Repair drift between the store's bytes and the version
			// records before network traffic.
			sw.reconcile()
			sctx, scancel := context.WithCancel(ctx)
			sdone := make(chan struct{})
			go func() {
				defer close(sdone)
				sw.run(sctx)
			}()
			stopSync := func() {
				scancel()
				<-sdone
			}
			oldStopPeer2 := stopPeer
			stopPeer = func() {
				stopSync()
				oldStopPeer2()
			}
			log.Printf("node=%s sync workers: interval=%s inflight=%d", c.ID, syncInterval, syncMaxInflight)
		} else {
			log.Printf("node=%s sync disabled: no -data-dir", c.ID)
		}
	}
	// The content route's commit path: versioned in secure mode with a
	// store, the Week 7 store otherwise. The added hook wakes the sync
	// loop, so a local write triggers a round without waiting for the
	// ticker.
	var contentStore httpapi.ContentStore = store
	added := fileAdded
	if sw != nil {
		vs := &versionedStore{Store: store, versions: vstore, locks: vlocks, self: c.ID}
		contentStore = vs
		old := added
		added = func(m model.FileMetadata) {
			old(m)
			sw.wake()
		}
	}
	mux.HandleFunc("/v1/files/{name}", httpapi.FileContent(cat, contentStore, added))
	stopForward, e := wireForwarding(ctx, c, mux, peerMux, bus, reg, counts)
	if e != nil {
		if stopPeer != nil {
			stopPeer()
		}
		stopEvents()
		return nil, e
	}
	// Forwarding stops before the bus closes; the peer listener stops with
	// it, so nothing accepts peer events once the forwarder is gone.
	stopAll := func() {
		if stopPeer != nil {
			stopPeer()
		}
		stopForward()
		stopEvents()
	}
	stopIPC, e := wireIPC(ctx, c, mux)
	if e != nil {
		stopAll()
		return nil, e
	}
	// Secure mode: the remote-files handler gets the mTLS factory and
	// forwards the caller's own token with every RPC.
	var peerTLS httpapi.PeerTLSFactory
	if secure {
		peerTLS = func(host string) (*tls.Config, error) {
			return security.ClientTLS(c.TLSCertFile, c.TLSKeyFile, c.CAFile, host)
		}
	}
	mux.HandleFunc("/v1/remote-files", httpapi.RemoteFiles(reg, c.ID, c.Timeout, peerTLS))
	if c.GRPC == "" {
		return func() { stopIPC(); stopAll() }, nil
	}
	ln, e := net.Listen("tcp", c.GRPC)
	if e != nil {
		stopIPC()
		stopAll()
		return nil, e
	}
	opts := []grpc.ServerOption{grpc.MaxRecvMsgSize(4096), grpc.MaxSendMsgSize(65536), grpc.UnaryInterceptor(rpcfiles.LogCalls(c.ID))}
	if secure {
		// The gRPC service is mTLS: verified peer certificates only.
		mtls, e := security.ServerTLS(c.TLSCertFile, c.TLSKeyFile, c.CAFile, true)
		if e != nil {
			stopIPC()
			stopAll()
			return nil, e
		}
		opts = append(opts, grpc.Creds(credentials.NewTLS(mtls)))
	}
	// The token validator the service checks per call: built whenever the
	// key file is present, secure mode or not.
	var validator *security.TokenValidator
	if c.JWTKeyFile != "" {
		v, e := buildValidator(c)
		if e != nil {
			stopIPC()
			stopAll()
			return nil, e
		}
		validator = &v
	}
	var versions func(name string) (uint64, string, bool)
	if vstore != nil {
		versions = func(name string) (uint64, string, bool) {
			r, ok := vstore.get(name)
			return r.Version, r.WriterID, ok
		}
	}
	s := grpc.NewServer(opts...)
	pb.RegisterFileServiceServer(s, &rpcfiles.Service{NodeID: c.ID, Catalog: cat, Validator: validator, Versions: versions})
	done := make(chan struct{})
	go func() {
		defer close(done)
		if e := s.Serve(ln); e != nil && ctx.Err() == nil {
			log.Printf("gRPC stopped: %v", e)
		}
	}()
	return func() {
		stopped := make(chan struct{})
		go func() { s.GracefulStop(); close(stopped) }()
		select {
		case <-stopped:
		case <-time.After(c.Timeout):
			s.Stop()
			<-stopped
		}
		_ = ln.Close()
		<-done
		stopIPC()
		stopAll()
	}, nil
}
