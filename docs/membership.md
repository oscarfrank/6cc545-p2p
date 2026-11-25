# Membership and identity contract (Week 10)

This is the contract for `internal/membership/table.go` and the adapter
that feeds it. It defines what a membership announcement carries, who may
say it, how fresh it is, and what survives a restart. The teaching
membership view is a closed group: an allow-list of enrolled identities,
never an open registry.

## 1. The announcement and what each field means

```go
type Announcement struct {
    ID          string // "node-a" … the sender's node identity
    Address     string // the sender's peer HTTPS origin
    Incarnation uint64 // restart counter, durable, increasing
    Sequence    uint64 // per-announcement counter within the incarnation
}
```

`Peer` adds `LastSeen`, which is `json:"-"`: it is this node's local
receive time for the last **accepted** message, never a sender-chosen
value, and it never travels on the wire.

- **ID** is the node identity string. It is a *claim* while it sits in
  the body; it becomes the peer's identity only after the identity check
  below passes.
- **Address** is the peer HTTPS origin, scheme included:
  `https://node-a:9444`. It matches `PEER_HTTP_ADVERTISE` and the secure
  form of `PEER_SEEDS`. What the code enforces is the shared origin rule
  (`config.ValidPeerOrigin`, the same one advertise URLs use): scheme
  `https`, host and port present, a routable host — never the
  unspecified address — and no path, query, fragment or userinfo. A bare
  `host:port` (the gRPC form) is not an origin, and plain `http://` is
  rejected: the peer listener is mTLS-only, so an announcement that
  advertises plaintext describes an endpoint this design does not run.
- **Incarnation** is a durable, monotonically increasing restart counter.
  A restarting node loads its persisted incarnation, increments it, and
  persists the increment *before* sending its first announcement — so a
  new process always speaks with a strictly larger incarnation than any
  message it sent before. Resetting it to one on every start would let an
  old peer's captured announcements outrank the restarted node.
- **Sequence** counts announcements within one incarnation. Together,
  `(Incarnation, Sequence)` is the freshness watermark, compared
  lexicographically: an announcement is newer if its incarnation is
  larger, or the incarnation is equal and its sequence is larger.

## 2. Capacity

`New(max, ttl)` accepts 1..128 peers. The table rejects an identity
beyond the approved roster's bound with `ErrCapacity` — the closed group
is bounded by rejection, not by silently discarding an arbitrary member's
replay protection.

## 3. Expiry

A peer is live while `now - LastSeen < ttl`, where `now` is the local
receive clock supplied by the caller (tests inject it; no long sleeps).
Expiry means *no recently accepted observation* — it does not prove the
peer is dead; delay, restart and partition look the same. When a peer
expires it leaves the live view (`Expire` returns the sorted expired IDs)
but its **watermark is retained**: an old captured announcement must not
make an expired peer look live again, which is exactly what a stale
watermark would allow. Only an announcement with a genuinely newer
`(Incarnation, Sequence)` revives it.

The teaching lab uses heartbeat 1 s and expiry 4 s. That is a detection
delay with scheduling tolerance, not a hard real-time guarantee.

## 4. Advertised identity versus authenticated transport identity

These are different things and the table is fed both, in that order:

1. The **advertised identity** is the `ID` inside the announcement body.
   Untrusted input, exactly like an advertised address.
2. The **authenticated transport identity** comes from the Week 9 mTLS
   handshake on the 9444 peer listener: the verified client certificate's
   SPIFFE URI, `spiffe://cw2.local/<node-id>`, read with
   `security.PeerIDFromCert` from `r.TLS.PeerCertificates[0]`. The
   certificate was verified against the teaching CA before the request
   reached any handler; the URI inside it is what the CA signed.

`Accept(a Announcement, authenticatedID string, now time.Time)` requires
both, and `a.ID != authenticatedID` is `ErrIdentity`: an authenticated
node-b may not announce as node-c. The `authenticatedID` argument is
**never** populated from the JSON body — the adapter takes it from the
certificate the handshake verified, the same binding Week 9 applies to
peer events and gRPC requester IDs.

Third-party gossip is the remaining distinction: an address learned from
another node's advertisement is a *candidate*. A trusted A saying "B is
alive" is not a fresh authenticated observation of B; only a direct
verified connection to B may refresh B's `LastSeen` in the live view.

The same distinction applies when *dialling* a member: the advertised
address is not proof of identity. An authenticated node-b could
advertise `https://node-c:9444`; when this node dials it, TLS checks
that the server certificate carries the dialled name, and node-c's real
certificate would pass that check. So a connection to a member's
advertised address must additionally verify that the server certificate's
SPIFFE ID equals *that member's ID* — the dialled name proves the
endpoint, the URI identity proves the member. A fetch is never triggered
by an address alone.

## 5. Validation order and errors

Validation happens in a fixed order, and nothing mutates the table before
all of it passes — a rejected announcement must not poison the replay
cache or evict a valid member. Steps 1 and 3-6 are the table's own
checks; step 2 belongs to the adapter that calls it:

1. **Shape and bounds**: ID is a valid node ID (`config.ValidID`:
   1-32 characters of letters, digits, `-` or `_`), Address is a valid
   peer HTTPS origin (`config.ValidPeerOrigin`), Incarnation and Sequence
   are nonzero; a shape failure is `ErrInvalidAnnouncement`, so the
   adapter can tell a malformed announcement from identity or replay
   failures. The
   announcement body is bounded by the API's 4 KiB body limit
   (`httpapi.MaxBody`, tighter than the guide's 64 KiB suggestion), the
   announce response by 64 KiB, and a gossip response carries at most 32
   candidate addresses — an excessive message is rejected before parsing
   mutates anything.
2. **Enrolment** — the adapter's check (Task 10.3), not the table's:
   `Table` has no roster (`New(max, ttl)` takes only those, and `Accept`
   receives only the announcement, the authenticated ID and the time), so
   enrolment happens on the verified certificate's ID *before* `Accept`
   is called. The roster is the closed set of enrolled IDs (`node-a`,
   `node-b`, `node-c` in this lab), carried as an explicit allow-list in
   the node's configuration (a new `PEER_ROSTER` variable in Task 10.3,
   with those three as the default for the teaching Compose file); an
   unknown authenticated identity is refused at the door, never stored.
3. **Identity binding**: advertised ID equals the authenticated transport
   identity (`ErrIdentity`).
4. **Freshness**: only a *strictly newer* `(Incarnation, Sequence)` is
   accepted. An equal watermark is an identical replay and an older one
   is stale — both are `ErrReplay`, refresh nothing, and never revive an
   expired peer. This is the workbook's rule: a rejected replay must not
   refresh the freshness deadline, so an identical announcement two
   seconds after the first leaves `LastSeen` where it was and the peer
   expires at its original deadline. The supplied
   `TestMembershipReplayExpiryRestart` asserts exactly this.
5. **Capacity**: a new identity requires free capacity (`ErrCapacity`).
   Capacity counts *stored watermarks* — including expired peers — not
   only live members: the 128 bound is on retained replay protection,
   and counting only live peers would let expired identities accumulate
   without limit.
6. **Accept**: save the watermark *before* reporting success; the caller
   persists the detached watermark snapshot (`Watermarks()`) durably and
   `Restore()`s validated bounded watermarks before accepting network
   traffic — validated meaning at most `max` entries, IDs that pass
   `config.ValidID`, and nonzero incarnation and sequence, and the table
   must still be empty: Restore runs once at startup, so merging into a
   table that already holds watermarks could move one backwards and
   reopen the replay hole, or push past capacity; anything else rejects
   the whole snapshot. Restored watermarks never make a peer live —
   after a restart every peer must be observed again.

Node-local membership state (the durable incarnation counter and the
watermark snapshot) lives in `<data-dir>/.membership/`, a dot-directory
the file store never serves: Recover skips directories, and no stored
file name can collide with it, so a writer-token upload can never reset
the incarnation counter or the watermarks.

## 6. What survives a restart

| State | Survives | Why |
|---|---|---|
| Incarnation counter | Yes, incremented durably first | a restarted node must outrank its own past |
| Receive watermarks | Yes, per peer, bounded 128 | old announcements must not replay as fresh |
| Live membership view | No | a peer is live only while observed now |

The counter store itself fails closed: if the durable identity/counter
store is missing or corrupt at startup, the node does not start with a
guessed incarnation — it reports the fault. Incrementing an incarnation
at `math.MaxUint64` is an overflow the increment must detect rather than
wrap to zero (which would rank the node behind its own past).

## 7. Where this is enforced

The table: `internal/membership/table.go` (Task 10.2 implements
`Accept`, `Expire`, `Snapshot`, `Watermarks`, `Restore` against this
contract). The authenticated identity source:
`internal/security.PeerIDFromCert` on the 9444 listener. The adapter
(Task 10.3) is the only caller that may pass `authenticatedID`, and it
takes it from the request's verified client certificate — never from the
body. The acceptance tests in `internal/membership/contract_test.go`
cover the first announcement, newer sequence, identical replay, older
sequence, identity mismatch, expiry and larger-incarnation restart.
