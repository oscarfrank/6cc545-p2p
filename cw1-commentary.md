# 6CC545 CW1 Technical Commentary

**Distributed Service Foundation and Remote Invocation Prototype**
Student number: 100862089 · Repository tag: `final-cw1`

## 1. Problem, scope and requirements

CW1 builds the foundation of a peer-to-peer file-sharing service: two independently configured Go processes on one machine, each owning its identity, listeners and state, which expose a JSON REST interface, exchange bounded TCP and UDP messages, and obtain each other's file metadata through gRPC. The constraints set the boundary: loopback addresses only, synthetic metadata, manually recorded peers, and no TLS, authentication, containers or discovery — those belong to CW2. Success is defined as observable behaviour: every interface needs positive and negative tests, failures must be bounded and a marker must be able to reproduce the two-node flow from the README.

## 2. Architecture and platform choice

The design follows the supplied scaffolds: signatures, wiring, fixtures and response shapes are kept as given, except for the additions below. `config` validates syntax only, leaving binding to `app.Run` and avoiding a check-then-bind race. `app.Run` binds HTTP first; the supplied `Wire` in `stage.go` then creates the state objects once and starts TCP, UDP and gRPC. A busy HTTP port stops the node before anything else starts (`TestBusyPortLeavesNothingBound`). Transports (`httpapi`, `ipc`, `rpcfiles`) depend on `state` and `model`, not the reverse; the one exception is that `state.Inbox` imports `ipc.Message`. Each rule is written once: peer and file validation serve HTTP and gRPC alike, and one strict JSON decoder serves both HTTP and IPC. My own additions include binding HTTP first, the `strictjson` package (one decoding policy for both transports), and the identity check on remote files (a wrong registry address gets 502, not another node's files).

Go suits this workload: goroutines, `context`, and a standard library covering HTTP, sockets and race detection. A plausible alternative is Java with Spring Boot, offering richer frameworks and mature observability but hiding lifecycle inside a container and needing a heavier runtime. Go's explicitness made lifecycle testable: tests confirm ports release on shutdown.

## 3. REST and state design

Each URL names one resource: simulated status, the node's peer registry, its file catalogue, its message inbox, and a remote-files adapter. A status POST returns 200 because it replaces an existing representation; creating a peer returns 201 with `Location`, and a duplicate returns 409 rather than overwriting (Fielding et al., 2022). Every error is `{"error": label}` with a stable label.

Requests pass a fixed pipeline before any state changes: media type, a 4 KiB limit enforced while reading, single-object shape, duplicate and unknown keys, field types, then domain rules. Tests check stored state after every rejection. A boundary test showed `encoding/json` keeps duplicate keys and matches names with Unicode case folding, so a key-scan was added.

Each state object has its own mutex; the registry checks for and inserts an ID in one critical section and returns sorted copies. A fault-injection experiment that split the check from the insert let multiple concurrent writers "succeed" while `go test -race` stayed silent: the detector finds unsynchronised access, not atomicity errors (Go Authors, n.d.a).

## 4. TCP, UDP and gRPC

TCP is a byte stream (Eddy, 2022), so each message carries a 4-byte length read with `io.ReadFull`. UDP keeps datagram boundaries (Postel, 1980), so each message is one datagram read into a 4097-byte buffer. Both use one deadline and close sockets on cancellation.

The live run shows the difference. An oversized TCP frame is refused at once: the sender sees `connection reset by peer` within milliseconds. The same bad input over UDP is dropped silently, and the sender only finds out when its 2-second deadline expires — UDP gives no delivery signal. On loopback, a TCP round trip averaged about 248 µs, of which roughly 195 µs was opening and closing the connection; UDP averaged about 323 µs. These are loopback figures, not network performance. The third dial-only run failed with `can't assign requested address` because each closed connection holds its port in TIME_WAIT, and the earlier runs had used up the free ephemeral ports. Per-message connections will not scale; CW2 should reuse them.

gRPC replaces this hand-built machinery with a contract: Protocol Buffers fix field types and numbers (Google, n.d.), generated stubs remove framing code, deadlines travel with the call, and failures carry structured codes (gRPC Authors, n.d.a; n.d.b). Against REST/JSON it is stricter and more compact but opaque to curl and dependent on generation tooling, so REST remains the better human-facing interface. As Coulouris et al. (2012) note, a remote call has failure modes a local one does not. Node A's `/v1/remote-files` looks B up in A's registry, calls B's `ListFiles` with the HTTP request's context, checks the reply claims to be node-b, and maps `Unavailable`, `DeadlineExceeded` and `InvalidArgument` to 503, 504 and 400.

## 5. Testing and failure evidence

All 26 supplied acceptance tests pass, together with my own tests, under the race detector. Tests check invariants, not just status codes: rejected requests leave state unchanged, exactly one concurrent duplicate succeeds, snapshots never alias storage, and an empty remote catalogue is a success while every RPC failure is an error.

After splitting the registry's check from its insert (with a 10 ms gap between them), the supplied `TestWeek03_ConcurrentRegistry` still passed, because it uses different IDs. Only my same-ID test caught it: all 64 goroutines reported success when exactly one should have won. Without the gap, the bug was caught in only 1 of 20 runs. A passing test proves only what it actually exercises.

A shutdown race was reproduced reliably: a connection with no request yet is not idle to `http.Server.Shutdown`, and the drain budget equalled the `ReadHeaderTimeout` that eventually closes it (Go Authors, n.d.b). Doubling the budget fixed it. The old budget fails 5/5 runs with a 500ms timeout.

## 6. Critical evaluation and CW2 handoff

The prototype is a sound but deliberately trusting foundation. Identities are unverified claims and traffic is plaintext; peers are recorded by hand and never expire; state lives in memory; there are no retries or de-duplication; and each TCP message and RPC opens a new connection. Some limits are inherited from the supplied code: the inbox records no transport or arrival time, and the seed loader ignores unknown fields. CW2 can build on clear seams: TLS and mutual TLS on gRPC and peer channels, with JWT on REST; gossip over the existing UDP path, using `recorded_unix` for expiry; catalogue changes published as events; and verified file transfer reusing the SHA-256 metadata.

## References

Coulouris, G., Dollimore, J., Kindberg, T. and Blair, G. (2012) *Distributed systems: concepts and design*. 5th edn. Boston: Addison-Wesley.

Eddy, W. (ed.) (2022) *Transmission Control Protocol (TCP)*. RFC 9293. Internet Engineering Task Force. Available at: https://www.rfc-editor.org/rfc/rfc9293 (Accessed: 23 October 2026).

Fielding, R., Nottingham, M. and Reschke, J. (eds.) (2022) *HTTP semantics*. RFC 9110. Internet Engineering Task Force. Available at: https://www.rfc-editor.org/rfc/rfc9110 (Accessed: 23 October 2026).

Go Authors (n.d.a) *Data race detector*. Available at: https://go.dev/doc/articles/race_detector (Accessed: 23 October 2026).

Go Authors (n.d.b) *Package net/http*. Available at: https://pkg.go.dev/net/http (Accessed: 23 October 2026).

Google (n.d.) *Language guide (proto 3)*. Available at: https://protobuf.dev/programming-guides/proto3/ (Accessed: 23 October 2026).

gRPC Authors (n.d.a) *Deadlines*. Available at: https://grpc.io/docs/guides/deadlines/ (Accessed: 23 October 2026).

gRPC Authors (n.d.b) *Status codes and their use in gRPC*. Available at: https://grpc.github.io/grpc/core/md_doc_statuscodes.html (Accessed: 23 October 2026).

Postel, J. (1980) *User Datagram Protocol*. RFC 768. Internet Engineering Task Force. Available at: https://www.rfc-editor.org/rfc/rfc768 (Accessed: 23 October 2026).

## Acknowledgements

The module supplied a scaffold for each of Weeks 1-5; each is imported unchanged in its own commit, so the diff to the next commit shows my implementation. gRPC (Apache-2.0) and Protocol Buffers (BSD-3-Clause) are third-party libraries; `files.pb.go` and `files_grpc.pb.go` are generated. Every change was checked by running the tests, the race detector, and live two-node runs.

## AI-use statement

During Weeks 2-4 I used an AI assistant to explain concepts in the workbooks, suggest edge cases and failure tests, and help draft code comments and evidence text, as recorded in each week's evidence record; I did not use one in Week 1, Week 5 or the final integration. While preparing this submission on 30 October 2026, I used Claude (Anthropic) to check the submission against the brief, run the build and tests on a clean clone, and draft documentation fixes: adding the RFC 9293 and RFC 768 citations to Section 4, removing an uncited reference, writing this statement, completing the implementation log, and exporting this commentary to PDF. The analysis, design decisions and Go code are my own, and I checked every suggested change against my implementation and test results. The repository history was created after the work was done; see the note in `implementation-log.md`.
