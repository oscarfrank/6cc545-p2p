package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/httpapi"
	"example.edu/6cc545/cw1/internal/membership"
	"example.edu/6cc545/cw1/internal/security"
)

// gossipBounds are the teaching limits from the membership contract: a
// heartbeat every second, expiry after four (a detection delay with
// scheduling tolerance, not a hard real-time guarantee), at most 32
// candidates in one response, and at most 8 concurrent announce
// handlers on the peer listener.
const (
	gossipHeartbeat  = time.Second
	gossipTTL        = 4 * time.Second
	gossipCandidates = 32
	gossipInflight   = 8
)

const announcePath = "/v1/peer/announce"

type candidate struct {
	ID      string `json:"id"`
	Address string `json:"address"`
}

type announceResponse struct {
	Status     string                  `json:"status"`
	Self       membership.Announcement `json:"self"`
	Candidates []candidate             `json:"candidates"`
}

// gossip is the bounded secure-membership adapter on the 9444 listener.
// It announces this node's own state (never a peer's — a received
// announcement is never rebroadcast as though it were a new local
// observation), learns candidate addresses from responses, and confirms a
// candidate only over a direct mTLS connection whose verified
// certificate carries that member's identity.
type gossip struct {
	c           config.Config
	roster      map[string]bool
	table       *membership.Table
	tlsFactory  func(host string) (*tls.Config, error)
	dir         string // the .membership state directory
	incarnation uint64

	inflight chan struct{} // bounds concurrent announce handlers

	mu       sync.Mutex
	seq      uint64            // the next sequence to send; 1 means nothing sent yet
	lastSent uint64            // the last sequence whose heartbeat round FINISHED
	cands    map[string]string // candidate id -> https origin, validated, bounded

	wmMu sync.Mutex // one writer from snapshot through rename
}

func newGossip(c config.Config, inc uint64, tlsFactory func(host string) (*tls.Config, error), stateDir string) (*gossip, error) {
	roster := make(map[string]bool, len(c.PeerRoster))
	for _, id := range c.PeerRoster {
		roster[id] = true
	}
	table, err := membership.New(len(c.PeerRoster), gossipTTL)
	if err != nil {
		return nil, fmt.Errorf("membership table: %w", err)
	}
	return &gossip{c: c, roster: roster, table: table, tlsFactory: tlsFactory,
		dir: stateDir, incarnation: inc, seq: 1,
		cands: make(map[string]string), inflight: make(chan struct{}, gossipInflight)}, nil
}

// self is this node's announcement for one heartbeat. The sequence
// advances once per heartbeat, not per peer: every receiver of the same
// heartbeat sees the same watermark.
func (g *gossip) self() membership.Announcement {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := membership.Announcement{ID: g.c.ID, Address: g.c.PeerHTTPAdvert,
		Incarnation: g.incarnation, Sequence: g.seq}
	g.seq++
	return s
}

// handleAnnounce serves POST /v1/peer/announce on the 9444 listener.
// The mTLS handshake has already verified the client certificate; its
// SPIFFE identity is the authenticatedPeerID, never a body field.
// Enrolment and self-identity are checked on that identity before the
// table sees anything, and concurrency is bounded.
func (g *gossip) handleAnnounce(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		httpapi.ErrorJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	select {
	case g.inflight <- struct{}{}:
		defer func() { <-g.inflight }()
	default:
		httpapi.ErrorJSON(w, http.StatusServiceUnavailable, "busy")
		return
	}
	// The handshake guarantees a certificate on this listener.
	if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		httpapi.ErrorJSON(w, http.StatusForbidden, "no_peer_certificate")
		return
	}
	peerID, ok := security.PeerIDFromCert(r.TLS.PeerCertificates[0])
	if !ok {
		httpapi.ErrorJSON(w, http.StatusForbidden, "no_peer_identity")
		return
	}
	// Our own certificate on our own listener is not an observation of
	// ourselves.
	if peerID == g.c.ID {
		httpapi.ErrorJSON(w, http.StatusForbidden, "self_announce")
		return
	}
	if !g.roster[peerID] {
		log.Printf("node=%s membership reject id=%s reason=not_enrolled", g.c.ID, peerID)
		httpapi.ErrorJSON(w, http.StatusForbidden, "not_enrolled")
		return
	}
	var a membership.Announcement
	if err := httpapi.DecodeOne(w, r, &a); err != nil {
		httpapi.RejectInput(w, err)
		return
	}
	err := g.table.Accept(a, peerID, time.Now())
	switch {
	case err == nil:
		g.saveWatermarks()
		log.Printf("node=%s membership accept id=%s incarnation=%d sequence=%d", g.c.ID, a.ID, a.Incarnation, a.Sequence)
	case errors.Is(err, membership.ErrReplay):
		// A rejected replay refreshes nothing; the peer is still
		// authenticated, so it gets its answer over the same connection.
		log.Printf("node=%s membership stale id=%s incarnation=%d sequence=%d", g.c.ID, a.ID, a.Incarnation, a.Sequence)
	default:
		g.rejectAnnounce(w, err)
		return
	}
	g.writeAnnounceResponse(w, err == nil)
}

// rejectAnnounce maps the table's errors onto the client API's labels.
func (g *gossip) rejectAnnounce(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, membership.ErrIdentity):
		httpapi.ErrorJSON(w, http.StatusForbidden, "identity_mismatch")
	case errors.Is(err, membership.ErrInvalidAnnouncement):
		httpapi.ErrorJSON(w, http.StatusBadRequest, "invalid_announcement")
	case errors.Is(err, membership.ErrCapacity):
		httpapi.ErrorJSON(w, http.StatusServiceUnavailable, "table_full")
	default:
		httpapi.ErrorJSON(w, http.StatusInternalServerError, "membership_error")
	}
}

// writeAnnounceResponse answers an announcement with this node's own
// current announcement and at most gossipCandidates live members, so the
// requester can learn about peers it has not met.
func (g *gossip) writeAnnounceResponse(w http.ResponseWriter, accepted bool) {
	status := "accepted"
	if !accepted {
		status = "stale"
	}
	s := membership.Announcement{}
	if seq := g.currentSeq(); seq > 0 {
		s = membership.Announcement{ID: g.c.ID, Address: g.c.PeerHTTPAdvert,
			Incarnation: g.incarnation, Sequence: seq}
	}
	var cands []candidate
	for _, p := range g.table.Snapshot() {
		if p.ID == g.c.ID || len(cands) >= gossipCandidates {
			continue
		}
		cands = append(cands, candidate{ID: p.ID, Address: p.Address})
	}
	httpapi.WriteJSON(w, http.StatusOK, announceResponse{Status: status, Self: s, Candidates: cands})
}

// currentSeq is the last sequence whose heartbeat round has FINISHED —
// the value a receiver can accept without colliding with the next
// heartbeat. A round moves g.seq forward before it dials its peers, so
// reporting that value mid-round would let a peer that dials us in the
// window accept our next heartbeat's number as an already-sent one, and
// the heartbeat itself would then arrive as an exact replay. Only
// roundDone advances lastSent, after the round's last dial returned.
// Before the first completed round there is none, and the announce
// response leaves Self out.
func (g *gossip) currentSeq() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.lastSent
}

// roundDone records that a heartbeat round finished.
func (g *gossip) roundDone(seq uint64) {
	g.mu.Lock()
	g.lastSent = seq
	g.mu.Unlock()
}

// announceTo dials one peer endpoint over mTLS and announces this node.
// The dialling rule from the contract: the verified server certificate's
// SPIFFE ID must equal the member we expect (the revealed identity for
// a seed), and that identity must be enrolled. The server's own
// announcement in the response is accepted ONLY under the identity the
// certificate proved — a body claiming another ID is ErrIdentity, never
// a live peer at the liar's address. Response candidates are validated
// before they are stored, and removed once confirmed. Cancellation
// reaches the whole exchange: a context done mid-exchange pushes the
// connection deadline into the past.
func (g *gossip) announceTo(ctx context.Context, address, expectedID string, self membership.Announcement) error {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("bad peer address %q", address)
	}
	cfg, err := g.tlsFactory(u.Hostname())
	if err != nil {
		return fmt.Errorf("peer %s TLS: %w", u.Host, err)
	}
	d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: g.c.Timeout}, Config: cfg}
	raw, err := d.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return fmt.Errorf("dial %s: %w", u.Host, err)
	}
	defer raw.Close()
	conn, ok := raw.(*tls.Conn)
	if !ok {
		return fmt.Errorf("peer %s: connection is not TLS", u.Host)
	}
	// One finite deadline for the whole exchange, and cancellation that
	// reaches it: a stopped or cancelled call cannot hold the worker.
	if err := conn.SetDeadline(time.Now().Add(g.c.Timeout)); err != nil {
		return fmt.Errorf("peer %s deadline: %w", u.Host, err)
	}
	stopWatch := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now().Add(-time.Second)) })
	defer stopWatch()
	leaf := conn.ConnectionState().PeerCertificates[0]
	id, ok := security.PeerIDFromCert(leaf)
	if !ok {
		return fmt.Errorf("peer %s: no certificate identity", u.Host)
	}
	if expectedID != "" && id != expectedID {
		return fmt.Errorf("peer %s: certificate says %s, expected %s", u.Host, id, expectedID)
	}
	if !g.roster[id] {
		return fmt.Errorf("peer %s: %s is not enrolled", u.Host, id)
	}
	body, err := json.Marshal(self)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, address+announcePath, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if err := req.Write(conn); err != nil {
		return fmt.Errorf("write to %s: %w", u.Host, err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		return fmt.Errorf("read from %s: %w", u.Host, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("peer %s answered %d", u.Host, resp.StatusCode)
	}
	var answer announceResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&answer); err != nil {
		return fmt.Errorf("peer %s answer: %w", u.Host, err)
	}
	if len(answer.Candidates) > gossipCandidates {
		return fmt.Errorf("peer %s sent %d candidates", u.Host, len(answer.Candidates))
	}
	// The server's own announcement arrived over this verified connection;
	// its identity is the certificate's, never the body's, so a lying
	// self is ErrIdentity and is ignored rather than believed.
	if answer.Self.ID != "" {
		if err := g.table.Accept(answer.Self, id, time.Now()); err == nil {
			g.saveWatermarks()
			g.forgetCandidate(id)
		} else if !errors.Is(err, membership.ErrReplay) {
			log.Printf("node=%s membership from %s: %v", g.c.ID, id, err)
		}
	}
	for _, cand := range answer.Candidates {
		if !config.ValidID(cand.ID) || cand.ID == g.c.ID || !g.roster[cand.ID] || !config.ValidPeerOrigin(cand.Address) {
			continue
		}
		if _, live := g.live(cand.ID); live {
			continue
		}
		g.mu.Lock()
		if len(g.cands) < gossipCandidates {
			g.cands[cand.ID] = cand.Address
		}
		g.mu.Unlock()
	}
	return nil
}

func (g *gossip) live(id string) (string, bool) {
	for _, p := range g.table.Snapshot() {
		if p.ID == id {
			return p.Address, true
		}
	}
	return "", false
}

// forgetCandidate drops a candidate once it is a confirmed member.
func (g *gossip) forgetCandidate(id string) {
	g.mu.Lock()
	delete(g.cands, id)
	g.mu.Unlock()
}

// run drives the heartbeat and expiry loops until the context is
// cancelled. Every remote call carries the context and a finite deadline;
// a failed dial is logged and retried on the next heartbeat, never held.
func (g *gossip) run(ctx context.Context) {
	beat := time.NewTicker(gossipHeartbeat)
	expiry := time.NewTicker(gossipHeartbeat)
	defer beat.Stop()
	defer expiry.Stop()
	for {
		select {
		case <-ctx.Done():
			g.saveWatermarks()
			return
		case <-beat.C:
			self := g.self()
			g.round(ctx, self)
			g.roundDone(self.Sequence)
		case <-expiry.C:
			for _, id := range g.table.Expire(time.Now()) {
				log.Printf("node=%s membership expired id=%s", g.c.ID, id)
			}
		}
	}
}

// round announces to every live member, seed and validated candidate
// once. A seed that is already a live member's address is not dialled
// twice.
func (g *gossip) round(ctx context.Context, self membership.Announcement) {
	targets := make(map[string]string) // id -> address
	liveAddrs := make(map[string]bool)
	for _, p := range g.table.Snapshot() {
		targets[p.ID] = p.Address
		liveAddrs[p.Address] = true
	}
	g.mu.Lock()
	for id, addr := range g.cands {
		if _, ok := targets[id]; !ok {
			targets[id] = addr
		}
	}
	g.mu.Unlock()
	for _, seed := range g.c.PeerSeeds {
		if seed == g.c.PeerHTTPAdvert || liveAddrs[seed] {
			continue
		}
		if err := g.announceTo(ctx, seed, "", self); err != nil {
			log.Printf("node=%s gossip seed %s: %v", g.c.ID, seed, err)
		}
	}
	for id, addr := range targets {
		if err := g.announceTo(ctx, addr, id, self); err != nil {
			log.Printf("node=%s gossip %s: %v", g.c.ID, id, err)
		}
	}
}

// saveWatermarks persists the detached watermark snapshot atomically: one
// writer at a time, a unique staging file, rename. Failures are logged —
// a snapshot that cannot be written is a real fault, not a silent one.
func (g *gossip) saveWatermarks() {
	g.wmMu.Lock()
	defer g.wmMu.Unlock()
	wm := g.table.Watermarks()
	b, err := json.Marshal(wm)
	if err != nil {
		log.Printf("node=%s watermark marshal: %v", g.c.ID, err)
		return
	}
	tmp, err := os.CreateTemp(g.dir, "watermarks-*.json")
	if err != nil {
		log.Printf("node=%s watermark staging: %v", g.c.ID, err)
		return
	}
	name := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		_ = os.Remove(name)
		log.Printf("node=%s watermark write: %v", g.c.ID, err)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		log.Printf("node=%s watermark close: %v", g.c.ID, err)
		return
	}
	if err := os.Rename(name, g.watermarkPath()); err != nil {
		_ = os.Remove(name)
		log.Printf("node=%s watermark rename: %v", g.c.ID, err)
	}
}

// restoreWatermarks loads the persisted snapshot before network traffic.
// Staging files a crash may have left between CreateTemp and Rename are
// removed; the snapshot itself is the only durable state.
func (g *gossip) restoreWatermarks() error {
	if leftovers, err := filepath.Glob(filepath.Join(g.dir, "watermarks-*.json")); err == nil {
		for _, name := range leftovers {
			_ = os.Remove(name)
		}
	}
	b, err := os.ReadFile(g.watermarkPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil // first run
		}
		return fmt.Errorf("watermark store: %w", err)
	}
	var wm map[string][2]uint64
	if err := json.Unmarshal(b, &wm); err != nil {
		return fmt.Errorf("watermark store: %w", err)
	}
	return g.table.Restore(wm)
}

func (g *gossip) watermarkPath() string {
	return filepath.Join(g.dir, "watermarks.json")
}

// view is the live membership view served on the client API.
type gossipView struct {
	Self       membership.Announcement `json:"self"`
	Live       []membership.Peer       `json:"live"`
	Candidates map[string]string       `json:"candidates"`
}

func (g *gossip) handleView(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		httpapi.ErrorJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	g.mu.Lock()
	cands := make(map[string]string, len(g.cands))
	for k, v := range g.cands {
		cands[k] = v
	}
	g.mu.Unlock()
	httpapi.WriteJSON(w, http.StatusOK, gossipView{
		Self:       membership.Announcement{ID: g.c.ID, Address: g.c.PeerHTTPAdvert, Incarnation: g.incarnation, Sequence: g.currentSeq()},
		Live:       g.table.Snapshot(),
		Candidates: cands,
	})
}

// membershipStateDir is the node's private state directory inside the
// data root. As a directory it is skipped by Recover, and its leading
// dot means no stored file name can collide with it — membership state
// is not file content, and a writer-token PUT must not be able to reset
// the incarnation counter or the watermarks.
func membershipStateDir(dataDir string) string {
	return filepath.Join(dataDir, ".membership")
}
