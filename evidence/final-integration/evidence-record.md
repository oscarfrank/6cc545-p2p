# Final Integration Evidence Record

**Student:** 100862089
**Stage:** Final integration (integration guide Steps A-F)
**Repository:** see `repository.txt`
**Tag:** final-cw1 (commit hash in `repository.txt`)
**Go version:** go1.27.1
**OS:** darwin/arm64 (macOS)
**Run:** 2026-10-28, 13:34-13:36 WAT

## What was integrated

One Go application in `source/`, built on the supplied Week 1-5 scaffolds. The final integration commit adds:

- HTTP bound first in `app.Run`, before the supplied `Wire` starts TCP, UDP and gRPC. A busy HTTP port, the usual startup failure, stops the node before any other service answers (`TestBusyPortLeavesNothingBound`).
- Port tests: `TestBusyPortLeavesNothingBound` and `TestShutdownReleasesAllPorts`.
- `scripts/test-results.sh`, which writes `docs/test-results.txt`.
- The submission `README.md`, `docs/api-and-protocols.md` and the diagrams `docs/architecture.{svg,png}` and `docs/ipc-sequence.{svg,png}`.

## Correction (2026-10-30)

Steps B-F (`02`-`05`) were recorded on 2026-10-28 against commit `2bfc7ba`, from an earlier attempt at building this history; that commit is not in the submitted repository (see `implementation-log.md`). Step A was rerun on the final commit on 2026-10-30, and the README's two-node steps were repeated that day with the same results.

## Transcript summary

**Step A: clean build** (`01-clean-build.txt`, rerun on 2026-10-30 on the final commit, which is named in the file). A fresh clone in a temporary folder, so nothing untracked or uncommitted is included. `go mod verify` reports all modules verified. Build, the full test suite, `go vet` and `go test -race` all exit 0. The suite runs with a 180 s bound per package rather than the guide's 20 s, leaving room for slower machines.

**Step B: two distinct nodes** (`02-two-node-run.txt`). Both nodes run the same binary from their run scripts. `/healthz` answers `node-a` on 8081 and `node-b` on 8082. Each owns its own state: A was seeded with `alpha.txt`, B with `diagram.txt` and `notes.txt` (`04` and `05`, first line).

**Step C: REST and state.** A's status is set to `degraded`. The malformed body that follows is rejected with 400 `malformed_json`, and A still reports `degraded`, while B still reports `healthy`. Each node registers the other (201). Registering B at A again returns 409 `duplicate_peer`, and both registries are listed.

**Step D: both IPC transports.** TCP and UDP messages travel A→B (`tcp-1`, `udp-1`) and B→A (`tcp-b2a`, `udp-b2a`). Each ack names the receiver and echoes the request ID, and B's `/v1/messages` lists both of its messages. An oversized TCP frame (4268 bytes) is refused at once with `connection reset by peer`. A malformed UDP datagram is dropped, and the sender times out after 2 s. B's log gives the reason for each: `frame length out of range: 4268` and `json: malformed_json`. Cancellation is covered by `TestWeek04_CancelledClient` and `TestCancelUnblocksSend`, not by a live run.

**Step E: genuinely remote metadata.** A's `/v1/remote-files?peer_id=node-b` returns `node_id: node-b` with B's two files, the same as B's own `/v1/files`, and not A's `alpha.txt`. The reverse returns A's file through B. Both nodes log the gRPC call with `deadline_left=1.999s`.
- **B stopped:** A's remote call returns 503 `peer_unavailable` (A logs `connection refused`; the request took 604 µs), while A's own `/healthz` and `/v1/files` keep answering.
- **B restarted:** A still holds B's record, so the call succeeds again. B came back with `0 peers`, so A is registered at B again, and B's remote call to A works.

**Step F: stop and restart** (`03-stop-restart.txt`, `04`, `05`).
- **Occupied port:** a third node on A's HTTP address exits 1 with `listen HTTP 127.0.0.1:8081: ... bind: address already in use`.
- **Stop:** both nodes were then stopped with an interrupt (SIGINT, the signal Ctrl+C sends). Each logged `shutdown requested`, `tcp listener closed`, `udp socket closed` and `stopped, http listener closed`. These come from concurrent goroutines, so their order varies between stops. Afterwards HTTP no longer answers on either port (`curl` exit 7).
- **Restart:** both nodes started again on the same ports. Both `/healthz` answer and a TCP message to B is accepted, so every listener had been released. A's registry is empty again: state is in memory.

Node B was stopped three times in all: once in Step E, once in Step F, and once at the end, after the capture. Node A was stopped twice. Every stop has its full set of shutdown lines in the node's log.

## Acceptance matrix

| ID | Requirement | Evidence |
|---|---|---|
| CW1-AT1 | Clean build and full test transcript | `01-clean-build.txt`; `docs/test-results.txt` |
| CW1-AT2 | Health/status/peer methods, valid change, malformed/oversized/invalid rejection | `02` Steps B-C; `TestWeek01_Health`, `TestWeek01_HealthWrongMethod`, `TestWeek02_REST`, `TestWeek03_PeerAPI`, `TestWeek03_InvalidPeer`; `evidence/week02/04-api-run.txt` |
| CW1-AT3 | Validated models, duplicate policy, sorted copied snapshots, concurrent tests | `02` Step C (409); `TestWeek03_MetadataValidation`, `TestWeek03_Registry`, `TestWeek03_Catalog`, `TestWeek03_ConcurrentRegistry`, `TestRegistryConcurrentAddSameID`, `TestRegistryDuplicateKeepsOriginal`, `TestCatalogReplaceAndSnapshot`; `evidence/week03/04-fault-injection.txt` |
| CW1-AT4 | Two-process TCP/UDP, malformed/size failures, deadlines and listener cleanup | `02` Step D; `04`/`05` rejection and shutdown lines; `03` restart; `TestWeek04_*`; `evidence/week04/03-two-node-run.txt` |
| CW1-AT5 | Remote metadata through .proto, invalid request and unavailable/cancelled call | `02` Step E (200 both ways, 503 while B is down); `TestWeek05_RemoteList`, `TestWeek05_Unavailable`, `TestWeek05_Cancelled`, `TestRemoteFilesMapping`; `evidence/week05/04-rpc-run.txt` (`InvalidArgument`) |
| CW1-AT6 | One integrated application, distinct process configuration, startup and shutdown | `02` Step B; `03` (occupied port, stop, rebind); `04`/`05`; `TestWeek01_OccupiedPort`, `TestWeek01_CancelledLifecycle`, `TestBusyPortLeavesNothingBound`, `TestShutdownReleasesAllPorts`, `TestShutdownWithSilentConnection` |

All 26 supplied acceptance tests (`TestWeek01_*` to `TestWeek05_*` and `TestSmoke_*`) pass, as do the added tests.

## Limitations shown by this run

- Identity fields (`node_id`, `receiver`, `requester_id`, a peer's `id`) are unauthenticated claims. The successful remote call proves that something answered at B's address as `node-b`, not who it is. Nothing is encrypted.
- All state is in memory. Registrations are lost on restart and must be posted again (B's `0 peers` after its restart, and A's empty registry after Step F).
- A registered peer is a record, not a live check. A kept listing B while B was down.
- Every TCP message and every gRPC call opens a new connection.

## Evidence index

| File | Shows |
|---|---|
| `01-clean-build.txt` | Step A, rerun 2026-10-30: clean clone of the final commit; versions, `go mod verify`, build, tests, vet, race, with exit codes |
| `02-two-node-run.txt` | Steps B-E: identities, REST state and rejection, registration and the duplicate, TCP/UDP both ways with bad input, remote files both ways, B stopped (503) and restarted |
| `03-stop-restart.txt` | Step F: occupied-port failure, HTTP gone after the stop, restart on the same ports, state reset |
| `04-node-a-terminal.log` | Node A's own log, recorded through `tee` as it ran: requests, accepted messages, gRPC calls, the `Unavailable` error while B was down, and two full shutdowns and restarts |
| `05-node-b-terminal.log` | Node B's own log, recorded the same way: rejection reasons, gRPC calls with `deadline_left`, and three full shutdowns with two restarts |

Architecture: `docs/architecture.png`. Protocols: `docs/api-and-protocols.md` and `docs/ipc-sequence.png`.

## AI-use statement

No AI assistant was used for the final integration work on 2026-10-28. On 2026-10-30 Claude (Anthropic) reviewed the submission against the brief, reran the clean-clone build and tests that produced `01-clean-build.txt` and `docs/test-results.txt`, and drafted the corrections to this record. I checked the results.
