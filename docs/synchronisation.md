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
