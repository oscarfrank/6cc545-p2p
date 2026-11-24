# Week 8 Evidence Record (CW2)

## CW2 evidence record (template fields)

**Student number:** 100862089
**Week and task:** Week 8, components and three-node deployment (Tasks 8.1-8.8)
**Immutable tag and full commit hash:** tag `week08`, on the final Week 8 commit, which changes documentation only (`docs/test-results.txt`); `git rev-parse week08^{commit}` prints its full hash. Evidence provenance, file by file: `01-baseline.txt` and `02-scaffold-import.txt` at HEAD `cf0a9d8` (documentation-only commits after the week07 tag; Go source identical to it). `03-docker-setup.txt`: the deploycheck sitting (24 Nov, 05:44 WAT) was captured before `a349f07`, with the compose file as supplied — that is why it shows three per-service image names — and its build-targets sitting was re-run with `--no-cache --progress=plain` after `b64321b`, because a cached repeat proves nothing. `04-node-deployment.txt` at `b64321b` (the image ID `a86caf…` carries the fixed startup line). `05-remote-call.txt` at `8b020c6`. `06-persistence-isolation.txt` at `b58bbbc`. `07-stop-restart.txt` at `2b147e6`.
**Date/time and timezone:** 20 November 2026 (baseline 07:48, scaffold import 07:52 WAT) and 24 November 2026 (Docker sittings 05:44-06:51 WAT), UTC+01:00. Container log lines are in UTC, one hour behind WAT.
**OS, architecture, go version, CGO_ENABLED, C compiler:** macOS, darwin/arm64, go1.27.1 on the host; the Docker image pins `golang:1.27.3-bookworm` (the supplied Dockerfile's pinned image — the recorded, tested Go version for this checkpoint), and both `docker build --target test` and `--target acceptance` run the full suite on the image's Go 1.27.3, so the checkpoint result does not depend on the host toolchain.
**Docker/Compose versions:** Docker 29.7.2, Docker Compose v5.4.0, as recorded in `03-docker-setup.txt`.
**Dockerfile and Compose configuration:** the committed `Dockerfile` and `compose.yaml` at the submission root are the configuration this record refers to; `docs/deployment.md` is the component and configuration contract, and the README carries the runbook.
**Exact command and working directory:** every command appears in its transcript with its exit code. Compose commands run from the submission root; Go commands from `source/`. Files 03-07 were captured by a script that runs each command from the repo root in its own subshell, which each file's header states.
**Expected behaviour and requirement IDs:**
- CW2-AT3: three real application nodes run from one documented image with different identities, separate storage and Compose-network communication.
- CW2-AT2: persistent state survives restart and container recreation; recovery is verified, not assumed.
- CW2-AT7: shutdown is bounded and clean on SIGTERM as on Ctrl+C; a stopped peer is a bounded, labelled failure for callers.
- CW2-RT0: all CW1 and Weeks 6-7 behaviour still passes (baseline, Docker test and acceptance targets).
**Observed output:** complete transcripts are listed in the evidence index below. Nothing in them is sensitive: no tokens, passwords or personal data; host paths do not appear.
**Pass / fail / not run and explanation:** pass.
- All six Docker sittings' commands exit 0 (03 deploycheck, 03 build targets, 04, 05, 06, 07).
- The code tasks carry their Go tests, which run in the packages shown as `ok` in the Docker test target output in 03's second sitting (that output prints one `ok` line per package, not test names, because it does not use `-v`; the named tests are in `env_extra_test.go` — precedence both ways, container-mode required values, the empty host — `TestSigtermStopsNodeCleanly`, `TestReadyWindowObservable` and `TestStopDuringRecoveryIsClean`, `TestRemoteFilesRecoversWhenPeerStartsLater`, and `recovery_extra_test.go` alongside the supplied acceptance contract).
- The Docker test target (race, plain suite) and acceptance target (race + acceptance tag) both pass on the image's Go 1.27.3.
- Three distinct identities from one image ID (`docker inspect -f '{{.Image}}'` on all three containers, identical).
- A genuine container-to-container call: node-a → node-b:9090 by Compose service name, proven by node-b's own gRPC interceptor line.
- Persistence: keep-a.txt survives `docker compose restart node-a` and a full `down`/`up -d` recreation, with `recovered=1` matching the actual directory contents both times; re-upload answers 200 (replaced). Isolation: the file is absent from node-b's API and its disk.
- Stop/restart: node-b exits 0 in 0.22 s (10 s grace), A and C stay healthy, A's call to the stopped B answers 503 `peer_unavailable` in 0.17 s, and the same call answers 200 after B restarts.
**Interpretation and limit of what the tests establish:**
- "Bounded" failure means the call deadline, not only fast refusals. A stopped container drops out of Docker DNS or refuses the connection, so 07's 0.17 s is the fast case; the slow case — a peer that accepts TCP but never answers — is bounded by the 2 s operation timeout (504 `peer_timeout`), which `TestRemoteFilesRecoversWhenPeerStartsLater` proves with a silent listener (504, within the asserted 1.5-2.5 s window).
- Plain `docker compose ps` hides stopped containers; `07` uses `docker inspect .State.ExitCode` for the exited state, and the runbook notes `ps -a` for next time.
- `modified_unix` is descriptive, never used for ordering (the integration guide's rule). After recovery it means "time indexed": both the commit path (time of commit) and the recovery path (time of recovery) stamp when this node recorded the version, which is why from-b.txt's timestamp moves each time node-b starts. The bytes and digest do not move.
- Recovery measures the digest from the bytes on disk — there is no older record after a restart to verify against — and skips what it cannot trust: symlinks, non-regular files, names Put would reject, files over the store limit; abandoned `.tmp-*` files are removed. Covered by `recovery_extra_test.go` and the supplied acceptance contract.
- The Compose healthcheck deliberately calls `/healthz` (liveness): it holds for both build targets, and readiness is the stronger, separately probed condition. See `docs/deployment.md`.
- Peer, seed and advertise hosts are deliberately broad (any well-formed IP or DNS name, never the unspecified address): an advertised address is untrusted input, not authorisation to contact any host. Registration is explicit, but once a peer is registered the forwarder automatically POSTs every `file.added` to its `http_address`, and `/v1/remote-files` dials its `grpc_address` per request — so a registered peer is contacted without further operator action, and Week 9's mutual TLS plus Week 10's verified membership are the real controls. This is a recorded trade-off, not an oversight. Two CW1 tests changed on purpose with this rule: the `peer-z-wrong-address.json` fixture and `TestFetchRefusesBadAddress` both used `8.8.8.8:…` as their reject case; a routable IP is valid form for an advertised address now, so both reject the unspecified address (`0.0.0.0`) and malformed hosts instead, and the tests now guard the new boundary.
**Failure correction and next action:** see "Failures found and corrected" below.
**AI/source acknowledgement:** see the AI-use statement and Sources below.

## 1. Discussion questions (workbook section 7)

**Why is Docker DNS not a gossip protocol?** DNS is a lookup the platform provides: it resolves a service name to an address and knows nothing about identities, liveness or files. Gossip is how peers tell each other about membership — who joined, who left, who failed — and how that knowledge converges without a coordinator. Docker DNS is static configuration; gossip is distributed state. Week 10 adds the gossip; Week 8 uses seeds plus manual registration.

**Why would a shared directory not prove P2P transfer?** If all three containers mounted one writable directory, a file written by A would be visible to B through the mount, with no network transfer at all. That hides a missing P2P implementation and breaks the Week 7 single-owner rule (three processes writing one root is exactly what the store forbids). `06-persistence-isolation.txt` shows the opposite: keep-a.txt exists in `cw2-lab_data-a` and is absent from node-b's disk, so B can only ever have it through a transfer.

**One failure a health check can detect, one it cannot.** It detects that the process is serving HTTP — a crash, a failed bind, a container that never came up shows as unhealthy. It cannot detect anything behind that: storage corruption, a peer that is down (07 shows A and C healthy while B is stopped — correct, because peer failure is intended behaviour, not this node's), or event loss. A 200 from `/healthz` proves exactly one thing.

**What would a marker still have to guess from the Dockerfile alone?** Everything the deployment adds on top of it: which application runs (`APP_PACKAGE` is environment-selected), the three-node topology, identities and addresses (`compose.yaml`), the storage volumes and their isolation, the environment contract (defaults, precedence, required values), and — until Week 9 — that there is no authentication anywhere. The Dockerfile says how the binary is built and that the runtime is non-root with a writable `/data`; it says nothing about what runs or how the nodes find each other.

## 2. Failures found and corrected

- **Cached build targets proved nothing.** The first capture of `docker build --target test/acceptance` showed every step CACHED. Re-run with `--no-cache --progress=plain` so the test runs themselves appear (`03-docker-setup.txt`, second sitting).
- **Trimmed output in the first 04 capture.** The first `04-node-deployment.txt` used `tail` on build/up/down and lost node-b's logs. Re-captured as one complete session with per-service logs.
- **A working-directory mistake in the first 05 capture** left `go run` and the final `down` running from the wrong directory; its `down` failed, so the containers stayed up with node-b already registered, and the next attempt's registration answered 409 until a clean re-run with correct directories (201).
- **Exit codes lost to shell quoting** (`${PIPESTATUS[0]}` under zsh): the build targets were re-run with `set -o pipefail` so `[exit N]` is the command's own code.
- **The startup line said "loopback teaching service" in containers**, which is wrong there. Fixed in `b64321b` before the 04 re-capture, so the evidence shows the corrected line.
- **SIGTERM was not handled**: `cmd/node` notified only `os.Interrupt`, so `docker compose stop` killed the process with no shutdown path. Fixed with `syscall.SIGTERM` and proven on the real binary (`TestSigtermStopsNodeCleanly`).
- **The readiness window was invisible and half-wired routes answered confidently**: serving started only after `Wire`, and during wiring `/v1/files` could answer `200 []` for files on disk. Fixed by serving health as soon as the listener binds and gating every other route on readiness.
- **The readiness test failed intermittently**: it checked `/readyz` before `/v1/files`, so wiring finishing between the two requests looked like a bug. The order now proves the real broken pair only (a 200 from the gated route with a 503 from readiness).
- **`rpcfiles.Fetch` rejected non-loopback gRPC addresses**, which would have blocked the cross-container call; it now applies the peer host rule.
- **The empty listen host (`:8080`, the workbook's own example) was rejected** by the first container-mode validation; accepted now, with the local loopback rule untouched.
- **Two comments in 06 claimed the digest was shown** when `cmd/request` prints only status, type and body. The comments were reworded to match the output; the digest after restart comes from the catalogue entry.
- **A symlink-rejection test bug was avoided before it existed**: `filepath.EvalSymlinks` on `t.TempDir()` would have broken path-prefix checks on macOS (`/var` is a symlink to `/private/var`); the committed test keeps the store root as-is and points the link at a committed file inside it.
- **Path redactions.** `01` and `02` redact the home path to `<repo>`; the Docker sittings run from the repo root and contain no personal paths.

## 3. Evidence index

| File | Shows |
|---|---|
| `01-baseline.txt` | At HEAD cf0a9d8: build, vet, full suite, acceptance and race all exit 0 before any Week 8 change |
| `02-scaffold-import.txt` | The scaffold imported: smoke passes, the recovery contract fails at the TODO, full suite still green |
| `03-docker-setup.txt` | Docker/Compose versions; `config --quiet`; the deploycheck build/up/ps/healthz×3/down (setup evidence, labelled); then `docker build --no-cache --progress=plain --target test .` and `--target acceptance .`, both executing the full suite on the image's Go, both exit 0 |
| `04-node-deployment.txt` | `.env` on record with `APP_PACKAGE=./cmd/node`; config, build, image ID `a86caf…`, up, ps; `cmd/probe` on health and readiness for all three nodes; curl identities; per-service logs; down |
| `05-remote-call.txt` | One image ID on all three containers; upload to node-b (200, volume persisted); node-b registered at `node-b:9090`; node-a's `/v1/remote-files?peer_id=node-b` returns B's record; 404 contrast; node-b's own gRPC log line with `requester="node-a"` |
| `06-persistence-isolation.txt` | Upload to node-a (201); read-back; isolation on B's API and disk; three separate volumes in Mounts; restart → clean-stop lines then `recovered=1`; same bytes, catalogue entry, 200 on re-upload; down/up recreation → `recovered=1` again; `/data` owned by uid 65532 |
| `07-stop-restart.txt` | Re-registration in-session; working call; `time docker compose stop node-b` (0.22 s); ps without B; exit code 0; B's clean SIGTERM lines; A and C healthy; 503 `peer_unavailable` in 0.17 s; `start node-b` → `recovered=1`; the same call 200; down last |

## Sources

- Docker (n.d.) *Networking in Compose*. https://docs.docker.com/compose/how-tos/networking/ (Accessed: 24 November 2026)
- Docker (n.d.) *Control startup and shutdown order in Compose*. https://docs.docker.com/compose/how-tos/startup-order/ (Accessed: 24 November 2026)
- Docker (n.d.) *Multi-stage builds*. https://docs.docker.com/build/building/multi-stage/ (Accessed: 24 November 2026)
- Docker (n.d.) *Manage secrets securely in Docker Compose*. https://docs.docker.com/compose/how-tos/use-secrets/ (Accessed: 24 November 2026)
- The Go Programming Language (n.d.) *Release History*. https://go.dev/doc/devel/release (Accessed: 24 November 2026)

## AI-use statement

An AI assistant (Claude Code) was used to research workbook and Docker concepts, review code and documentation, and suggest tests. Its review found the SIGTERM gap, the unobservable readiness window, the lab-name rejection in `rpcfiles.Fetch`, the empty-host rejection against the workbook, the malformed-host acceptance, the intermittent readiness test, the cached build targets proving nothing, the trimmed evidence captures, the three image IDs and the modified_unix reset; all code, tests, documentation and evidence are my own work, the AI made no edits, and I ran every command in the transcripts myself. Affected parts: `internal/config`, `internal/model`, `internal/rpcfiles`, `internal/app`, `internal/storage`, `cmd/node`, `docs/deployment.md` and the Week 8 evidence. The full statement for the week is in `implementation-log.md`.
