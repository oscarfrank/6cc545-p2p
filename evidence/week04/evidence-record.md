# Week 4 Evidence Record

**Student:** 100862089
**Week:** 4 — TCP and UDP messaging
**Repository:** see `repository.txt`
**Tag:** week04
**Commit:** 042cd28 (tagged commit; implementation in 57d612e and db5e5cc)
**Go version:** go1.27.1
**OS:** darwin/arm64 (macOS)

## What was built

- `internal/strictjson`: shared JSON decoding policy extracted from `httpapi`, used by both REST and IPC
- `internal/ipc`: TCP framing (4-byte big-endian length + JSON), UDP datagrams
- The supplied `ServeTCP`, `ServeUDP`, `SendTCP` and `SendUDP` stubs implemented: concurrent TCP handlers (cap 32), one deadline per exchange, sockets closed on cancellation, logged rejection reasons, a callback that may be nil; acks built and checked with the supplied `makeAck` and `checkAck`
- The supplied `ipcclient` sends one valid message and prints the ack as JSON; `cmd/ipcraw` (an addition) sends a file's bytes unchecked for the bad-input cases
- The supplied `state.Inbox` keeps the 20 most recent accepted messages, oldest first
- `GET /v1/messages` (supplied handler in `stage.go`): a JSON array of those messages

## TCP vs UDP comparison

**Reliability.** TCP detects oversized frames at the receiver: the length prefix is checked before allocation, and a frame over 4096 bytes triggers a close that the sender sees as `connection reset`. UDP has no such signal — the receiver drops an oversized datagram silently, and the sender sees only a timeout after 2 seconds. Malformed JSON behaves the same way: TCP closes the connection (sender sees `EOF`), UDP drops the datagram (sender times out).

**Ordering.** TCP delivers bytes in the order they were written. The protocol uses one request frame and one ack frame per connection, so ordering between separate connections is not needed. UDP makes no ordering promise, but the design sidesteps this with one message per datagram and one ack per exchange.

**Framing.** TCP is a byte stream — one `Read` is not one message. The protocol prepends a 4-byte big-endian length, reads the header with `io.ReadFull`, checks the length before allocating, then reads exactly that many bytes. UDP preserves datagram boundaries, so no length prefix is needed. However, the receiver must read into a 4097-byte buffer to detect truncation: a 4096-byte buffer would cause the OS to silently truncate an oversized datagram.

**Overhead.** On loopback, TCP round trips averaged ~248 µs, of which ~195 µs was the connection setup (dial + close). UDP round trips averaged ~323 µs. The third TCP dial-only run failed with "can't assign requested address" — ephemeral-port exhaustion. The two earlier dial runs alone report over 12,000 connections (plus their warm-up rounds), each leaving the client's port in TIME_WAIT for about 30 seconds on macOS, so the free port range ran out. This is direct evidence that a new connection per message will not scale. CW2 should reuse TCP connections. UDP's slower loopback time was not investigated further.

## Design choices

- **One deadline per exchange**, not per read. The client sets a deadline on its own socket for the whole exchange (earlier of the caller's context deadline and `-timeout`). The server applies `-timeout` per TCP connection. A per-read deadline would let a slow peer trickle bytes forever.
- **No retry.** A timeout or error is returned to the caller. The inbox does not de-duplicate by `request_id`, so a blind retry after a lost ack could store the message twice.
- **32-handler TCP cap.** Connections over the cap are closed immediately rather than queued, preventing a flood of slow clients from exhausting resources.
- **Version field.** Every message has `"version": 1`. Version 2 is rejected with a connection close rather than being misread — this makes a protocol mismatch immediately visible instead of silently misinterpreting fields.
- **Strict JSON on the socket.** IPC reuses the same `strictjson` decoder as HTTP: one object, no duplicate or unknown keys, nothing after it. Malformed or non-conforming messages are rejected the same way on all transports.

See `ipc-sequence.png` in this folder for the exchange diagram with every failure point. The full written protocol contract is added to `docs/api-and-protocols.md` at the final integration.

## Limitations

- The message's `node_id` and the ack's `receiver` are claims, not authenticated. The ack correlates a request ID, but does not verify who sent it.
- No retry or de-duplication. A lost ack means the sender cannot know if the message was stored.
- A new TCP connection per message. CW2 should consider persistent connections.
- Loopback measurements are not network benchmarks.
- The supplied inbox keeps only 20 entries and records no transport, arrival time or count of dropped messages.

## Sources

- Eddy, W. (ed.) (2022) *Transmission Control Protocol (TCP)*. RFC 9293. Internet Engineering Task Force. Available at: https://www.rfc-editor.org/rfc/rfc9293 (Accessed: 22 October 2026).
- Postel, J. (1980) *User Datagram Protocol*. RFC 768. Internet Engineering Task Force. Available at: https://www.rfc-editor.org/rfc/rfc768 (Accessed: 22 October 2026).
- Go Authors (n.d.) *Package net*. Available at: https://pkg.go.dev/net (Accessed: 22 October 2026).
- Go Authors (n.d.) *Package context*. Available at: https://pkg.go.dev/context (Accessed: 22 October 2026).

## Evidence index

| File | Shows |
|---|---|
| `01-baseline.txt` | Untouched Week 4 scaffold: the supplied Week 4 tests fail at the TODOs |
| `02-tests.txt` | IPC, state and strictjson tests verbose, `go vet`, full suite and `go test -race` with exit codes |
| `03-two-node-run.txt` | TCP/UDP round trips A↔B, both inboxes, malformed/version-2/oversized input rejected on both transports, B's inbox unchanged, B stopped → sends fail fast with `connection refused`, B restarted on the same ports |
| `04-benchmark.txt` | `go test -bench` (3 runs): loopback TCP vs UDP round trips; the third dial-only run fails with port exhaustion |
| `05-node-b-terminal.log` | Node B's own log, recorded as it ran: the accepted messages and each rejection reason, with ports matching the client side in `03`, and the restart. It has no shutdown lines: node B was stopped and restarted at the script's pauses by a helper script, not with Ctrl+C. The node runs its graceful shutdown, and logs it, only on Ctrl+C (SIGINT), so no shutdown lines were written. (This sentence was corrected at the final integration.) The restart on the same ports shows B's listeners were released |
| `ipc-sequence.{svg,png}` | The exchange step by step, with what happens when each step fails |

## Test results

All Week 1-3 regression tests pass.

Supplied Week 4 tests (all pass): `TestWeek04_RoundTrips`, `TestWeek04_CancelledClient`, `TestWeek04_ServerRejectsOversizeTCP`, `TestWeek04_UDPDropAndDeadline`, `TestWeek04_FrameFragmentation`, `TestWeek04_FrameLimits`, `TestWeek04_InvalidMessage`.

Own tests:
- Protocol: `TestMessageValidationCases`, `TestReceiveRejects`, `TestWorstCaseEncodingFitsLimit`, `TestFrameLengthCheckedFirst`, `TestIncompleteFrames`, `TestWriteFrameStuckWriter`, `TestAckMustMatchRequest`
- Network: `TestRoundTripsStoreTheMessage`, `TestConcurrentTCPClients`
- Failures: `TestOversizedTCPFrameKeepsListener`, `TestUnsupportedVersionOverTCP`, `TestMalformedUDPKeepsSocket`, `TestOversizedUDPDatagram`, `TestServerTimesOutIncompleteFrame`, `TestUnavailableServiceIsBounded`, `TestCancelUnblocksSend`, `TestCallerDeadlineIsRespected`, `TestShutdownWithStalledClient`, `TestConnectionCap`, `TestForgedUDPAckRejected`
- Inbox and decoding: `TestInboxKeepsMostRecent`, `TestInboxConcurrentRecords`, `TestDecodeLabels`

`go vet`: clean. `go test -race`: clean.

## AI-use statement

An AI assistant was used to explain TCP framing and UDP datagram semantics, suggest failure-test cases (slowloris, forged ack, connection cap), and help draft comments and this evidence record. All code changes were verified by running the tests, vet, race detector, and the live messaging runs recorded in the evidence files.