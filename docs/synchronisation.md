# Synchronisation policy (Week 10)

This is the deterministic conflict policy behind `syncstate.Compare`,
`syncstate.Plan` and the transfer wiring: how two nodes that hold
different bytes under the same filename decide, reproducibly, which
version survives.

## 1. The order

Records carry a logical `Version` and a `WriterID` (the node whose update
created that version). The order is `(Version, WriterID)`: versions
first; for equal versions, the writer IDs compare lexicographically. A
local update always takes the next version strictly above every version it
has observed (`syncstate.NextVersion`), never a wall-clock timestamp —
clocks differ across nodes and timestamps tie. The comparison is a pure
function of the two records, so reversing the arrival order cannot change
the winner, and every node that sees the same valid records chooses the
same winner.

The same writer and the same version must describe the same content. If
they disagree on size or digest, the records are an `ErrEquivocation`:
the conflicting evidence is kept as an error carrying the writer, version,
and both sizes and digests, never silently broken by comparing hashes.

## 2. What happens to a losing version

When a remote record wins, the loser's bytes on this node are **replaced
by the winner's through `Store.Put`** — the same atomic verified commit as
any upload. The losing bytes are not archived: **there is no conflict
archive in this baseline**. The consequence is deliberate and worth
stating plainly: **a concurrent, legitimate edit can be lost**. If node-a
and node-b both extend version 3 of a file, the tie is broken by writer
ID, and node-a's edit is discarded on every node that applies the rule —
even though it was a real write, not a fault.

The rule is kept anyway because it is **reproducible**: every node that
compares the same two records picks the same winner, so the network
converges on one state instead of oscillating. A conflict archive (keep
the loser under a side name) is a possible extension; the core rule must
remain deterministic, and the archive is not part of this baseline.

## 3. Equivocation quarantines the name, not the other names

An equivocation is always a local record against a remote one: two
records with the same name cannot coexist in one catalogue, because
duplicates are rejected before any comparison. It happens when a node
reuses a version — for example after losing its counter — and the two
copies reach different nodes.

`PlanWithConflicts` quarantines exactly that name: it is neither fetched
nor overwritten on either side, while **every other name keeps syncing** —
one bad file cannot stop the whole exchange between two nodes. The
quarantined pair is returned as evidence (writer, version, and both
sizes and digests, the same fields the error names), so the wiring can
report it. Nothing clears the quarantine on its own — neither copy can
win — until a **newer version of that name** is written by anyone (the
new version outranks both copies on every node), or an operator removes
the bad state on one side.

## 4. Bounds

`MaxRecordBytes` (1 MiB) matches the store's per-file limit: a record
whose bytes could never be stored would be planned every round and fail
every time. `MaxRecords` (1024) caps a catalogue exchange on both the
plan and the wire adapter. A record over the size bound, or a catalogue
over the record bound, is rejected before any comparison.

## 5. The wiring (Task 10.6)

The policy above runs on the 9444 peer channel, alongside announce:

- `GET /v1/peer/catalogue` — this node's versioned catalogue (JSON built
  from `syncstate.Versioned` records, bounded by `MaxRecords`; a record
  whose size or digest no longer matches what the store holds is skipped
  and logged rather than sent), and
  `GET /v1/peer/files/{name}` — one file's bytes, read through the
  Week 7 store so size and digest are re-verified on read. Both require
  a verified client certificate and enrolment on `PEER_ROSTER`, exactly
  like `/v1/peer/announce`.
- The sync loop runs on a ticker (3 s) and is woken early by every local
  commit, so an upload triggers a round without waiting. Each round
  visits the live members from the membership snapshot, fetches their
  catalogues, plans with `PlanWithConflicts`, and transfers the winners.
- Per-member TLS clients check, in `VerifyConnection`, that the server
  certificate's SPIFFE ID equals the member's ID — the dialling rule
  from the membership contract, which `transfer.Fetch` itself cannot
  apply.
- **Per-name commit ownership**: every name has one mutex, held across
  the recheck (the comparison is re-run against the *current* local
  record, not trusted from the plan), the verified fetch and the version
  commit. Local uploads take the same lock and the next version above the
  current one, so an earlier comparison cannot go stale at commit time and
  two nodes cannot fork a name's counter. The trade-off is per-name
  blocking: only same-name work serialises — different names transfer
  concurrently, bounded to 2 in flight. Network work never holds the
  registry, catalogue or membership locks.
- Quarantined pairs are logged (name, writer, version, both sizes and
  digests) — a quarantine is never silent.
- Repeated identical metadata plans nothing, so it fetches nothing and
  commits nothing: convergence is quiet, not chatty.
- **Retry and backoff**: a peer whose catalogue or transfers fail is
  backed off — 3 s for the first failure, then doubling up to a 30 s cap
  (3, 6, 12, 24, 30, ...), resetting on the next success. A backed-off
  peer is not dialled at all until its delay elapses, so a dead peer
  costs one attempt per backoff step, not one per tick.
- **Completion events**: a synced commit publishes one `file.synced`
  event on the local bus — its own kind, and forwarders listen only to
  `file.added`, so a completion never bounces between nodes. An inbound
  `peer.file.added` wakes the loop, so a peer's new file is fetched
  without waiting for the ticker. The event-triggered half is real
  because the sync loop feeds the forwarder's registry from membership: a
  peer that answers its catalogue is registered with its 9444 address,
  so local `file.added` events are forwarded to it and arrive on the peer
  as `peer.file.added`, waking its round.
- **Startup reconcile**: before network traffic, every file in the store
  is compared with its version record. A file with no record, or whose
  bytes no longer match its record, is recorded as a local write — next
  version, this node as writer — so bytes and records cannot drift apart
  forever while peers see the identical old record and never fetch.
- Cancellation stops the loop; in-flight exchanges are bounded by their
  own deadlines.
