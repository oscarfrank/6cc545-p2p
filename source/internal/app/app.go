package app

import (
	"context"
	"crypto/tls"
	"errors"
	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/httpapi"
	"example.edu/6cc545/cw1/internal/security"
	"fmt"
	"log"
	"net"
	"net/http"
	"sync/atomic"
	"time"
)

// Run is a supplied lifecycle example. Explain its ownership and cleanup decisions.
func Run(ctx context.Context, c config.Config) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if err := CheckStage(c); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Bind HTTP before Wire starts the socket and gRPC servers, so a busy
	// HTTP port (the usual startup failure) stops the node before anything
	// else answers. A later bind failure inside Wire is cleaned up by Wire.
	ln, err := net.Listen("tcp", c.HTTP)
	if err != nil {
		return fmt.Errorf("listen HTTP %s: %w", c.HTTP, err)
	}
	defer ln.Close()
	// Week 9 secure mode: the client API is HTTPS. The plain listener is
	// wrapped in TLS before Serve, so there is no plaintext path to fall
	// back to — a port number alone never enabled TLS.
	secure := c.SecurityMode == "required"
	if secure {
		tlsCfg, err := security.ServerTLS(c.TLSCertFile, c.TLSKeyFile, c.CAFile, false)
		if err != nil {
			return fmt.Errorf("client API TLS: %w", err)
		}
		ln = tls.NewListener(ln, tlsCfg)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { httpapi.ErrorJSON(w, 404, "not_found") })
	mux.HandleFunc("/healthz", httpapi.Health(c.ID))
	// Week 8: readiness is separate from liveness. The server starts
	// serving as soon as the listener is bound, so the 503 window while
	// Wire — including Store.Recover — runs is observable to a probe:
	// liveness answers 200 the whole time; readiness only after wiring.
	var ready atomic.Bool
	mux.HandleFunc("/readyz", httpapi.Ready(c.ID, &ready))
	// The gate keeps half-wired routes from answering confidently: until
	// readiness turns true, everything except health answers 503, so a
	// client that does not check /readyz gets "not ready", not an empty
	// file list or a 404 for a file that exists on disk.
	gate := func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !ready.Load() && r.URL.Path != "/healthz" && r.URL.Path != "/readyz" {
				httpapi.ErrorJSON(w, http.StatusServiceUnavailable, "not_ready")
				return
			}
			h.ServeHTTP(w, r)
		})
	}
	// WithRequestID wraps the gate, not the other way round, so the 503s
	// during startup are logged with request IDs like any other response.
	// Week 9: token authentication for every route except health. The key
	// file's presence is the deliberate switch: local teaching mode runs
	// without it, the secure deployment sets JWT_KEY_FILE. Material is
	// read here, so a missing or short key stops startup.
	var handler http.Handler = gate(mux)
	if c.JWTKeyFile != "" {
		v, err := buildValidator(c)
		if err != nil {
			return err
		}
		handler = gate(tokenGate(c.ID, v, mux))
		log.Printf("node=%s token authentication on (issuer=%s audience=%s)", c.ID, c.JWTIssuer, c.JWTAudience)
	}
	// Secure mode requires the token gate: SECURITY_MODE=required with no
	// JWT key would otherwise start the node unauthenticated, and Validate
	// already rejects that pairing before Run gets here.
	srv := &http.Server{Handler: httpapi.WithRequestID(handler), ReadHeaderTimeout: c.Timeout, ReadTimeout: 2 * c.Timeout, WriteTimeout: 2 * c.Timeout, IdleTimeout: 30 * time.Second}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	stop, err := Wire(ctx, c, mux)
	if err != nil {
		// Startup failed while only health was being served: close at
		// once rather than draining, and report the wiring error — unless
		// the operator stopped the node first (SIGTERM during recovery):
		// an early stop is a clean stop, not a fault.
		_ = srv.Close()
		<-done
		if ctx.Err() != nil {
			log.Printf("node=%s stopped during startup", c.ID)
			return nil
		}
		return err
	}
	ready.Store(true)
	defer stop()
	auth := "no authentication"
	if c.JWTKeyFile != "" {
		auth = "tokens required"
	}
	scheme := "http"
	if secure {
		scheme = "https"
	}
	log.Printf("node=%s %s=%s ready (%s)", c.ID, scheme, ln.Addr(), auth)
	select {
	case err = <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		log.Printf("node=%s shutdown requested", c.ID)
		// Use a fresh context: the application context is already cancelled.
		// Drain for twice the operation timeout. A connection with no request
		// yet is not "idle" to Shutdown; ReadHeaderTimeout closes it within
		// one Timeout and handlers finish within one Timeout. Doubling the
		// budget prevents a race where shutdown reports failure.
		shutdownCtx, closeCtx := context.WithTimeout(context.Background(), 2*c.Timeout)
		defer closeCtx()
		shutdownErr := srv.Shutdown(shutdownCtx)
		if shutdownErr != nil {
			_ = srv.Close()
		}
		<-done
		if shutdownErr != nil {
			return fmt.Errorf("HTTP shutdown: %w", shutdownErr)
		}
		log.Printf("node=%s stopped, http listener closed", c.ID)
		return nil
	}
}
