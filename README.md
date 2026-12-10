# 6CC545: Distributed P2P Node (CW1 + CW2)

Student number: 100862089 · Branch: `cw2` · CW1 tag: `final-cw1` · CW2 checkpoint: `week10`

A Go node for the 6CC545 peer-to-peer file-sharing project. CW1 (Weeks 1-5) built the foundation: each node is a separate process with its own ID, loopback addresses and state; two nodes expose a JSON REST interface, exchange bounded TCP and UDP messages, and fetch each other's file metadata over gRPC. CW2 (Weeks 6-10) extends it week by week: Week 6 added the publish/subscribe event bus with node-to-node forwarding; Week 7, verified file storage and content upload; Week 8, the containerised three-node deployment with persistence and clean shutdown; Week 9, the secure profile — TLS client API, mTLS gRPC with certificate identity binding, the 9444 peer listener and JWT roles; Week 10, membership gossip, deterministic file reconciliation and bounded synchronisation workers. This README is the entry point: everything below runs from the `week10` tag on the `cw2` branch. The deployment to assess is the secure three-node profile — the runbook is under "Secure three-node runbook" below.

**Note on the history.** For CW1 (`final-cw1` and earlier) I did not commit while I worked; I created that history near the end and set each commit's date to when I believe that week's work was done, so the CW1 weekly tags are not real-time checkpoints. The module leader has been told. From Week 6 (CW2) onward I commit as I work, on the `cw2` branch, and tag each checkpoint (`week06`, …) when its evidence is complete. Details are in `implementation-log.md`.

## Prerequisites

- Go 1.23 or newer (developed and tested with go1.27.1 on macOS arm64)
- Docker and Docker Compose for the deployment profiles (developed and tested with Docker 29.7.2, Compose v5.4.0)
- Git
- Network access the first time, so Go can download the pinned modules (gRPC v1.75.1, protobuf v1.36.6)
- `protoc` only to regenerate the gRPC bindings; the generated files are committed (see `source/DEPENDENCIES.md`)

## Build and test

From `source/`:

```sh
go build ./...
go test ./... -count=1 -timeout 60s
go vet ./...
go test -tags acceptance ./... -count=1 -timeout 60s
go test -race -tags acceptance ./... -count=1 -timeout 120s
go mod verify
```

`sh scripts/test-results.sh` runs all six and writes the output, with the Go version and commit, to `docs/test-results.txt`. The supplied acceptance tests are the `TestWeek0N_*` and `TestSmoke_*` tests and, from Week 6, the supplied event-bus acceptance tests in `internal/events`; from Week 8 the storage recovery contract, from Week 9 the JWT, TLS and middleware contracts in `internal/security`, and from Week 10 the membership, transfer and syncstate contracts. The tagged sets run only with `-tags acceptance`. Every other test is an addition.

## Run two nodes

From `source/`, one terminal each:

```sh
sh scripts/run-node-a.sh
```

```sh
sh scripts/run-node-b.sh
```

| Node | HTTP | TCP | UDP | gRPC | Seed |
|---|---|---|---|---|---|
| node-a | 127.0.0.1:8081 | 127.0.0.1:7001 | 127.0.0.1:7101 | 127.0.0.1:9091 | `testdata/node-a-files.json` (alpha.txt) |
| node-b | 127.0.0.1:8082 | 127.0.0.1:7002 | 127.0.0.1:7102 | 127.0.0.1:9092 | `testdata/node-b-files.json` (diagram.txt, notes.txt) |

PowerShell equivalents are `./scripts/run-node-a.ps1` and `./scripts/run-node-b.ps1`. Each script builds `bin/node` and runs it in the foreground. Node A and node B each own a separate storage directory (`data/node-a`, `data/node-b`, git-ignored): one process owns one root, and a mutex in one process cannot coordinate another writing to the same directory. Each node logs `state ready`, then one `ready` line per listener.

## Exercise every interface

From a third terminal in `source/`:

```sh
# Liveness and the two identities
go run ./cmd/request -url http://127.0.0.1:8081/healthz
go run ./cmd/request -url http://127.0.0.1:8082/healthz

# REST state: a valid change, then a rejected one that leaves it unchanged
go run ./cmd/request -url http://127.0.0.1:8081/v1/status -method POST -file testdata/status-degraded.json
go run ./cmd/request -url http://127.0.0.1:8081/v1/status -method POST -file testdata/status-invalid.json -expect 400
go run ./cmd/request -url http://127.0.0.1:8081/v1/status

# Peers (registries are in memory: register again after a restart) and files
go run ./cmd/request -url http://127.0.0.1:8081/v1/peers -method POST -file testdata/peer-b.json -expect 201
go run ./cmd/request -url http://127.0.0.1:8082/v1/peers -method POST -file testdata/peer-a.json -expect 201
go run ./cmd/request -url http://127.0.0.1:8081/v1/peers -method POST -file testdata/peer-b.json -expect 409
go run ./cmd/request -url http://127.0.0.1:8081/v1/files
go run ./cmd/request -url http://127.0.0.1:8082/v1/files

# TCP and UDP (the ack is printed as JSON), then B's inbox
go run ./cmd/ipcclient -network tcp -target 127.0.0.1:7002 -id node-a -request tcp-1
go run ./cmd/ipcclient -network udp -target 127.0.0.1:7102 -id node-a -request udp-1
go run ./cmd/request -url http://127.0.0.1:8082/v1/messages

# Bad socket input: rejected, with the reason in the receiving node's log
go run ./cmd/ipcraw -network tcp -target 127.0.0.1:7002 -file testdata/ipc-oversized.json
go run ./cmd/ipcraw -network udp -target 127.0.0.1:7102 -file testdata/ipc-malformed.json

# gRPC: B's files through A, and the reverse; B's own list for comparison
go run ./cmd/request -url "http://127.0.0.1:8081/v1/remote-files?peer_id=node-b"
go run ./cmd/request -url "http://127.0.0.1:8082/v1/remote-files?peer_id=node-a"
go run ./cmd/rpcclient -target 127.0.0.1:9092

# Week 7: upload real content on A, see the event reach B, read it back
# The size and digest are claims: compute them from the fixture's bytes.
shasum -a 256 testdata/week7-content.txt
go run ./cmd/request -url http://127.0.0.1:8081/v1/files/week7.txt -method PUT -file testdata/week7-content.txt -type application/octet-stream -header 'X-File-Size: 17' -header 'X-File-SHA256: 62f1356c1a4ff4f5797d89d85eeb90c4c02a10a47d9a045a31cb0b7bfc689c06' -expect 201
# (-expect 201 holds for the first upload of a name; a repeat on the same
# node replaces it and answers 200, so the tool exits nonzero the second time)
go run ./cmd/request -url http://127.0.0.1:8081/v1/events/stats
go run ./cmd/request -url http://127.0.0.1:8082/v1/events/stats
go run ./cmd/request -url http://127.0.0.1:8081/v1/files/week7.txt
```

A's stats show `forward_sent: 1`; B's show `inbound_accepted: 1`; B's log has a `consumer=peer-logger` line; and the last command prints the fixture's bytes back with `X-File-Size` and `X-File-SHA256` headers. A failed claim — the same upload with a digest of anything else — answers 409 `integrity_mismatch` and publishes no event: `file.added` follows a verified commit, never precedes it.

Stop node B and repeat the first `remote-files` request: it answers `503 peer_unavailable` within the timeout while A's own `/healthz` and `/v1/files` keep working. Restart B and it succeeds again.

## API summary

| Request | Status | Body |
|---|---|---|
| `GET /healthz` | 200 | `{"node_id":"<id>","status":"ok"}` |
| `GET /v1/status` | 200 | `{"status":"healthy"}` (initial) |
| `POST /v1/status` with `{"status":"degraded"}` | 200 | `{"status":"degraded"}` |
| `GET /v1/peers` | 200 | array of peers sorted by `id` |
| `POST /v1/peers` | 201/409/400 | stored peer / `duplicate_peer` / `invalid_<field>` |
| `GET /v1/peers/{id}` | 200/404 | peer / `peer_not_found` |
| `GET /v1/files` | 200 | array of file metadata sorted by `name` |
| `PUT /v1/files/{name}` + `X-File-Size`, `X-File-SHA256` | 201/200/400/409/413/503 | stored record after a verified commit (201 created, 200 replaced) / `invalid_name`, `invalid_claim`, `unreadable_body`, `request_cancelled` / `integrity_mismatch` / `file_too_large` / `storage_disabled` |
| `GET /v1/files/{name}` | 200/400/404/500/503 | the committed bytes with `X-File-Size` and `X-File-SHA256` / `invalid_name` / `file_not_found` / `storage_integrity` / `storage_disabled` |
| `GET /v1/events/stats` | 200 | ten counts; see section 11 of `docs/api-and-protocols.md` |
| `POST /v1/peer/events` | 202/200/400/403 | `{"status":"accepted"}` / `{"status":"duplicate"}` / error label (node-to-node; see section 11) |
| `GET /v1/messages` | 200 | array of the 20 most recent accepted socket messages |
| `GET /v1/remote-files?peer_id=<id>` | 200/400/404/409/502/503/504 | `{"node_id":"<peer>","files":[...]}` over gRPC |

Every response carries `X-Request-ID`, and the node logs one line per request. Full contracts, limits and error labels: `docs/api-and-protocols.md`. Architecture: `docs/architecture.png`. Socket sequence and failure points: `docs/ipc-sequence.png`.

## Stop and clean up

Press Ctrl+C in each node terminal. The node logs `shutdown requested`, `tcp listener closed`, `udp socket closed` and `stopped, http listener closed`, then exits 0, and every port can be bound again at once. Remove built binaries with `rm -rf source/bin`.

## Source layout

| Path | Contents |
|---|---|
| `cmd/node` | Node entry point: flags, Ctrl+C handling (supplied) |
| `cmd/request`, `cmd/ipcclient` | Supplied HTTP and TCP/UDP probes |
| `cmd/ipcraw`, `cmd/rpcclient` | Additions: send unchecked socket bytes; call `ListFiles` directly |
| `api/files/v1` | Supplied `files.proto` and the code generated from it |
| `internal/config` | Flag parsing (supplied) and validation |
| `internal/app` | Lifecycle (`app.go`), the supplied wiring (`stage.go`), `events.go` (bus and consumers) and `forward.go` (node-to-node events) |
| `internal/events` | Week 6 event bus (supplied contract): `Subscribe`, `Publish`, `Close`, `Forward` |
| `internal/httpapi` | REST handlers, bounded decoder, request IDs, remote-files adapter |
| `internal/ipc` | TCP/UDP protocol: framing, validation, servers, clients |
| `internal/rpcfiles` | gRPC `ListFiles` service, bounded client, reply validation |
| `internal/state` | Status, peer registry, file catalogue (Week 7: `Set` upserts one committed record) |
| `internal/model` | Peer and file metadata types and validation |
| `internal/storage` | Week 7 event store wireframe → local file store: verified writes, consistent reads |
| `internal/strictjson` | Addition: one strict JSON decoding policy for HTTP and IPC |
| `testdata` | Supplied fixtures and seeds, plus extra fixtures for rejection cases |
| `scripts` | Run scripts, `generate.sh`, `check.sh`, `test-results.sh` |

## Submission contents

CW1 (tag `final-cw1`) was submitted as a ZIP with `repository.txt` and `cw1-commentary.pdf`; those two files are not in this repository. The CW2 final submission will be built from the `final-cw2` tag and will contain everything below. CW2 work happens on the `cw2` branch, one commit per task, tagged at each weekly checkpoint.

| Path | Contents |
|---|---|
| `README.md` | This file |
| `implementation-log.md` | Dated decisions, test runs, failures, fixes and AI use |
| `source/` | Go module (`example.edu/6cc545/cw1`) with `go.mod`, `go.sum` and tests |
| `docs/architecture.png`, `docs/ipc-sequence.png` | Architecture and socket sequence diagrams |
| `docs/api-and-protocols.md` | REST, socket, gRPC and event contracts, limits, design choices |
| `docs/deployment.md` | Week 8 components and configuration contract: per-node versus per-request, variable table, three-node mapping |
| `docs/membership.md` | Week 10: the membership and identity contract — announcement fields, capacity, the peer HTTPS endpoint scheme, the (incarnation, sequence) watermark, expiry, and the certificate-to-authenticatedPeerID mapping |
| `docs/synchronisation.md` | Week 10: the deterministic conflict policy — the (Version, WriterID) order, what happens to a losing version, equivocation quarantine and the bounds |
| `docs/threat-model.md` | CW2 Weeks 9-10 threat and permission model: assets, operation-to-role mapping, adversaries, residual risks |
| `docs/test-results.txt` | Build, vet, `go mod verify`, full test list, acceptance and race runs |
| `evidence/week01/` … `week05/` | CW1 checkpoint evidence per week |
| `evidence/final-integration/` | End-to-end run from the `final-cw1` commit |
| `evidence/week06/` | CW2 Week 6: baseline, scaffold import, fault injection, tests, live two-node run |
| `evidence/week07/` | CW2 Week 7: baseline, scaffold import, fault injection, the Task 7.7 command list, live upload run, node log |
| `evidence/week08/` | CW2 Week 8: baseline, scaffold import, Docker setup with both build targets, real-node deployment, cross-container call, persistence and isolation, stop and restart |
| `evidence/week09/` | CW2 Week 9: baseline, scaffold import, teaching certificates and trust matrix, security test runs, secure network deployment, secrets and log hygiene |
| `evidence/week10/` | CW2 Week 10: baseline, scaffold import, the three-node synchronisation demonstration (conflict and bootstrap recovery), failure and recovery tests, clean-clone verification, secure-profile Compose config |
| `evidence/final-acceptance/` | The CW2 acceptance matrix: RT0 and AT1-AT7, one row per ID with the spec's pass condition, the tests and evidence, and the result |

## Week 8 deployment runbook

Three nodes run from one image with Docker Compose. Compose commands run
from the submission root (where `compose.yaml` lives); Go commands run
from `source/`.

```
cp .env.example .env
# then set the application target in .env:
#   APP_PACKAGE=./cmd/deploycheck   supplied plumbing probe (setup evidence only)
#   APP_PACKAGE=./cmd/node           the assessed node (the normal choice)

docker compose config --quiet     # validate the resolved configuration
docker compose build              # build and tag cw2-node:week08
docker compose up -d              # start node-a, node-b, node-c
docker compose ps                 # all three Up (healthy)
```

From `source/`, probe each node (host ports are loopback-only):

```
go run ./cmd/probe -url http://127.0.0.1:8081/healthz   # liveness
go run ./cmd/probe -url http://127.0.0.1:8081/readyz    # readiness (ports 8082, 8083 for b, c)
```

Peers must be re-registered after any restart or recreation (the registry
is in memory) before `/v1/remote-files` can call them:

```
curl -s -X POST http://127.0.0.1:8081/v1/peers -H 'Content-Type: application/json' \
  -d '{"id":"node-b","http_address":"node-b:8080","grpc_address":"node-b:9090","status":"unknown"}'
```

Then node-a can ask node-b for its files over the Compose network:

```
cd source && go run ./cmd/request -url 'http://127.0.0.1:8081/v1/remote-files?peer_id=node-b' -expect 200
```

Logs, per service, uncoloured:

```
docker compose logs --no-color node-a
```

Stopping:

```
docker compose stop node-b       # SIGTERM; the node drains and exits well inside the 10 s grace period
docker compose ps -a            # -a also shows stopped containers
docker compose start node-b     # it recovers its files from the volume
docker compose down              # removes containers, KEEPS the named volumes
```

`docker compose down -v` also deletes the named volumes and every stored
file with them; it is the deliberate reset, not part of the normal
sequence. The regression and acceptance suites can run inside Docker from
the root: `docker build --target test .` and `docker build --target
acceptance .` — with `--no-cache --progress=plain`, because a cached repeat
shows every step as CACHED and proves nothing (see
`evidence/week08/03-docker-setup.txt`).

## Secure three-node runbook (CW2 Weeks 9-10)

The assessed deployment is the secure profile, `compose.secure.yaml`: the
same `cmd/node` binary with `SECURITY_MODE=required` — HTTPS client API
on host ports 127.0.0.1:8441-8443, mTLS gRPC on container 9443, and the
mandatory-mTLS peer listener on 9444 carrying membership gossip, the
synchronisation channel and peer events. `docs/deployment.md` Section 4
is the full runbook; this is the short path from a clean clone to a
working request. Compose commands run from the submission root; Go
commands from `source/`.

Certificates and tokens first. Generate with NO node running on the old
credentials (the rotation replaces a running lab's identity):

```
rm -rf secrets
cd source && go run ./cmd/devcert -out ../secrets
openssl x509 -in ../secrets/ca.crt -noout -dates   # note notAfter: the CA lives about a week, node certificates 48 hours
cd ..
```

Start and validate:

```
docker compose -f compose.secure.yaml config --quiet   # exit 0
docker compose -f compose.secure.yaml up --build -d --wait
docker compose -f compose.secure.yaml ps                # node-a, node-b, node-c all Up (healthy)
curl -sS --cacert secrets/ca.crt -w 'HTTP %{http_code}\n' https://localhost:8441/healthz   # HTTP 200
```

Mint the tokens AFTER the nodes are healthy — a cold first build can
take longer than a token's lifetime. The value prints to stdout; keep it
in a variable and never echo it into a transcript:

```
cd source
W=$(go run ./cmd/devtoken -key ../secrets/jwt.key -role writer -ttl 10m)
R=$(go run ./cmd/devtoken -key ../secrets/jwt.key -role reader -ttl 10m)
cd ..
```

An upload on node-a appears on node-b and node-c through the peer
channel — the file (here the Week 7 fixture, 17 bytes, digest
`62f1356c1a4ff4f5797d89d85eeb90c4c02a10a47d9a045a31cb0b7bfc689c06`)
goes to A, and both peers serve the same bytes within about a second:

```
curl -sS --cacert secrets/ca.crt -w 'HTTP %{http_code}\n' -X PUT \
  -H "Authorization: Bearer $W" -H "X-File-Size: 17" \
  -H "X-File-SHA256: 62f1356c1a4ff4f5797d89d85eeb90c4c02a10a47d9a045a31cb0b7bfc689c06" \
  --data-binary @source/testdata/week7-content.txt \
  https://localhost:8441/v1/files/week7-content.txt            # HTTP 201
curl -sS --cacert secrets/ca.crt -H "Authorization: Bearer $R" \
  https://localhost:8442/v1/files/week7-content.txt | shasum -a 256   # the same digest
curl -sS --cacert secrets/ca.crt -H "Authorization: Bearer $R" \
  https://localhost:8443/v1/files/week7-content.txt | shasum -a 256   # the same digest
```

The reader may not write: the same PUT with `$R` answers HTTP 403
`{"error":"forbidden"}` and the store is unchanged. Without the CA,
curl exits 60.

Stopping one node is safe and recoverable — no node is a coordinator
after bootstrap, so the other two keep exchanging (write on node-c,
read on node-a), and the stopped node comes back with its incarnation one
higher than before:

```
docker compose -f compose.secure.yaml stop node-b      # SIGTERM; drains and exits inside the grace period
docker compose -f compose.secure.yaml start node-b     # rejoins at a higher incarnation and catches up
```

Cleanup:

```
docker compose -f compose.secure.yaml down       # removes containers, KEEPS the named volumes
docker compose -f compose.secure.yaml down -v    # also deletes the volumes and every stored file
rm -rf secrets                                    # the deliberate credential reset; no node may be running
```

The expected outputs above are what the captured sittings show:
`evidence/week09/05-secure-network.txt` (the secure start and the
authorised/unauthorised requests) and `evidence/week10/03-sync-demo.txt`
(the three-node synchronisation, the conflict decision and the bootstrap
recovery, with the propagation times).

## Known limitations

- Week 9 adds the secure profile (`compose.secure.yaml`): HTTPS client API with bearer tokens, mTLS gRPC with certificate identity binding, and the mandatory-mTLS peer listener on 9444. The cleartext `compose.yaml` and local teaching mode are deliberately retained: without `JWT_KEY_FILE`/`SECURITY_MODE` the node runs exactly the Week 6-8 regression scope.
- Endpoints deliberately limited to the inherited local regression exercise: the Week 4 TCP and UDP sockets (off unless `-tcp`/`-udp` are set, loopback-only in local mode, never set in either Compose profile); `GET /v1/messages` (CW1 inbox, loopback teaching scope; in secure mode it is reader-gated like every route); the CW1 `cmd/rpcclient` teaching client (plaintext, no token — the secure deployment reaches the same service through TLS and a credential); and plain local mode itself, which stays the CW1 regression baseline.
- `/healthz` reports that the process is up; `/readyz` adds that wiring, including storage recovery, has finished. Neither says anything about peers.
- Status and local-mode peer registrations are in memory: status resets to `healthy`, and in local teaching mode a posted peer registration is lost on restart. In secure mode the forwarder's registry is fed from authenticated membership instead, so live members are registered automatically as their catalogues are answered; the durable state is on disk — the incarnation counter, the replay watermarks and `.sync/versions.json` in `.membership/`/`.sync` under each node's data root, and the stored files in its volume (Weeks 8-10).
- Local-mode peer records are claims a client posted: nothing checks reachability and they never expire. Secure-mode membership is different on every axis: the identity is the verified client certificate's SPIFFE ID, an entry expires from the live view after its TTL, and only a *strictly newer* `(Incarnation, Sequence)` refreshes a peer (Week 10).
- IDs in CW1 socket messages and acks remain unverified claims. gRPC caller identity is certificate-bound (Week 9), announcements are replay-protected by watermarks, and inbound events are de-duplicated by origin and ID (Week 10).
- Every socket message opens a new TCP connection; under load this exhausts ephemeral ports (see the Week 4 benchmark evidence).
- The supplied inbox keeps only the last 20 messages and does not record their transport or arrival time.
- Events are in memory only: a stopped node loses queued events, and a notification that cannot reach a peer after 3 tries is dropped. Secure-mode peers repair through the synchronisation loop (periodic rounds plus the event-triggered wake) rather than relying on any single notification; `/v1/remote-files` remains the user-driven path (Week 10).
- Synchronisation convergence is eventual, not consensus: a losing version's bytes are replaced by the winner's through `Store.Put`, with no conflict archive — a concurrent legitimate edit can be lost, documented in `docs/synchronisation.md`. An equivocating name is quarantined per name while every other name keeps syncing; only a newer version of that name (or an operator) clears it (Week 10).
- Storage gives atomic visibility, not crash durability: nothing fsyncs a file or its directory, so a power loss can lose a committed write or its rename. After a restart, `Recover` rebuilds the index from the bytes on disk (Week 8).
- Seeded files are metadata only: `GET /v1/files/{name}` serves content for files uploaded through the store, and a seeded name answers 404 until it is uploaded. Files committed through the store persist in the node's volume and are recovered on restart (Week 8).
- The JSON metadata `POST /v1/files` is retired in Week 7: a local file can only enter the catalogue through a verified storage commit (`PUT /v1/files/{name}`).
- Peer registrations are in memory, so in local mode and the cleartext Compose profile a peer must be re-registered (`POST /v1/peers`) after any restart or container recreation before `/v1/remote-files` can call it; in secure mode the registry is fed from authenticated membership instead (see above). Recovered files keep their created-vs-replaced fact: re-uploading a recovered name answers 200.

## Acknowledgements

The module supplied a scaffold for each of Weeks 1-5: the module layout, lifecycle and wiring, run scripts, fixtures, `files.proto`, the probes `request` and `ipcclient`, and the `TestWeek0N_*`/`TestSmoke_*` tests. In the repository history each week's scaffold is imported unchanged in its own commit, so the following commit shows the student implementation of that week's TODOs. gRPC (Apache-2.0) and Protocol Buffers (BSD-3-Clause) are pinned third-party libraries; `api/files/v1/*.pb.go` is generated by the supplied `scripts/generate.sh` (see `source/DEPENDENCIES.md`).
