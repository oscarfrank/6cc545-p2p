# Week 9 Evidence Record (CW2)

## CW2 evidence record (template fields)

**Student number:** 100862089
**Week and task:** Week 9, secure services (Tasks 9.1-9.9)
**Immutable tag and full commit hash:** tag `week09`, on the final Week 9 commit, which regenerates `docs/test-results.txt` only; `git rev-parse week09^{commit}` prints its full hash. Evidence provenance, file by file: `01-baseline.txt` at the week08 tag; `02-scaffold-import.txt` at the scaffold-import commit (security package, devcert/devtoken, compose.secure.yaml, jwt/v5 v5.3.1 pinned); `03-certificates.txt` at `80a21d2` (Task 9.2); `04-security-tests.txt` and `05-secure-network.txt` at `f91f8e2` (the Task 9.6 commit — the code state the runs executed); `06-secrets-and-logs.txt` at `4a7e59f` (the rejection-logging commit: the HEAD on the page is the commit that produced its log lines); `07-clean-clone.txt` at `cb0c8cf`.
**Date/time and timezone:** 24 November 2026, sittings from 10:21 (baseline) to 20:18 (clean-clone check) WAT, each transcript carrying its own `date`, UTC+01:00. Container log lines are in UTC, one hour behind WAT; each such transcript says so in its header.
**OS, architecture, go version:** macOS, darwin/arm64, go1.27.1 on the host; the Docker image pins `golang:1.27.3-bookworm` and both build targets run the suite on the image's Go, so the checkpoint does not depend on the host toolchain (`07-clean-clone.txt` re-checks the whole tree on a fresh clone).
**Docker/Compose versions:** Docker 29.7.2, Docker Compose v5.4.0 (as recorded in Week 8's 03; unchanged).
**Configuration:** the committed `compose.secure.yaml` at the submission root is the secure deployment this record refers to; `docs/threat-model.md` is the operation-to-role-and-identity matrix; `docs/deployment.md` Section 4 is the secure profile and credential-regeneration runbook; the README carries the inherited-local-mode statement.
**Exact command and working directory:** every command appears in its transcript with its exit code. Compose commands run from the submission root; Go commands from `source/`. Files 03-07 were captured by a script that runs each command in its own subshell, which each file's header states. Where a capture was re-run, the standing file's header says what the replaced attempt got wrong.
**Expected behaviour and requirement IDs:**
- CW2-AT4 (secure services): TLS on the client API, mTLS gRPC with per-call token checks and certificate identity binding, and a mandatory-mTLS peer listener; the secure Compose profile runs the actual node.
- CW2-RT0: all CW1 and Weeks 6-8 behaviour still passes (01 baseline, 04 plain suite, 07 clean clone).
**Observed output:** complete transcripts are listed in the evidence index below. Nothing in them is sensitive: tokens live in shell variables and key files' contents never print; a JWT would start with `eyJ`, which the no-leak grep in 06 covers.
**Pass / fail / not run and explanation:** pass.
- The workbook's three security commands exit 0, and the four named rejection tests show `--- PASS` under `-v` (`04`).
- The network sitting shows the workbook's core requirement over the wire: an authorised writer upload answers HTTP 201; the comparable reader PUT answers HTTP 403 and the store is provably unchanged (catalogue and `ls /data`); no token answers HTTP 401; plaintext HTTP to the TLS port gets Go's dedicated 400; the in-network probe without a client certificate fails the 9444 handshake; dialling without the CA is curl rejecting the server (exit 60).
- Certificate identity between containers: node-a registered on node-b by Compose DNS name, a reader's `/v1/remote-files` on node-b returns node-a's file over the mTLS gRPC call with the verified identity bound to the requester; a writer's upload is then accepted inbound by node-b over 9444 (`inbound_accepted` reaches 1).
- Secrets and logs: nothing under `secrets/` is tracked or built into the image; each node's mounts are its own key, the shared signing key and the public CA, with `ca.key` never mounted; rejection log lines carry node, operation and a reason category, and the no-leak grep (including `eyJ` and the uploaded body text) prints 0.
- A clean clone of `origin/cw2` passes gofmt, `go mod verify`, vet, and the plain, acceptance and race suites (eight commands, all exit 0).
**Interpretation and limit of what the tests establish:**
- Certificate trust is not authorisation: mTLS proves the peer holds a key the teaching CA signed; the application then checks the certificate's SPIFFE identity against the claimed/requested identity and the token's role for the operation. Both are needed, and the mismatch cases are tested at each layer.
- The peer-events route moved to 9444 in secure mode, so no plaintext or token-only peer route remains there. In local teaching mode (no `JWT_KEY_FILE`) the node deliberately keeps the Week 6-8 regression scope: peer events stay on the client mux, the forwarder dials plain HTTP, and the CW1 `rpcclient` stays plaintext. The inherited-local-mode statement in the README lists every endpoint kept that way.
- `PEER_HTTP_ADVERTISE` and the https form of `PEER_SEEDS` are validated but not yet read — Week 10's membership gossip consumes them; peers are still registered by hand at the peer's 9444 address. The integration guide's peer file-content transfer (step 6) has no endpoint yet: nodes exchange catalogue metadata only.
- The shared HS256 key is mounted into every node, so a compromised container can mint any role; the CA signing key stays host-only. A node-key file leaked alone impersonates one node until expiry. This is the strongest argument for the teaching-lab boundary in `docs/threat-model.md`.
- Rejection log lines name the reason category, never the token or the library's error text; the request path is logged escaped, so a `%0A` cannot forge a line (tested, including fault-injection of each fix).
**Failure correction and next action:** see "Failures found and corrected" below.
**AI/source acknowledgement:** see the AI-use statement and Sources below.

## 1. Discussion questions (workbook section 7)

**Why a token can be correctly signed but still unsuitable.** A valid signature only proves the holder of the shared key signed exactly these claims. Suitability is everything the validator checks afterwards: the algorithm must be the pinned HS256 (an HS384 token is validly signed and still refused — the library's allow-list, no alg=none), the issuer and audience must be the expected ones, the expiry must exist and not have passed, the not-before must be behind the clock, the subject must be non-empty, and the role must be recognised and sufficient for the operation. A reader token on a write route is the clearest case: perfectly signed, correctly issued, and still 403, because permission is not implied by authenticity.

**What mTLS proves and what the application must check afterward.** The handshake proves the peer holds the private key of a certificate that chains to the shared teaching CA, with the dialled name among its SANs, at TLS 1.2 or better. It proves nothing about *which* node is acting or what it may do: that is the application's job after the handshake. This node reads the certificate's SPIFFE URI (`spiffe://cw2.local/<id>`) and binds it to the claimed identity — the event's origin on 9444, the `requester_id` on gRPC — refusing on mismatch, and then checks the per-call token's role. Certificate trust is transport-layer authentication; authorisation is the checks on top.

**What would be lost with InsecureSkipVerify.** The client would lose server authentication: it could no longer know that the peer answering at the dialled address is the node it named, only that *something* answered. An impostor at that address could then harvest the caller's forwarded bearer token, and the certificate identity binding — the whole point of the URI SAN — would compare against a certificate the client never verified. Server-name verification is why `ClientTLS` pins the dialled host and `InsecureSkipVerify` is never set; the TLS tests pin that policy.

**A leaked shared signing key versus a leaked five-minute reader token.** The reader token is the small loss: read-only, self-expiring in five minutes, useless for writes and dead without any action. The signing key is the large one: whoever holds it can mint any role — writer included — for as long as the key stays in service, on every node that trusts it, and nothing in the tokens themselves can detect it. That is why `jwt.key` is mounted read-only from a private host directory, why the threat model keeps the teaching CA's signing key off the nodes entirely, and why rotation (delete `secrets/`, re-run devcert, restart) is the runbook's answer to a suspected leak.

## 2. Failures found and corrected

- **A misspelled required role would have granted readers write access.** The first `Require` checked only that a reader was refused for `"writer"`, so `""`, `"Writer"` or `"writter"` accepted a reader token. Required roles are now validated at `Require` construction, so a typo stops the node at startup.
- **The plain suite missed no-expiry and wrong-issuer tokens** (only the acceptance contract caught them); both cases, plus alg=none, were added to the plain rejection test.
- **The peer listener served plaintext**: `http.Server.Serve` ignores a `TLSConfig` field, so 9444 answered plain HTTP while its handler believed it was mTLS. The listener itself is wrapped now, the same way as the client API; the test caught it as "server gave HTTP response to HTTPS client".
- **`/v1/remote-files` forwarded the token with `Bearer` twice** (its own prefix plus `Fetch`'s), so every forwarded credential failed validation at the peer with Unauthenticated. Fixed by forwarding the raw token, and covered by the two-node remote-files test.
- **The gRPC identity check was skipped when no client certificate was present** — reachable with `JWT_KEY_FILE` set but no `SECURITY_MODE`. With a validator set, a call without a verified certificate is now refused outright.
- **Outbound forwarding over 9444 had no test** until the two-node test waited for `inbound_accepted` to reach 1 on the receiving node.
- **A `PEER_HTTP_ADDR` equal to HTTP or gRPC only failed at bind time**, half-started; it is a `Validate` error now.
- **A `%0A` in a request path could forge a log line** (both the request-ID line and the new auth-reject line logged the decoded path). Both log `EscapedPath`, each fix was fault-injected to prove the tests catch it, and two Authorization headers are logged as `malformed`, never `missing`.
- **The logger-capture test corrupted the global logger** (`log.SetOutput(nil)` leaves a nil writer, panicking the next test); restored to `os.Stderr`.
- **Evidence capture flaws, each corrected in the standing file's header:** the scaffold-import capture recorded a pipe's exit status instead of the command's; the first network sitting recorded a trailing `echo`'s exit (a failed curl showed `[exit 0]`) and its second take printed bodies without status codes; its healthcheck wait stopped at the first healthy node while `ps` still showed three starting; the first 04 re-capture ran `go test` from the repo root; and the first 06 recorded a HEAD that did not contain the logging code its own lines came from — the code was committed first and the capture re-run at that commit.
- **Path redactions.** The Go transcripts run from `source/` and the Docker sittings from the repo root; no personal paths appear. Tokens are generated into shell variables and never printed; private keys never print anywhere.

## 3. Evidence index

| File | Shows |
|---|---|
| `01-baseline.txt` | At the week08 tag: build, vet, full suite, acceptance and race all exit 0 before any Week 9 change |
| `02-scaffold-import.txt` | The scaffold imported: smoke passes, the five security acceptance contracts fail at the TODOs, full suite still green; jwt/v5 v5.3.1 pinned and verified |
| `03-certificates.txt` | devcert output and openssl inspection: CA `CA:TRUE` with cert-sign usage, node SANs/EKUs, chain verification, the trust matrix (host, Compose DNS, in-container probe) — no private key printed |
| `04-security-tests.txt` | The workbook's three security commands (plain, acceptance, race) all exit 0; the four named rejection tests PASS under `-v`; my wiring tests by name |
| `05-secure-network.txt` | The secure Compose deployment: three healthy nodes (`up --wait`); authorised 201, reader 403 with the store provably unchanged, 401 without a token; cross-container certificate identity over Compose DNS names; forwarding accepted inbound over 9444; plaintext-to-TLS 400; the 9444 probe refused without a client certificate; curl exit 60 without the CA |
| `06-secrets-and-logs.txt` | Git and image exclusion of `secrets/`; no key material tracked anywhere; the compose secrets block and both nodes' `/run/secrets` (no `ca.key`); rejection log lines with node, operation, reason; the forged-path curl with `%0A` staying escaped; the no-leak grep (incl. `eyJ` and the body text) printing 0 |
| `07-clean-clone.txt` | A fresh clone of `origin/cw2`: `go mod verify`, gofmt, vet, plain, acceptance and race all exit 0 |

## Sources

- Go standard library, crypto/tls [R1]. https://pkg.go.dev/crypto/tls
- IETF, RFC 8725 JSON Web Token Best Current Practices [R2]. https://www.rfc-editor.org/rfc/rfc8725
- golang-jwt, Parsing and Validating a JWT [R3]. https://golang-jwt.github.io/jwt/usage/parse/
- gRPC, Authentication [R4]. https://grpc.io/docs/guides/auth/
- gRPC, Deadlines [R5]. https://grpc.io/docs/guides/deadlines/
- Docker, Manage secrets securely in Docker Compose [R6]. https://docs.docker.com/compose/how-tos/use-secrets/

## AI-use statement

An AI assistant (Claude Code) was used to research TLS, JWT and gRPC concepts from the workbook, review code and documentation, and suggest tests and fault injections. Its review found the required-role typo that would have granted readers write access, the missing no-expiry and wrong-issuer plain-suite cases, the alg=none case, the doubled Bearer prefix in the token forwarding, the no-certificate skip path, the missing outbound-forwarding and port-clash tests, the `%0A` log-forgery gap, the two-header category gap, and several evidence-capture flaws (the pipe-exit, trailing-echo and status-code captures, the premature healthy claim, the HEAD ordering); all code, tests, documentation and evidence are my own work, the AI made no edits, and I ran every command in the transcripts myself. Affected parts: `internal/security`, `internal/app`, `internal/rpcfiles`, `internal/httpapi`, `internal/config`, `cmd/devcert`/`devtoken` and the Week 9 evidence. The full statement for the week is in `implementation-log.md`.
