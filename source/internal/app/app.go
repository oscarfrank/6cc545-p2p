package app

import (
	"context"
	"errors"
	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/httpapi"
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
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { httpapi.ErrorJSON(w, 404, "not_found") })
	mux.HandleFunc("/healthz", httpapi.Health(c.ID))
	// Week 8: readiness is separate from liveness. The flag is set only
	// after Wire returns, and Wire is where Store.Recover rebuilds the
	// index from disk — so /readyz answers 503 until persistent state is
	// recovered, even though /healthz already says the process is up.
	var ready atomic.Bool
	mux.HandleFunc("/readyz", httpapi.Ready(c.ID, &ready))
	stop, err := Wire(ctx, c, mux)
	if err != nil {
		return err
	}
	ready.Store(true)
	defer stop()
	srv := &http.Server{Handler: httpapi.WithRequestID(mux), ReadHeaderTimeout: c.Timeout, ReadTimeout: 2 * c.Timeout, WriteTimeout: 2 * c.Timeout, IdleTimeout: 30 * time.Second}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	log.Printf("node=%s http=%s ready (loopback teaching service; no authentication)", c.ID, ln.Addr())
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
