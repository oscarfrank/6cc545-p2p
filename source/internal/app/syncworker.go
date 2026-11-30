package app

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/events"
	"example.edu/6cc545/cw1/internal/httpapi"
	"example.edu/6cc545/cw1/internal/membership"
	"example.edu/6cc545/cw1/internal/model"
	"example.edu/6cc545/cw1/internal/security"
	"example.edu/6cc545/cw1/internal/state"
	"example.edu/6cc545/cw1/internal/storage"
	"example.edu/6cc545/cw1/internal/syncstate"
	"example.edu/6cc545/cw1/internal/transfer"
)

const (
	syncInterval    = 3 * time.Second  // periodic reconciliation; the first retry delay
	syncMaxBackoff  = 30 * time.Second // a failing peer is backed off to at most this
	syncMaxInflight = 2                // bounded concurrent transfers
)

// nameLocks gives every file name one commit-ownership mutex. The lock is
// held across the version recheck, the verified fetch and the commit, so
// an earlier comparison cannot go stale at commit time; every local write
// to the same name obeys the same rule. The trade-off is per-name
// blocking: two DIFFERENT names still synchronise concurrently — only
// same-name work serialises.
type nameLocks struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func newNameLocks() *nameLocks {
	return &nameLocks{locks: make(map[string]*sync.Mutex)}
}

func (n *nameLocks) get(name string) *sync.Mutex {
	n.mu.Lock()
	defer n.mu.Unlock()
	l, ok := n.locks[name]
	if !ok {
		l = &sync.Mutex{}
		n.locks[name] = l
	}
	return l
}

// versionedStore is the local write path: it holds the name's commit
// ownership, takes the NEXT version above the current one with this node
// as writer, commits the bytes through the Week 7 store, and only then
// records the version — a failed write leaves no version behind.
type versionedStore struct {
	*storage.Store
	versions *versionStore
	locks    *nameLocks
	self     string
}

// PutReport is the content route's commit path, versioned.
func (v *versionedStore) PutReport(ctx context.Context, name string, r io.Reader, size int64, sha string) (storage.Metadata, bool, error) {
	lock := v.locks.get(name)
	lock.Lock()
	defer lock.Unlock()
	next, err := v.versions.nextLocal(name)
	if err != nil {
		return storage.Metadata{}, false, err
	}
	m, created, err := v.Store.PutReport(ctx, name, r, size, sha)
	if err != nil {
		return m, created, err
	}
	if err := v.versions.commit(name, syncstate.Versioned{Metadata: m, Version: next, WriterID: v.self}); err != nil {
		// The bytes are committed; the version record is the inconsistency.
		// A failed version write is logged, not rolled back — the store
		// gives atomic visibility, not transactional multi-file state.
		log.Printf("node=%s version record %q: %v", v.self, name, err)
	}
	return m, created, nil
}

// syncWorker connects the membership snapshot, the remote catalogues, the
// deterministic plan, verified transfer and the post-commit events. Work
// is bounded: the loop runs on a ticker (and on local-write triggers),
// peers are visited one at a time, and at most syncMaxInflight transfers
// run at once. Each transfer holds its name's ownership lock from the
// recheck through the commit.
type syncWorker struct {
	c          config.Config
	g          *gossip
	store      *storage.Store
	versions   *versionStore
	locks      *nameLocks
	tlsFactory func(host, memberID string) (*tls.Config, error)
	// onSynced publishes the local-only completion event after a
	// synchronised commit (KindFileSynced, never forwarded).
	onSynced func(storage.Metadata)
	// peerSynced receives re-published peer events; each one wakes the
	// loop, so an inbound notification triggers a round without waiting
	// for the ticker.
	peerSynced <-chan events.Event

	// trigger wakes the loop early after a local write.
	trigger chan struct{}

	// backoff tracks consecutive failures per peer; the retry delay
	// doubles from syncInterval up to syncMaxBackoff and resets on
	// success.
	backoff      map[string]time.Duration
	nextEligible map[string]time.Time
	// reg receives the live members the forwarder serves, so a local
	// file.added is forwarded over 9444 and a receiving peer's
	// peer.file.added wakes its own loop — the event-triggered half of
	// synchronisation.
	reg *state.Registry
}

func newSyncWorker(c config.Config, g *gossip, store *storage.Store, versions *versionStore, locks *nameLocks, reg *state.Registry, tlsFactory func(host, memberID string) (*tls.Config, error)) *syncWorker {
	return &syncWorker{c: c, g: g, store: store, versions: versions, locks: locks, reg: reg,
		tlsFactory: tlsFactory, trigger: make(chan struct{}, 1),
		backoff: make(map[string]time.Duration), nextEligible: make(map[string]time.Time)}
}

// wake nudges the loop; a full channel means a round is already due.
func (s *syncWorker) wake() {
	select {
	case s.trigger <- struct{}{}:
	default:
	}
}

// run drives the loop until the context is cancelled; a round in flight
// is bounded by its own deadlines. Inbound peer events wake it early.
func (s *syncWorker) run(ctx context.Context) {
	t := time.NewTicker(syncInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.trigger:
		case _, ok := <-s.peerSynced:
			if !ok {
				s.peerSynced = nil
			}
		}
		s.round(ctx)
	}
}

// reconcile repairs drift between the store's bytes and the version records
// at startup: a file with no record (recovered, or written before Week 10),
// or whose bytes no longer match its record (a version write that failed
// or a crash between the two steps), is recorded as a local write — the
// next version above the current one, with this node as writer — so
// peers see it as new and fetch the bytes. Without this, bytes and
// records could drift apart forever while peers see the identical old
// record and never fetch.
func (s *syncWorker) reconcile() {
	ms, err := s.store.Snapshot()
	if err != nil {
		log.Printf("node=%s sync reconcile: %v", s.c.ID, err)
		return
	}
	for _, m := range ms {
		lock := s.locks.get(m.Name)
		lock.Lock()
		r, ok := s.versions.get(m.Name)
		if ok && r.Size == m.Size && r.SHA256 == m.SHA256 {
			lock.Unlock()
			continue
		}
		why := "no version record"
		if ok {
			why = "record does not match the bytes"
		}
		next, err := s.versions.nextLocal(m.Name)
		if err != nil {
			log.Printf("node=%s sync reconcile name=%s: %v", s.c.ID, m.Name, err)
			lock.Unlock()
			continue
		}
		if err := s.versions.commit(m.Name, syncstate.Versioned{Metadata: m, Version: next, WriterID: s.c.ID}); err != nil {
			log.Printf("node=%s sync reconcile name=%s: %v", s.c.ID, m.Name, err)
		} else {
			log.Printf("node=%s sync reconcile name=%s reason=%s version=%d", s.c.ID, m.Name, why, next)
		}
		lock.Unlock()
	}
}

// peerView is one live member resolved for syncing.
type peerView struct {
	ID       string
	Origin   string // the https origin, e.g. https://node-b:9444
	Host     string // host:port for the AllowedHost check
	Hostname string // the bare name the server certificate is issued to
}

func viewOf(p membership.Peer) (peerView, error) {
	u, err := url.Parse(p.Address)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return peerView{}, fmt.Errorf("peer %s has a bad address %q", p.ID, p.Address)
	}
	return peerView{ID: p.ID, Origin: p.Address, Host: u.Host, Hostname: u.Hostname()}, nil
}

// round visits every live member, compares catalogues, logs each
// quarantined pair, and transfers the winners.
func (s *syncWorker) round(ctx context.Context) {
	for _, m := range s.g.table.Snapshot() {
		if m.ID == s.c.ID {
			continue
		}
		p, err := viewOf(m)
		if err != nil {
			log.Printf("node=%s sync: %v", s.c.ID, err)
			continue
		}
		// A peer in backoff is skipped until its delay elapses — the
		// catalogue is not even dialled.
		if s.backoff[p.ID] > 0 && time.Now().Before(s.nextEligible[p.ID]) {
			continue
		}
		remote, err := s.peerCatalogue(ctx, p)
		if err != nil {
			log.Printf("node=%s sync catalogue %s: %v", s.c.ID, p.ID, err)
			s.fail(p.ID)
			continue
		}
		// A peer that answered its catalogue is live: keep it in the
		// registry so the forwarder sends file.added to it over 9444.
		s.rememberPeer(p)
		plan, conflicts, err := syncstate.PlanWithConflicts(s.versions.snapshot(), remote)
		if err != nil {
			log.Printf("node=%s sync plan with %s: %v", s.c.ID, p.ID, err)
			continue
		}
		for _, q := range conflicts {
			log.Printf("node=%s sync quarantine name=%s writer=%s version=%d local=%d:%s remote=%d:%s",
				s.c.ID, q.Local.Name, q.Local.WriterID, q.Local.Version,
				q.Local.Size, q.Local.SHA256[:8], q.Remote.Size, q.Remote.SHA256[:8])
		}
		// Success resets the peer's backoff; failures back it off below.
		var anyFail atomic.Bool
		if len(plan) > 0 {
			// bounded transfers: a worker pool over the winners
			work := make(chan syncstate.Versioned)
			var wg sync.WaitGroup
			ctx2, cancel := context.WithCancel(ctx)
			for i := 0; i < syncMaxInflight; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for w := range work {
						if ctx2.Err() != nil {
							continue
						}
						if err := s.syncOne(ctx2, p, w); err != nil {
							anyFail.Store(true)
							log.Printf("node=%s sync %s/%s: %v", s.c.ID, p.ID, w.Name, err)
						}
					}
				}()
			}
			for _, w := range plan {
				work <- w
			}
			close(work)
			wg.Wait()
			cancel() // end the peer's round before moving on, not when the whole round ends
		}
		if anyFail.Load() {
			s.fail(p.ID)
		} else {
			s.succeed(p.ID)
		}
	}
}

// rememberPeer keeps the forwarder's registry in step with membership:
// a live member answers its catalogue, so it belongs in the registry with
// its 9444 address as the HTTP address the forwarder dials.
func (s *syncWorker) rememberPeer(p peerView) {
	if s.reg == nil {
		return
	}
	if _, err := s.reg.Get(p.ID); err == nil {
		return // already registered
	}
	_ = s.reg.Add(model.Peer{ID: p.ID, HTTPAddress: p.Host, Status: model.PeerOnline})
}

// fail backs the peer off: syncInterval for the first failure, then
// doubling, capped at syncMaxBackoff (3 s, 6, 12, 24, 30, 30, ...).
func (s *syncWorker) fail(peer string) {
	d := s.backoff[peer]
	if d == 0 {
		d = syncInterval
	} else {
		d *= 2
		if d > syncMaxBackoff {
			d = syncMaxBackoff
		}
	}
	s.backoff[peer] = d
	s.nextEligible[peer] = time.Now().Add(d)
	log.Printf("node=%s sync backoff peer=%s retry_in=%s", s.c.ID, peer, d)
}

// succeed resets it.
func (s *syncWorker) succeed(peer string) {
	delete(s.backoff, peer)
	delete(s.nextEligible, peer)
}

// syncOne transfers one winner under its name's ownership: the lock is
// held across the recheck (the local record may have changed since the
// plan), the verified fetch and the version commit.
func (s *syncWorker) syncOne(ctx context.Context, p peerView, w syncstate.Versioned) error {
	lock := s.locks.get(w.Name)
	lock.Lock()
	defer lock.Unlock()

	// Recheck under ownership: a newer local version may have landed since
	// the plan was computed.
	if cur, ok := s.versions.get(w.Name); ok {
		c, err := syncstate.Compare(cur, w)
		if err != nil {
			return err
		}
		if c >= 0 {
			return nil // the local record now wins or is identical: not stale-proof to overwrite it
		}
	}

	client, err := s.peerClient(p.Hostname, p.ID)
	if err != nil {
		return err
	}
	// Fetch through the Week 7 store: verified size and digest, atomic
	// commit, prior file intact on failure. The completion event is
	// published afterwards by onSynced, not by the store hook.
	m, err := transfer.Fetch(ctx, client, s.store, transfer.Request{
		URL: p.Origin + "/v1/peer/files/" + w.Name, AllowedHost: p.Host,
		Name: w.Name, Size: w.Size, SHA256: w.SHA256,
	})
	if err != nil {
		return err
	}
	// The winner's own (Version, WriterID), unchanged.
	if err := s.versions.commit(w.Name, w); err != nil {
		return err
	}
	// One completion event, local only: KindFileSynced is its own kind,
	// and forwarders listen only to KindFileAdded, so it cannot bounce
	// between nodes.
	if s.onSynced != nil {
		s.onSynced(m)
	}
	return nil
}

// peerCatalogue fetches one member's versioned catalogue over 9444 mTLS.
func (s *syncWorker) peerCatalogue(ctx context.Context, p peerView) ([]syncstate.Versioned, error) {
	client, err := s.peerClient(p.Hostname, p.ID)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.Origin+"/v1/peer/catalogue", nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("peer answered %d", resp.StatusCode)
	}
	var answer struct {
		NodeID string                `json:"node_id"`
		Files  []syncstate.Versioned `json:"files"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&answer); err != nil {
		return nil, err
	}
	if answer.NodeID != p.ID {
		return nil, fmt.Errorf("catalogue claims %s, expected %s", answer.NodeID, p.ID)
	}
	if len(answer.Files) > syncstate.MaxRecords {
		return nil, fmt.Errorf("%d files exceeds the %d bound", len(answer.Files), syncstate.MaxRecords)
	}
	for _, f := range answer.Files {
		if err := f.Validate(); err != nil {
			return nil, err
		}
	}
	sort.Slice(answer.Files, func(i, j int) bool { return answer.Files[i].Name < answer.Files[j].Name })
	return answer.Files, nil
}

// peerClient builds the per-member verified client: the TLS config pins
// the dialled host AND checks, in VerifyConnection, that the server
// certificate's SPIFFE ID equals the member's ID — the dialling rule
// from the membership contract, which Fetch itself cannot apply.
func (s *syncWorker) peerClient(host, memberID string) (*http.Client, error) {
	cfg, err := s.tlsFactory(host, memberID)
	if err != nil {
		return nil, err
	}
	return &http.Client{Transport: &http.Transport{TLSClientConfig: cfg}, Timeout: s.c.Timeout}, nil
}

// handlePeerCatalogue serves this node's versioned catalogue on 9444.
// The listener requires a client certificate; the roster admits only
// enrolled identities.
func (s *syncWorker) handlePeerCatalogue(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		httpapi.ErrorJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	if !s.peerAllowed(r) {
		httpapi.ErrorJSON(w, http.StatusForbidden, "not_enrolled")
		return
	}
	// A record that no longer matches what the store holds would send
	// peers fetching bytes that fail verification; it is skipped and
	// logged instead (reconcile repairs it at the next start).
	held := make(map[string]storage.Metadata, 64)
	if ms, err := s.store.Snapshot(); err == nil {
		for _, m := range ms {
			held[m.Name] = m
		}
	}
	files := make([]syncstate.Versioned, 0, len(held))
	for _, f := range s.versions.snapshot() {
		m, ok := held[f.Name]
		if !ok || m.Size != f.Size || m.SHA256 != f.SHA256 {
			log.Printf("node=%s sync catalogue skips name=%s reason=record-drift", s.c.ID, f.Name)
			continue
		}
		files = append(files, f)
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"node_id": s.c.ID, "files": files})
}

// handlePeerFile serves one file's verified bytes on 9444: the store
// re-verifies size and digest on read, so what is served is what was
// committed.
func (s *syncWorker) handlePeerFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		httpapi.ErrorJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	if !s.peerAllowed(r) {
		httpapi.ErrorJSON(w, http.StatusForbidden, "not_enrolled")
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/v1/peer/files/")
	if name == "" || strings.Contains(name, "/") {
		httpapi.ErrorJSON(w, http.StatusBadRequest, "invalid_name")
		return
	}
	rc, m, err := s.store.Open(name)
	if err != nil {
		httpapi.ErrorJSON(w, http.StatusNotFound, "file_not_found")
		return
	}
	defer rc.Close()
	w.Header().Set("Content-Length", fmt.Sprintf("%d", m.Size))
	w.Header().Set("Content-Type", "application/octet-stream")
	if _, err := io.Copy(w, rc); err != nil {
		// the client's digest check will catch a short read; log it for
		// the operator all the same
		log.Printf("node=%s peer file serve name=%s: %v", s.c.ID, name, err)
	}
}

// peerAllowed checks the handshake's certificate identity against the
// roster — the same gate the announce endpoint applies.
func (s *syncWorker) peerAllowed(r *http.Request) bool {
	if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		return false
	}
	id, ok := security.PeerIDFromCert(r.TLS.PeerCertificates[0])
	if !ok || id == s.c.ID {
		return false
	}
	return s.g.roster[id]
}
