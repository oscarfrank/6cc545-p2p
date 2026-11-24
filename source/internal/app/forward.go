package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/events"
	"example.edu/6cc545/cw1/internal/httpapi"
	"example.edu/6cc545/cw1/internal/security"
	"example.edu/6cc545/cw1/internal/state"
)

const peerEventsPath = "/v1/peer/events"

// dedupWindow bounds how many (origin, id) pairs a node remembers.
const dedupWindow = 256

// seenEvents remembers recent (origin, id) keys in arrival order.
type seenEvents struct {
	mu    sync.Mutex
	seen  map[string]struct{}
	order []string
}

func (s *seenEvents) firstTime(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.seen[key]; ok {
		return false
	}
	if len(s.order) == dedupWindow {
		oldest := s.order[0]
		delete(s.seen, oldest)
		s.order = s.order[1:]
	}
	s.seen[key] = struct{}{}
	s.order = append(s.order, key)
	return true
}

// peerEvents receives a file.added notification from a registered peer and
// re-publishes it on this node's bus as peer.file.added.
func peerEvents(c config.Config, bus *events.Bus, reg *state.Registry, counts *eventCounts) http.HandlerFunc {
	seen := &seenEvents{seen: make(map[string]struct{})}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			httpapi.ErrorJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		var e events.Event
		if err := httpapi.DecodeOne(w, r, &e); err != nil {
			httpapi.RejectInput(w, err)
			return
		}
		if e.Validate() != nil {
			httpapi.ErrorJSON(w, http.StatusBadRequest, "invalid_event")
			return
		}
		if e.Kind != events.KindFileAdded {
			httpapi.ErrorJSON(w, http.StatusBadRequest, "unsupported_kind")
			return
		}
		if e.Origin == c.ID {
			httpapi.ErrorJSON(w, http.StatusBadRequest, "event_from_self")
			return
		}
		// Week 9: on the 9444 listener every request carries a verified
		// client certificate, and the event's claimed origin must match
		// it — a body string alone is never identity. The r.TLS guard can
		// stay optional because only the 9444 mux serves this route in
		// secure mode; on the local teaching mux there is no TLS, so
		// there is nothing to bind.
		if r.TLS != nil && len(r.TLS.PeerCertificates) > 0 {
			id, ok := security.PeerIDFromCert(r.TLS.PeerCertificates[0])
			if !ok || id != e.Origin {
				httpapi.ErrorJSON(w, http.StatusForbidden, "origin_mismatch")
				return
			}
		}
		if _, err := reg.Get(e.Origin); err != nil {
			httpapi.ErrorJSON(w, http.StatusForbidden, "unknown_origin")
			return
		}
		if !seen.firstTime(e.Origin + "/" + e.ID) {
			counts.recordInbound(true)
			httpapi.WriteJSON(w, http.StatusOK, map[string]string{"status": "duplicate"})
			return
		}
		in := events.Event{ID: e.ID, Kind: events.KindPeerFileAdded, Origin: e.Origin, Name: e.Name}
		if _, err := bus.Publish(in); err != nil {
			httpapi.ErrorJSON(w, http.StatusServiceUnavailable, "shutting_down")
			return
		}
		counts.recordInbound(false)
		log.Printf("node=%s event received from peer origin=%s id=%s name=%q", c.ID, e.Origin, e.ID, e.Name)
		httpapi.WriteJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})
	}
}

// postEvent sends one event to one peer and succeeds only on 200 or 202.
// base is the origin to dial, scheme included: http://… in local teaching
// mode, https://… on the peer listener in secure mode.
func postEvent(ctx context.Context, client *http.Client, base string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+peerEventsPath, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusAccepted {
		return nil
	}
	return fmt.Errorf("peer answered %d", resp.StatusCode)
}

// sendToPeers returns Forward's send function and the counter its result
// callback reads. It sends an event that this node created to every peer in
// the registry, and never re-sends an event that came from somewhere else.
// The single forward worker calls send and then OnResult in the same
// goroutine, so the attempted count is safe to share through a pointer.
func sendToPeers(c config.Config, reg *state.Registry, counts *eventCounts) (func(context.Context, events.Event) error, *int) {
	attempted := 0
	secure := c.SecurityMode == "required"
	plain := &http.Client{
		// A peer must not redirect this node to another address.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	// peerClient builds the mTLS transport for one peer: the TLS config
	// carries this node's certificate and pins the dialled host as the
	// server name, so the registry address is also the verified identity.
	peerClient := func(addr string) (*http.Client, error) {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("peer https address %q: %w", addr, err)
		}
		tlsCfg, err := security.ClientTLS(c.TLSCertFile, c.TLSKeyFile, c.CAFile, host)
		if err != nil {
			return nil, fmt.Errorf("peer %s TLS: %w", host, err)
		}
		// One event, one POST: no idle connections are kept to close.
		return &http.Client{
			CheckRedirect: plain.CheckRedirect,
			Transport:     &http.Transport{TLSClientConfig: tlsCfg, DisableKeepAlives: true},
		}, nil
	}
	return func(ctx context.Context, e events.Event) error {
		if e.Origin != c.ID {
			attempted = 0
			return nil
		}
		body, err := json.Marshal(e)
		if err != nil {
			attempted = 0
			return err
		}
		peers := reg.Snapshot()
		attempted = len(peers)
		var errs []error
		for _, p := range peers {
			client, base := plain, "http://"+p.HTTPAddress
			if secure {
				client, err = peerClient(p.HTTPAddress)
				if err == nil {
					base = "https://" + p.HTTPAddress
				}
			}
			if err == nil {
				err = postEvent(ctx, client, base, body)
			}
			counts.recordForwardTry(err == nil)
			if err != nil {
				errs = append(errs, fmt.Errorf("peer %s: %w", p.ID, err))
			}
		}
		return errors.Join(errs...)
	}, &attempted
}

// wireForwarding registers the inbound endpoint and starts one forward worker.
// The subscription is taken here, before Wire returns, so no file.added can be
// published before the worker is listening. The returned stop cancels the
// worker and waits for it.
func wireForwarding(ctx context.Context, c config.Config, mux *http.ServeMux, peerMux *http.ServeMux, bus *events.Bus, reg *state.Registry, counts *eventCounts) (func(), error) {
	// Secure mode moves peer events behind the 9444 mTLS listener, so no
	// plaintext or token-only peer route remains on the client API; the
	// local teaching mode keeps the CW1/Week 6 mux.
	inbound := mux
	if peerMux != nil {
		inbound = peerMux
	}
	inbound.HandleFunc(peerEventsPath, peerEvents(c, bus, reg, counts))
	sub, err := bus.Subscribe(events.KindFileAdded)
	if err != nil {
		return nil, err
	}
	send, attempted := sendToPeers(c, reg, counts)
	p := events.ForwardPolicy{
		Attempts:    3,
		SendTimeout: c.Timeout,
		Backoff:     200 * time.Millisecond,
		OnResult: func(e events.Event, tries int, err error) {
			if err != nil {
				counts.recordForwardDropped()
				log.Printf("node=%s event forward dropped id=%s after %d tries: %v", c.ID, e.ID, tries, err)
				return
			}
			if *attempted == 0 {
				// Week 8: with no peers registered the event was never
				// sent anywhere, so "forwarded tries=1" was wrong — it
				// misled against forward_sent, which stayed 0.
				log.Printf("node=%s event local only id=%s: no peers registered", c.ID, e.ID)
				return
			}
			log.Printf("node=%s event forwarded id=%s peers=%d tries=%d", c.ID, e.ID, *attempted, tries)
		},
	}
	fctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := events.ForwardFrom(fctx, sub, send, p)
		if err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("node=%s event forwarder stopped: %v", c.ID, err)
		}
	}()
	return func() { cancel(); <-done }, nil
}
