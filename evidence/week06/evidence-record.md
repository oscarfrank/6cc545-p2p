# Week 6 Evidence Record (CW2)

## CW2 evidence record (template fields)

**Student number:** 100862089
**Week and task:** Week 6, publish/subscribe events (Tasks 6.1-6.8)
**Immutable tag and full commit hash:** tag `week06`, on the final Week 6 commit, which changes documentation only (`docs/test-results.txt`); `git rev-parse week06^{commit}` prints its full hash. All code and evidence were produced from `07e49e333388e835ad16b6d9171b87f560b09a35`. No Week 6 commit after `07e49e3` changes any Go source.
**Date/time and timezone:** 16 November 2026, WAT (UTC+01:00). Final tests 08:48; live two-node run 21:04-21:08.
**OS, architecture, go version, CGO_ENABLED, C compiler:** macOS, darwin/arm64, go1.27.1, `CGO_ENABLED=1`, `CC=cc` (Apple clang 21.0.0), as recorded at the top of `05-tests.txt`.
**Docker/Compose versions and image digest where relevant:** not relevant; Week 6 uses no containers.
**Exact command and working directory:** every command is written in its transcript with its exit code. Tests were run in `source/`. For the live run, node A and node B were each started in their own terminal, the requests were sent from a third terminal, and Ctrl+C was used to stop node B, restart it, and stop both nodes at the end.
**Expected behaviour and requirement ID:**
- CW2-AT1: a `file.added` event reaches at least two subscribers. A slow or cancelled subscriber does not block the publisher. Closing the bus is safe.
- CW2-AT7: a failure (a peer that is down, a full queue, a shutdown) is bounded and reported, and doesn't hang the node.
- CW2-RT0: all CW1 behaviour and tests still pass.
**Observed output:** complete transcripts are listed in the evidence index below. Nothing in them is sensitive: no tokens, passwords or personal data.
**Pass / fail / not run and explanation:** pass.
- All 6 supplied acceptance tests pass, with and without `-race`.
- The full suite and `go test -race ./...` exit 0.
- Two checks were repeated to see that they stay stable: the join/leave test 100 times, and the forward and peer tests 20 times (`TestSlowPeerDoesNotBlockFilePosts`, `TestFileAddedReachesPeer`, `TestForwardToDownPeerIsBoundedAndDropped`).
- The live run matches every expected result.
**Interpretation and limit of what the test establishes:**
- "No races detected" means no races in the paths that were run. It does not prove there are none in every possible run.
- The live run shows one forward over loopback. It does not show behaviour under load, across machines, or with more than two nodes.
- `delivered` counts events accepted into a queue, not events that a consumer has finished processing.
**Failure correction and next action:** see "Failures found and corrected" below.
**AI/source acknowledgement:** see "AI-use statement" and "Sources" below.

## 1. What was built

- `internal/events/bus.go`:
  - `Subscribe` gives each subscriber its own bounded queue, with a receive-only channel and a `Cancel` method.
  - `Publish` validates the event and uses a non-blocking send to each matching subscriber. If one subscriber's queue is full, only that subscriber misses the event (drop-newest). `Publish` returns exact `Delivered` and `Dropped` counts, and `ErrClosed` after the bus is closed.
  - `Close` and `Cancel` are safe to call any number of times.
- `internal/events/bridge.go`:
  - `Forward`, `ForwardWith` and `ForwardFrom` send events onwards with a time limit on each try, a fixed number of tries and a pause between them; after the last try the event is dropped.
  - They stop when the context is cancelled or the bus closes.
- `POST /v1/files` (`httpapi.Files` and `Catalog.Add`):
  - registers file metadata;
  - publishes `file.added` only after the record has been stored.

  It is a metadata event: no file bytes are stored until Week 7.
- Three subscribers on `file.added`, wired in `internal/app/events.go`:
  - an event counter;
  - a structured logger, which never logs file contents;
  - the peer forwarder.
- `GET /v1/events/stats` shows ten counters.
- `POST /v1/peer/events` (`internal/app/forward.go`) is how node B receives events forwarded from node A. Every request is checked:
  - an unknown origin gets 403;
  - an event claiming to come from this node gets 400;
  - an event kind other than `file.added` gets 400;
  - a repeated `(origin, id)` among the last 256 seen gets 200 "duplicate" and is not published again.

  An accepted event is published locally as `peer.file.added`, which nothing forwards, so events can't loop.
- The bus is created once, in `wireEvents`, which `Wire` calls first. It is closed last, after the listeners have stopped.

## 2. Delivery guarantees and limitations

The full statement is in `docs/api-and-protocols.md`, section 11. In short:

- **Local delivery** is at most once per subscriber, in the order events were published. Nothing is retried. A full queue drops the newest event for that subscriber only. A stop loses whatever is still queued.
- **Network delivery** to a peer is at most once:
  - each try has its own deadline;
  - there are at most 3 tries, 200 ms apart;
  - after the third failure the event is dropped and counted in `forward_dropped`;
  - the receiver removes duplicates by `(origin, id)`.
- **Nothing is durable.** There is no replay after a restart, and the duplicate window is forgotten.
- **Peers share one try's deadline.** One worker sends to peers one after another, and every peer in that try uses the same deadline. A slow peer that uses the deadline up makes the peers after it fail in that try as well. The same order on all 3 tries can drop the event for every peer, not only delay them. With two nodes there is only one peer, so the live run cannot show this.
- **A 403 is retried.** A permanent refusal (403) is still tried 3 times: bounded, but wasted. `postEvent` treats every status other than 200 or 202 as a failure.
- **The origin is a claim, not authentication.** Anything that can reach the port can claim to be a registered node. Week 9 adds TLS and authentication.

## 3. Discussion

**Fan-out, not work-sharing.**
Every subscriber gets its own copy of each event. With work-sharing, subscribers would split the events between them. `TestFanOutIsNotWorkSharing` shows the difference.

**Synchronisation (Go memory model).**
One mutex protects the subscriber map and the closed flag.
- `Publish` does its non-blocking sends while holding that mutex.
- `Cancel` and `Close` close channels while holding the same mutex.

So a send and a close of the same channel can never overlap, and "send on closed channel" cannot happen. Because the send never blocks, holding the lock never means waiting for a consumer. A send on a channel happens before the matching receive completes, so a consumer always sees the whole `Event` value. Only the bus closes a subscriber channel.

**Events queued at `Cancel`.**
They stay readable. Once they have been read, the channel reports closed. I chose this because nothing that was already accepted is thrown away silently (`TestQueuedEventsReadableAfterCancelAndClose`).

**Local events compared with network delivery.**
- A local event is a function call inside one process. It cannot fail halfway: a subscriber's queue either accepts the event or drops it, at once.
- A network delivery can time out, be refused, or arrive twice. So it needs:
  - deadlines;
  - a fixed number of retries;
  - duplicate removal;
  - a check of who sent it;
  - a rule that stops events looping.

  None of that is needed inside one process.

**Replay and durability.**
Nothing is replayed, and the bus keeps no log. Replay would need:
- a stored, ordered log of events, with a sequence number for each node;
- each receiver storing the last sequence number it processed, so it could ask for what it missed.

That is out of scope this week. Instead:
- an event is only a prompt to look again;
- the stored state is the source of truth.

**Repairing missed events, and why this is not consensus.**
- If B misses an event, it can repair by comparing state: `GET /v1/remote-files?peer_id=node-a` fetches A's current catalogue over gRPC.
- That recovers from any lost message, because it doesn't depend on any single message arriving. Part 3 of the live run shows it: `week6-later.txt` was posted while B was down, and B still sees it after restarting.
- Week 10 makes this comparison periodic, so it happens without anyone asking.
- It is not consensus. Each node only learns what the other had at the moment it asked. Nothing makes all nodes agree on one order of changes, or on a winner when two files have the same name.

## 4. Failures found and corrected

- **Startup race (found in design review).** At first, `ForwardWith` subscribed inside its goroutine, so an event published straight after startup could be missed. `ForwardFrom` now takes a subscription made in advance, and `wireForwarding` subscribes before `Wire` returns.
- **Fault injection (`04-fault-injection.txt`).** Each fault was applied to a temporary copy of the code, never to the repository.
  - Fault A: `Close` did not empty the subscriber map. `TestCancelAfterCloseIsSafe` then panics with "close of closed channel".
  - Fault B: `Publish` had no `default` case in its `select`, so a full queue blocks. `TestFullQueueDropsNewestForThatSubscriberOnly` then reports that the publisher was blocked.

  The real code passes both tests.
- **Path redaction in `02-scaffold-import.txt`.** The `check-cw2.sh` output prints the module path from `go env GOMOD`, which contained my home folder. That one line was replaced with `<repo>/source/go.mod` after capture, for anonymous marking; nothing else in the transcript changed.
- **First live run discarded.** The first attempt stopped the nodes too quickly to leave readable shutdown logs, so it was discarded and redone. The run in `06-two-node-run.txt`, `07-node-a.log` and `08-node-b.log` was done by hand, in three terminals, with Ctrl+C. It runs from 21:04 to 21:08.
- **Next action:** Week 7 adds real file storage behind `POST /v1/files`. Week 10 turns the repair above into periodic reconciliation.

## 5. Evidence index

| File | Shows |
|---|---|
| `01-baseline.txt` | Before any Week 6 change, `HEAD` = `final-cw1` (`de1af0a`), and all CW1 tests pass |
| `02-scaffold-import.txt` | The scaffold, imported unchanged: smoke tests pass, and the acceptance tests fail at the TODOs, as expected |
| `04-fault-injection.txt` | Two faults, each caught by a test; the real code passes. (No `03` file was produced.) |
| `05-tests.txt` | On `07e49e3`, with no uncommitted changes: build, vet, events tests, acceptance with and without `-race`, the app/httpapi/state tests, join/leave ×100, forward and peer tests ×20, the full suite, and `-race ./...`. Every command exits 0 |
| `06-two-node-run.txt` | The live run with two nodes, in three parts. **Part 1:** a 201, then a 409 duplicate, then a 400 invalid file; both A's and B's stats; B fetches A's file list (`remote-files`); an unknown origin gets 403. **Part 2:** B stopped; A's post still returns 201; `forward_failed 3`, `forward_dropped 1`. **Part 3:** B restarted; its counters are back to 0; B's `remote-files` shows `week6-later.txt` |
| `07-node-a.log`, `08-node-b.log` | Each node's own log: the event lines, the forward and the drop, the gRPC calls, and a graceful shutdown each time, with `event bus closed` last |

## 6. Test results

- **Supplied acceptance tests (all pass):**
  - `TestTwoSubscribersAndTopics`
  - `TestSlowSubscriberDropsNewest`
  - `TestCancelAndCloseAreIdempotent`
  - `TestPublishCancelCloseConcurrent`
  - `TestInvalidEventRejected`
  - `TestForwardDeliversThenCancels`
- **My own tests** are in these files:
  - `internal/events/bus_test.go` (17)
  - `internal/events/bridge_test.go` (7)
  - `internal/app/events_test.go`
  - `internal/app/forward_test.go`
  - `internal/state/catalog_add_test.go`
  - `internal/httpapi/files_test.go`
- **Results:** `go vet` is clean. `go test -race ./...` passes. CW1 regression passes.

## Sources

- Go Authors (n.d.) *The Go Memory Model*. Available at: https://go.dev/ref/mem (Accessed: 16 November 2026).
- Go Authors (n.d.) *The Go Programming Language Specification: Close*. Available at: https://go.dev/ref/spec#Close (Accessed: 16 November 2026).
- Go Authors (n.d.) *Data Race Detector*. Available at: https://go.dev/doc/articles/race_detector (Accessed: 16 November 2026).
- Go Authors (n.d.) *Package context*. Available at: https://pkg.go.dev/context (Accessed: 16 November 2026).

## AI-use statement

AI assistance was used for research while working on Week 6: explaining workbook concepts (bounded subscriber queues, non-blocking sends, the Go memory model, loop prevention in event forwarding), suggesting test cases and edge conditions, and reviewing the documentation wording. All code changes were reviewed and verified by me. I ran the tests, and I ran the live two-node run in `06-two-node-run.txt`, `07-node-a.log` and `08-node-b.log` myself, in three terminals, stopping the nodes with Ctrl+C. I checked this record against that evidence before committing it.
