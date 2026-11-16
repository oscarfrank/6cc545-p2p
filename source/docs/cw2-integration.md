# Integration into the existing CW1 application

## Preserve the inherited foundation

Your original module is `example.edu/6cc545/cw1`. The support package adds new paths;
it does not know your completed TODO implementations. Keep your generated gRPC files,
TCP/UDP tests, REST/state behaviours and CLI flags. Record final-cw1 before changing code.
No supplied file replaces cmd/node, internal/config or internal/app automatically.

## Week 6 local events and peer notification

Create one Bus in your application startup, not one per HTTP request. Pass the same
instance to file handlers and the event consumers. Subscribe an audit consumer and
a second consumer before publishing. For a full queue this teaching policy drops
the newest attempted event for that subscriber; log Delivered/Dropped counts.

Implement Bus.Forward in bridge.go as a single bounded worker per peer/transport
subscription. Its send callback adapts your existing CW1 communication layer. Use
a per-send deadline, cancellation and bounded retry; return on shutdown. A local
channel does not cross a process boundary. Receiving a peer event must not create
an infinite rebroadcast cycle: preserve event ID/origin, deduplicate within a bounded
window and distinguish local creation from inbound notification. Reconciliation in
Week 10 is the authoritative repair mechanism for dropped event notifications.

For Weeks 6–8, communication is confined to the closed local lab. Upgrade the peer
adapter to authenticated TLS in Week 9; no final peer path may silently remain insecure.

## Week 7 one authoritative file store

Create one Store per node, with a distinct DATA_DIR. Inject it into upload/download
and catalogue handlers. Adapt storage.Metadata to the CW1 model.FileMetadata expected
by gRPC (set ModifiedUnix only as descriptive metadata, never conflict ordering).
Avoid a second mutable catalogue becoming inconsistent with actual content. Choose
one state owner or update the catalogue only within your successful commit flow.

In Put: validate the name/claims, stage data in a private same-filesystem temporary
file, enforce the bound and cancellation, hash/size-check, close, then commit. In Open:
return bytes and metadata from a single committed version. Atomic rename semantics
are platform-dependent; choose a reader ownership strategy that also works in the
approved lab. A bounded snapshot copy is acceptable for the small teaching files.
Process-local locks do not protect multiple processes sharing a directory. Each node
must own a separate directory/volume. Rename alone is not proof of power-loss durability.

Publish file.added only after commit. If event delivery fails after commit, keep the
stored file and expose the delivery failure; do not claim the committed write vanished.

## Week 8 exact CW1 edit points

1. `internal/config/config.go`: add external configuration for NODE_ID, HTTP_ADDR,
   GRPC_ADDR, HTTP_ADVERTISE, GRPC_ADVERTISE, DATA_DIR and PEER_SEEDS. Define precedence
   (recommended explicit CLI flag, then environment, then documented local default).
   The inherited ValidAddress rejects non-loopback addresses. Preserve that local-mode
   policy; add distinct container listen/advertise validation rather than deleting all
   validation. Listen 0.0.0.0:8080 inside a container; advertise node-a:9090, never 0.0.0.0.
2. `internal/model/model.go`: adjust peer address validation for permitted lab DNS;
   an advertised address is untrusted input, not authorisation to contact any host.
3. `internal/app/app.go` and `stage.go`: create Store/Bus once, wire adapters and own
   all goroutines. Keep the existing signal and bounded shutdown pattern. Close
   listeners, cancel workers, then join; use a fresh shutdown timeout context.
4. `internal/storage/store.go`: implement Recover before serving readiness. Restore
   committed files, re-hash as necessary and ignore/remove private temporary files.
   Reject symlink traversal. Add a restart test, not only an in-memory snapshot test.

First build the supplied deploycheck with `APP_PACKAGE=./cmd/deploycheck`. It only
returns node ID and mode=deployment-scaffold-only from /healthz. It never stores or
shares files, and its assessment_ready field is always false. This isolates Docker
setup faults. When your node consumes the environment variables correctly, set
`APP_PACKAGE=./cmd/node` in root .env and rebuild. Only the real node is acceptable
for CW2 deployment/integration evidence.

Deployment files go above source/. Append GITIGNORE_APPEND.txt to your existing root
.gitignore; do not overwrite its current rules. Before evidence/submission, inspect
`git status --short` and `git ls-files` to confirm no generated credential is tracked.
Ignoring an already tracked secret does not untrack it; remove it from the index and
rotate that lab credential using the module's repository guidance.

Run:

```sh
docker compose config
docker compose up --build -d
docker compose ps
docker compose logs --no-color
docker compose down
```

Named volumes survive down. Use `down -v` only when intentionally deleting this lab's
stored data. Images do not need a shell health probe: cmd/probe is compiled in. The
runtime is nonroot and has a read-only filesystem plus writable /data and /tmp.
Avoid printing rendered secure config if you later replace file secrets with values.

## Week 9 secure transport edit points

Add jwt/v5 using DEPENDENCIES_CW2.md. Generate lab-only credentials from source/:

```sh
go run ./cmd/devcert -out ../secrets
go run ./cmd/devtoken -key ../secrets/jwt.key -role reader -sub student -ttl 5m
```

The issuer accepts reader or writer. Writer includes read permission. Tokens last at
most 15 minutes. Do not paste token output into shared evidence. devcert refuses an
existing output directory; create a new directory for rotation and update mounts.
CA validity is 7 days; node certificates are 48 hours. The DNS SANs include each service
name and localhost; URI SAN spiffe://cw2.local/node-a identifies the enrolled peer.

1. Extend config with TLS_CERT_FILE, TLS_KEY_FILE, CA_FILE, JWT_KEY_FILE, JWT_ISSUER,
   JWT_AUDIENCE and SECURITY_MODE=required. Invalid/missing material stops startup.
2. In `internal/app/app.go`, install ServerTLS on the http.Server/listener and serve
   HTTPS. Protect all non-health routes with role middleware. Changing the port number
   alone does not enable TLS. Never fall back to the old srv.Serve plaintext path.
3. In `internal/app/stage.go`, construct grpc.NewServer with grpc.Creds using verified
   peer TLS config. Also implement identity/role enforcement at an interceptor or the
   service boundary. Client certificate trust is not sufficient authorization alone.
4. In `internal/rpcfiles/client.go`, remove insecure.NewCredentials for secure operation
   and install credentials.NewTLS with the expected peer identity. Apply deadlines.
5. In `rpcfiles.Service.ListFiles`, bind request.requester_id to the certificate URI
   identity from verified peer.AuthInfo. Reject mismatch; never trust a body string.
6. Route peer file-content transfer through an HTTPS endpoint with mTLS and peer
   permission checks. The transfer helper requires a trusted client configured with
   that same TLS policy. Do not run a second unprotected file server.

Start the standalone secure Compose file, not a merge with the old ports:

```sh
docker compose down
docker compose -f compose.secure.yaml config
docker compose -f compose.secure.yaml up --build -d
curl --cacert secrets/ca.crt https://localhost:8441/healthz
```

Peer mTLS services use the private bridge. gRPC metadata listens on 9443 and the
client HTTPS API listens on 8443. Add a separate private peer HTTPS listener on 9444
with mandatory client certificates, used for /v1/peer/announce and verified file
transfer. Set PEER_HTTP_ADDR=0.0.0.0:9444 and PEER_HTTP_ADVERTISE=https://node-a:9444
(with the corresponding identity for each node). Membership Announcement.Address
and secure PEER_SEEDS refer to this 9444 endpoint. Never use a gRPC-only 9443 address
as an HTTP file-transfer URL. No peer port is published to the host in Compose.
The transfer unit fixture checks HTTPS/bytes; live acceptance must separately show
that the real peer file endpoint rejects requests without a client certificate.

Keep the outer secrets directory private (0700 on Unix; appropriate host ACL on
Windows). Node keys/JWT key are readable inside their per-service read-only Docker
secret mounts; the host private parent protects their files. The CA private key is
0600, remains on the host and is never mounted. Docker Compose local file secrets
are not an encrypted secret vault. Verify permission behaviour in the approved lab.

## Week 10 peer data flow

Use an allow-list of enrolled peer IDs/identities for this closed teaching network.
Bootstrap seeds provide initial addresses; they are not a permanent coordinator.
Authenticate a direct peer before Table.Accept. If gossip contains third-party
addresses, store only bounded candidates; perform a direct verified connection
before declaring those members live. Never let an arbitrary URL trigger a fetch.

Give each node a durable monotonically increasing incarnation counter. Increment
and persist it before the first announcement on process startup. Within an incarnation
increase sequence per announcement. Preserve receiving watermarks across expiry AND
restart; otherwise old authenticated messages can revive stale state. Fail closed if
the durable identity/counter store is missing unexpectedly or corrupt. For this small
trusted closed group, cap stored watermarks at 128 peers and reject excess identities.
Local receive time drives liveness; remote clocks do not. Test clock injection instead
of long sleeps. For a suggested heartbeat 1 s / expiry 4 s, mention expected detection delay
and scheduling tolerance, not a hard real-time guarantee.

Define and implement a bounded gossip request (e.g. 64 KiB, 32 candidates) with checked
JSON/Protobuf fields. Advertise peer URI identity, listen-independent address,
incarnation and sequence. An authenticated sender is still required to satisfy
validation, bounds, authorization and replay controls. Gossip authentication in this
teaching design does not solve Byzantine consensus.

Create a versioned local catalogue for content accepted by storage. For each logical
file, compare Version then WriterID. A local write increments a persisted logical
counter above all observed versions; check uint64 overflow. Equal writer/version with
different size/hash is protocol inconsistency: quarantine/report ErrEquivocation.
For normal conflicting writers the lexicographic policy is deterministic but may
discard a legitimate concurrent update. Preserve the losing file separately only if
you implement and test that extension. Deletion/tombstones are outside this baseline.

Reconciliation loop (students implement the assessed logic):

1. Take an immutable active peer snapshot and cap concurrent work (e.g. 2 workers).
2. With a finite deadline, fetch remote metadata using the authenticated peer client.
3. Validate every record and call syncstate.Plan against a stable local snapshot.
4. For each proposed winner, acquire the per-file version/commit ownership BEFORE
   the final comparison. Re-read the current local version while holding ownership;
   discard a proposal that no longer wins. All local writes, remote commits and
   versioned reads must respect this same per-file ownership protocol.
5. Keep that per-file ownership through transfer.Fetch (which ALREADY commits bytes
   through Store.Put) and the corresponding version-metadata update. Release on every
   success/failure. The finite network deadline bounds this per-file wait. Never
   re-check only after Fetch: the old content would already have been replaced.
   Do not hold a global registry/catalogue lock while waiting on the network.
   A more concurrent alternative is staged verified download followed by a short
   conditional commit; that requires extending the helper API before using it.
6. Publish one completion event. Dropped events are repaired on later bounded
   periodic metadata exchange (anti-entropy). Back off unavailable peers; stop on ctx.

Never install remote winner metadata before its bytes exist. A failed or losing proposal
must preserve both current content and version. Test a local update racing with remote
sync and two remote proposals completing in reverse order. A unit Fetch test does not
establish this distributed commit invariant. Per-file locking can delay same-file
requests and concurrent bidirectional fetches; finite deadlines, bounded retries and
backoff limit stalls. Explain this throughput/liveness trade-off. Avoid holding registry
locks during network I/O. No optional helper can make an arbitrary URL safe: pass the
endpoint from an authenticated member and use verified mTLS with redirects disabled.
Retain the old committed file after a failed transfer. Stop all loops/listeners within
the declared deadline and test this while requests are active.

## Acceptance evidence

CW2-RT0 covers your inherited CW1 regression tests. CW2-AT1 eventing; AT2 storage;
AT3 real three-node Compose; AT4 TLS/JWT positive and negative; AT5 membership;
AT6 verified transfer/conflicts; AT7 failure/shutdown. Unit acceptance tests are a
starter set; implement live integration tests for adapter code and add missing edge
cases. Compiling an overlay, passing smoke tests, or starting deploycheck alone does
not satisfy these assessed behaviours.
