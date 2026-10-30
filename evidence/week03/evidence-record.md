# Week 3 Evidence Record

**Student:** 100862089
**Week:** 3 — Model state and protect shared data
**Repository:** see `repository.txt`
**Tag:** week03
**Commit:** 5e00c09 (tagged commit; implementation in 9301016)
**Go version:** go1.27.1
**OS:** darwin/arm64 (macOS)

## What was built

- `model.Peer` and `model.FileMetadata` with field-level validation
- `state.Registry`: concurrency-safe peer storage with `sync.RWMutex`, atomic check-and-insert
- `state.Catalog`: all-or-nothing file metadata replacement, sorted snapshots
- Seed loading uses the supplied `loadSeed` in `internal/app/stage.go` (64 KiB cap), which hands the records to `Catalog.Replace`
- The models, registry, catalogue and peer handler are written inside the supplied stubs (`model.go`, `registry.go`, `catalog.go`, `peers.go`); additions: server-set `recorded_unix`, refusing a node as its own peer (`SetSelf`), and `GET /v1/peers/{id}`
- `POST /v1/peers` (201 with Location), `GET /v1/peers` (a JSON array sorted by id), `GET /v1/peers/{id}`
- `GET /v1/files` (supplied handler: a JSON array sorted by name)

## Shared-state boundaries

Each node process has its own state. The supplied wiring (`base` in `internal/app/stage.go`) creates one `Status`, one `Registry` and one `Catalog` per process. Handlers never access the internal maps or slices directly — they call methods (`Add`, `Snapshot`, `Get`) that own the locking. Each object has its own `sync.RWMutex`: writers take the exclusive lock, readers copy under the read lock. No network I/O happens while a lock is held.

A's registry is A's local information about what it has been told. Recording B in A does not create an entry in B, does not contact B, and does not establish that B is online. Two processes can have identical types while holding different values.

See `evidence/week03/architecture-week03.png` for the ownership diagram.

## Fault injection and what the race detector can establish

`go test -race` instruments execution to detect conflicting memory accesses encountered during the run. A clean run is useful evidence but not a proof that all possible executions are race-free.

The fault-injection experiment (`04-fault-injection.txt`) demonstrates this. After splitting the registry's existence check from its insertion (RLock for check, sleep 10ms, Lock for insert, with the test's wins counter using `atomic.Int32` so it doesn't race), `-race` reports no data race — every memory access goes through a lock. But all 64 concurrent writers report success, breaking the invariant that exactly one Add should succeed. The supplied `TestWeek03_ConcurrentRegistry` still passes with the bug, because its writers use different IDs; only the same-ID test catches it. Without the sleep, the bug is hit only by chance: in this run it was caught in one of 20 runs (`wins=5`). The correct code holds one write lock across both the check and the insertion, making them atomic.

## Key findings

- **wins++ test bug.** The original `TestRegistryConcurrentAddSameID` used a bare `wins++` without synchronisation. When the registry lock was split, multiple goroutines raced on the counter itself. Worse: racing increments can be lost — two or more successes could increment the counter but only one would take effect, so the test could pass when it should fail. Fixed with `atomic.Int32` before this checkpoint.

- **Seed metadata checked against the bytes.** An earlier version had seed records whose sizes and hashes did not match their files. The supplied seeds are correct, and `TestSeedFixturesMatchFiles` now loads them through the supplied `loadSeed` and checks every size and SHA-256 against the files in `testdata/node-a/` and `testdata/node-b/`.

- **Copy in, copy out.** Returning a slice shares its backing array with the caller. `Registry.Snapshot` and `Catalog.Snapshot` both allocate a new slice and copy entries before releasing the lock. `Catalog.Replace` copies the candidate list before validating and sorting it, so the caller cannot reach the catalogue by mutating its input slice later.

## Limitations

- A peer's `status` field is a recorded claim (`unknown`, `online`, `offline`), not a connectivity measurement. No heartbeat or gossip mechanism exists in CW1. A peer record for B persists in A even after B stops.
- A valid SHA-256 hash string does not prove that this node has received, authenticated or verified the file bytes. File metadata describes a file; it is not the file.
- The catalogue is populated once at startup and is read-only over HTTP in CW1.
- No TTL or expiry on peer records. CW2 will need this.
- Only loopback addresses; no TLS or authentication.

## Sources

- Go Authors (n.d.) *Package sync*. Available at: https://pkg.go.dev/sync (Accessed: 22 October 2026).
- Go Authors (n.d.) *Data race detector*. Available at: https://go.dev/doc/articles/race_detector (Accessed: 22 October 2026).
- Go Authors (n.d.) *Package encoding/json*. Available at: https://pkg.go.dev/encoding/json (Accessed: 22 October 2026).

## Evidence index

| File | Shows |
|---|---|
| `01-baseline.txt` | Untouched Week 3 scaffold: the supplied Week 3 tests fail at the TODOs |
| `02-tests.txt` | Week 3 tests verbose, `go vet`, full suite and `go test -race` with exit codes |
| `03-peer-file-run.txt` | Multiple peers (sorted listing), 201 with Location header, rejections (self, bad status, non-loopback), separate file catalogues per node, B's registry unchanged by A |
| `04-fault-injection.txt` | Three runs in a temporary copy: correct code passes; split lock with a 10ms gap: supplied test passes, same-ID test fails (64 wins), no data race; split lock without the gap: caught in one of 20 runs (`wins=5`) |
| `architecture-week03.{svg,png}` | Component ownership diagram: one copy per process, no shared memory |

## Test results

All Week 1-2 regression tests pass.

Supplied Week 3 tests (all pass): `TestWeek03_MetadataValidation`, `TestWeek03_Registry`, `TestWeek03_ConcurrentRegistry`, `TestWeek03_InvalidPeer`, `TestWeek03_Catalog`, `TestWeek03_PeerAPI`.

Own tests:
- `TestPeerValidationCases`: 6 invalid + valid cases (including IPv6 loopback)
- `TestFileValidationCases`: invalid names, sizes, hashes and timestamps (slash, backslash, dot, dotdot, NUL, too long, etc.)
- `TestRegistryEmptySnapshotIsNotNil`, `TestRegistryDuplicateKeepsOriginal`, `TestRegistryRejectsSelf`, `TestRegistrySetsRecordedTime`
- `TestRegistryConcurrentAddSameID`: 64 writers on one ID → exactly 1 success and 63 duplicates
- `TestCatalogReplaceAndSnapshot`, `TestCatalogRejectsDuplicateNames`, `TestCatalogPreservesOldDataOnBadReplace`
- `TestSeedFixturesMatchFiles`, `TestBadSeedLeavesCatalogueEmpty` (app package, through the supplied `loadSeed`)
- `TestPeersHTTPContract`, `TestPeerRecordedInADoesNotReachB`

`go vet`: clean. `go test -race`: clean.

## AI-use statement

An AI assistant was used to explain the shared-state model (ownership, RWMutex, atomic check-and-insert), suggest the fault-injection experiment design, and help draft comments and this evidence record. All code changes were verified by running the tests, vet, race detector, and the live peer/file runs recorded in the evidence files.