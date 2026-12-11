# CW2 Technical Report — Secure Peer-to-Peer Distributed File Sharing

Student number: 100862089

## 1. Executive summary and evolution from CW1

CW2 asked for a secure, containerised, three-node peer-to-peer file-sharing service on the CW1 foundation. The submitted system is one Go binary run as three Docker Compose services, each with its own volume and identity. A writer uploads a file through an HTTPS client API guarded by JWT roles. A forwarded `file.added` event and the catalogue sync loop tell the other nodes about it. They fetch the bytes over a mutually authenticated peer channel and commit them after size and SHA-256 checks. Conflicting writes resolve by a deterministic (Version, WriterID) order every node applies identically. The design was shaped by the teaching-laboratory boundary (one host, Compose DNS, a private CA), the fixed technology set (Go, gRPC, Docker, TLS, JWT), and the CW1 code.

The most important changes since CW1 were architectural. CW1's two loopback processes trusted every claim a client posted. Peer records were unverified, IDs were strings, and cross-node contact was limited to manual TCP and UDP probes and one gRPC fetch. CW2 turned those claims into verified facts. Identity is now a certificate's SPIFFE URI, operations are role-checked, membership is authenticated and replay-protected, and file state converges through a documented deterministic policy instead of manual registration.

## 2. Components and distributed architecture

Figure 1 (docs/architecture.png): the final three-node architecture — each node's three listeners, the membership and synchronisation components, and the authenticated peer channel.

Each node is one process from one multi-stage-built image, so three services run byte-identical code (Figure 1). A node owns three listeners. The client API on 8443 is HTTPS and JWT-gated, while the gRPC metadata service on 9443 uses mTLS with per-call token checks. The peer HTTPS listener on 9444 requires client certificates and carries announcement gossip, the synchronisation channel and peer events. Node-local state is private to each volume: the verified store under `/data`, the membership watermarks and incarnation counter under `.membership/`, and the version records under `.sync/`. These are dot-directories whose names the file-name validator cannot accept, so no upload can corrupt them.

All configuration is external, with flags over environment over defaults. `flag.Visit` distinguishes explicitly-set flags, so precedence is observable. The Compose file wires the three services on one network with distinct identities (`spiffe://cw2.local/node-a` and so on), host-published ports 8441-8443, and per-node volumes. No secret is committed. `devcert` regenerates the teaching CA and node certificates locally, and the CA key is not mounted into any node.

Lifecycle is bounded at both ends. Startup serves `/healthz` immediately while wiring, including storage recovery, runs. `/readyz` and every other route answer 503 `not_ready` until wiring finishes, so clients get a clear signal instead of a half-wired answer. Shutdown drains in reverse order on SIGTERM. Workers and listeners stop inside the Compose grace period, and the synchronisation loop cancels in-flight exchanges. The seed set matters only for first contact. After convergence every node knows every peer directly, so no node is a coordinator. The demonstration shows this when the bootstrap node stops, and again when it returns and catches up on the file written while it was down (evidence/week10/03-sync-demo.txt).

## 3. Indirect communication, concurrency and storage

Node-internal communication uses a local publish/subscribe bus with bounded queues. Each subscriber owns its channel and topic filter. Publishing is non-blocking and counts a drop, so a slow or cancelled consumer applies back-pressure to itself only. The Week 6 tests pin that a stalled subscriber drops events while the publisher keeps working. An external broker such as NATS would add persistence and fan-out, but also a process to deploy and secure when all components already live in one binary. I kept the in-process bus because it keeps the failure model to one process.

A committed upload publishes `file.added`. The forwarder delivers it to the peers in the registry over 9444 with three bounded attempts and no idle connections. The receiving node re-publishes it as `peer.file.added` and does not forward it onward, so events cannot bounce between nodes. A duplicate filter drops repeats by origin and event ID, because every forward retry reaches every live peer. In the three-node demonstration, node-c's bootstrap note reached node-a three times as forward retries landed. One was kept and two were counted as duplicates in `/v1/events/stats` (AT1; evidence/week10/03-sync-demo.txt).

Concurrency discipline is simple by choice: goroutines and channels for lifecycle, one mutex per shared structure, and one per-name commit-ownership lock spanning the synchronisation path. An upload streams through a staging file, is checked against its claimed size and SHA-256, and is moved into place by rename. Readers see either the old file or the new one, not a partial write. The catalogue is updated inside the same commit critical section, so it cannot advertise a version the store does not hold. Reads re-verify on the way out. Recovery after restart re-measures the bytes on disk, so the created-versus-replaced fact comes from the disk itself rather than memory. Bounded bodies cap the cost of any single request: 4 KiB announcements, 1 MiB files, a 1 MiB read bound on the catalogue response, and a separate record-count limit. Failure cleanup follows the same rule. A cancelled or truncated transfer leaves the prior file intact, and nothing of the new version reaches the store, the version records or the served catalogue.

## 4. Security and threat model

The assets are the stored files and their version records, the membership state, the identity and signing material, and service availability. The full model is in docs/threat-model.md. This section summarises the decisions and their standards: TLS with a 1.2 minimum, where Go prefers 1.3 by default, on every route (Rescorla, 2018); X.509 certificates (Cooper et al., 2008) carrying SPIFFE-style URI identities (SPIFFE Project, no date); and JWT bearer authentication (Jones et al., 2015; golang-jwt maintainers, no date), following the best-current-practice guidance of Sheffer et al. (2020) on issuer, audience, expiry and a pinned algorithm.

Identity is always the verified certificate's SPIFFE URI, never a JSON field. The announce endpoint binds it to the claimed announcement, and the gRPC service binds it to the claimed requester. Outbound per-member clients check it in `VerifyConnection` before trusting a fetch target. Roles are `reader` and `writer`. Missing or invalid credentials get 401 with `WWW-Authenticate` (Fielding et al., 2022), and a valid credential without permission gets 403. The middleware validates the required role at construction time, so a misspelled role fails at wiring rather than at request time (TestRequireRejectsUnknownRoleAtConstruction; docs/test-results.txt). The CA's signing key stays host-only. Each node mounts only its own certificate and key, the shared signing key, and the public CA (Docker, no date). Validation is strict: bounded bodies, strict JSON decoding, name validation, and digest-format checks before any comparison. Rejection logging names node, operation and reason category, never the credential. Request paths log escaped, so a `%0A` in a URL cannot forge a log line (evidence/week09/06-secrets-and-logs.txt), and each rule has a test (implementation-log.md).

The main trade-off I made is HS256's shared signing key. Any compromised node can mint writer tokens for every node, which is the strongest residual risk. I recorded it instead of fixing it. EdDSA or RS256 would separate issuers from verifiers through a per-node private signing key, with public keys distributed alongside the CA material. For a three-node teaching lab I judged that not worth a key per node, a rotation procedure and larger tokens. Nothing ties a record's `WriterID` to the peer that advertises it, and versions are unsigned. A trusted-but-misbehaving peer can make its bytes win any name by advertising a higher version. Every node still converges on the same winner, but the winner is the attacker's choice. Local mode keeps CW1's unverified-claim semantics on purpose, so the documented secure profile, not local mode, is the assessed surface.

## 5. Peer discovery, transfer and synchronisation

Membership is announcement-based. Nodes heartbeat every peer they know directly. Epidemic gossip (Demers et al., 1987) instead picks a random partner each round, and only the indirect discovery here, where a node learns of new peers from the replies it receives, resembles it. Each announcement carries a durable incarnation and per-incarnation sequence. A receiver accepts only a strictly newer `(Incarnation, Sequence)` watermark, so a replayed or older captured announcement refreshes nothing, and an expired peer stays expired at its original deadline. That is why the watermark survives expiry: an old message cannot resurrect a dead peer. A restarting node increments and persists its incarnation before announcing. Enrolment is a closed roster checked on the verified certificate identity, and bodies, candidates and handlers are all bounded.

Metadata exchange and file transfer run over authenticated channels. The catalogue is a versioned record list (size, SHA-256, version, writer) served on 9444. A record whose bytes the store no longer holds is skipped. A fetch validates the destination against the live membership view, refuses redirects, and streams through the verified store under exact size and digest. Any short body, digest mismatch, cancellation or non-200 fails the transfer and leaves the prior file intact (AT6; evidence/week10/03-sync-demo.txt).

Records order by `(Version, WriterID)`: versions first, then writer IDs lexicographically for equal versions, never wall-clock, following Lamport's argument that ordering must come from the events themselves (Lamport, 1978). Equal writer and version with different bytes is equivocation. The plan quarantines that name only, so every other name keeps syncing, and only a newer version or an operator clears it. A losing version's bytes are replaced by the winner's through the verified commit. I chose this rule over version vectors or CRDTs (Shapiro et al., 2011), which would preserve concurrent edits, because they cost per-name metadata that grows with the writer set and a harder merge path. Raft would give strong consistency, but it elects a leader and loses availability when a node is down, and the no-coordinator design avoids exactly that. Both peers served the write at the first poll, 44 ms after the write, so the real propagation was somewhere under 44 ms. The simultaneous conflict settled on the same winner, re-read unchanged ten seconds later (03-sync-demo.txt). The sync workers hold each name's commit-ownership lock from recheck to commit, so an earlier comparison cannot go stale. Work is bounded: two transfers in flight, 3-to-30 s backoff, and identical metadata re-delivered plans nothing.

## 6. Testing, resilience and evidence

Unit tests cover the contracts with injected clocks rather than sleeps. Integration tests drive the real wiring: real nodes with generated certificates, the two-node convergence test and the three-node demonstration. Supplied acceptance tests run under a build tag, joined by race runs in the supported environment (Go Project, no date), clean across all packages (evidence/week10/05-clean-clone.txt).

Planted faults are recorded in the implementation log with the catching test, re-run to prove they fail without it. Review found real bugs too. The sync worker's constructor never assigned its registry, so no events flowed between peers although the documentation said they did; it was caught in the third review round and given an observable convergence test.

The shutdown test taught me what a passing test does not prove. It showed the worker stops when its context is cancelled. A review then planted a fault that left the worker running after node shutdown, and the whole suite still passed, because no test checked that the peer stopped receiving catalogue requests. I recorded the wiring as untested rather than claiming the test covered it, and fixed a hang risk by giving the test's receive a timeout.

The failure-and-recovery set covers the workbook's cases: stopped peer, expired membership, restart, replay, invalid role, untrusted certificate, corrupted and truncated transfer, shutdown under load, asserting bounded completion and state preservation (AT7; evidence/week10/04-failure-recovery.txt and the acceptance matrix). The new version stays out of the store, the version records and the served catalogue; the previous version keeps being served (section 3). The CW1 regression suite still runs in every pass (RT0).

Health and readiness endpoints separate liveness from wiring, `/v1/events/stats` exposes the duplicate-filter counters, `/v1/membership` shows the live view, and log lines carry `node=` and `reason=` pairs. Transcripts carry their capture commit, timestamps and exit codes, and name which attempt was replaced, including a first take on an expired CA. The matrix (evidence/final-acceptance/acceptance-matrix.md) maps every requirement to its tests and transcripts, re-verified from a clean clone.

## 7. Critical evaluation and future work

Consistency is the strongest limitation, and I chose it. The system is eventual, not consensus. Convergence depends on eventual communication, and the deterministic rule trades a conflict archive away, so a concurrent legitimate edit can be lost. As section 2 showed, a stopped bootstrap neither partitions the rest nor loses data on its return.

Scalability is bounded by design choices that fit a teaching lab: the closed roster, the shared HS256 key, per-name locks that serialise same-name work, and full-mesh heartbeats. SWIM-style randomised probing would carry this beyond a handful of nodes (Das et al., 2002). The teaching CA lives about a week and must be rotated before any live demonstration. Compose on one host suits a demonstration, not production.

If I changed one thing first, it would be asymmetric signing, to separate issuer from verifiers. It costs a key per node and a rotation procedure in the runbook. Signed versions would close the trusted-peer-wins-any-name residual, at the cost of a signature on every version record and verification in the comparison path. A conflict archive would stop discarding legitimate edits, and delta transfer would help large files.

## References

- Cooper, D., Santesson, S., Farrell, S., Boeyen, S., Housley, R. and Polk, W. (2008) Internet X.509 Public Key Infrastructure Certificate and Certificate Revocation List (CRL) Profile. RFC 5280. IETF. Available at: https://www.rfc-editor.org/rfc/rfc5280 (Accessed: 24 November 2026).

- Das, A., Gupta, I. and Motivala, A. (2002) 'SWIM: Scalable weakly-consistent infection-style process group membership protocol', Proceedings of the 2002 International Conference on Dependable Systems and Networks (DSN 2002), pp. 303-312. doi: 10.1109/DSN.2002.1028914.

- Demers, A., Greene, D., Hauser, C., Irish, W., Larson, J., Shenker, S., Sturgis, H., Swinehart, D. and Terry, D. (1987) 'Epidemic algorithms for replicated database maintenance', Proceedings of the sixth annual ACM Symposium on Principles of Distributed Computing, Vancouver, August 1987. ACM, pp. 1-12.

- Docker (no date) Manage secrets securely in Docker Compose. Available at: https://docs.docker.com/compose/how-tos/use-secrets/ (Accessed: 24 November 2026).

- Fielding, R., Nottingham, M. and Reschke, J. (eds.) (2022) HTTP Semantics. RFC 9110. IETF. Available at: https://www.rfc-editor.org/rfc/rfc9110 (Accessed: 24 November 2026).

- Go Project (no date) Data Race Detector. Available at: https://go.dev/doc/articles/race_detector (Accessed: 1 December 2026).

- golang-jwt maintainers (no date) Parsing and Validating a JWT. Available at: https://golang-jwt.github.io/jwt/usage/parse/ (Accessed: 24 November 2026).

- Jones, M., Bradley, J. and Sakimura, N. (2015) JSON Web Token (JWT). RFC 7519. IETF. Available at: https://www.rfc-editor.org/rfc/rfc7519 (Accessed: 24 November 2026).

- Lamport, L. (1978) 'Time, clocks, and the ordering of events in a distributed system', Communications of the ACM, 21(7), pp. 558-565.

- Rescorla, E. (2018) The Transport Layer Security (TLS) Protocol Version 1.3. RFC 8446. IETF. Available at: https://www.rfc-editor.org/rfc/rfc8446 (Accessed: 24 November 2026).

- Shapiro, M., Preguiça, N., Baquero, C. and Zawirski, M. (2011) 'A comprehensive study of Convergent and Commutative Replicated Data Types', INRIA Research Report RR-7506. Inria. Available at: https://inria.hal.science/inria-00555588 (Accessed: 24 November 2026).

- Sheffer, Y., Hardt, D. and Jones, M. (2020) JSON Web Token Best Current Practices. BCP 225. RFC 8725. IETF. Available at: https://www.rfc-editor.org/rfc/rfc8725 (Accessed: 24 November 2026).

- SPIFFE Project (no date) The SPIFFE Identity and Verifiable Identity Document. Available at: https://github.com/spiffe/spiffe/blob/main/standards/SPIFFE-ID.md (Accessed: 24 November 2026).

## Appendix: AI-use statement

An AI assistant (Claude Code) was used to research workbook concepts, review code and documentation, and suggest tests and fault injections throughout CW2. This report was also reviewed with the same assistant for structure, factual accuracy and style, as feedback only; the rewriting is mine. The assistant also ran verification on separate scratch copies of the repository, doing planted-fault checks and clean-clone test runs, never on my repository. I re-ran every evidence capture and test myself. All code, tests, documentation, evidence runs and this report are my own work; the assistant made no edits. The week-by-week detail, including which review findings were acted on, is in `implementation-log.md`.
