# Week 8 deployment: components and configuration

This document is the Task 8.1 boundary definition: the components the
node is made of, which of them are built once per node, and the external
configuration contract the deployment relies on. The three-node Compose
deployment in `compose.yaml` is the consumer of this contract.

## 1 Components

### Built once per node (constructed in `Wire`, at startup)

| Component | Package | Role |
|---|---|---|
| HTTP server and handlers | `internal/app`, `internal/httpapi` | One `http.ServeMux` per node. Handlers (`/v1/status`, `/v1/peers`, `/v1/files`, `/v1/files/{name}`, `/v1/events/stats`, `/v1/messages`, `/v1/remote-files`, `/v1/peer/events`, `/healthz`, `/readyz`) are registered once; the server dispatches one goroutine per connection |
| gRPC file service | `internal/rpcfiles` | One `grpc.Server` per node serving `ListFiles` on the gRPC listen address; one unary interceptor logs calls |
| Peer registry | `internal/state` | `Registry`: this node's ID plus the peers it knows. Peers enter by manual `POST /v1/peers` registration; automatic announcements arrive in Week 10 |
| File catalogue | `internal/state` | `Catalog`: the node's view of file metadata — local committed files plus remote/seeded entries |
| Local event bus | `internal/events` | One `Bus` per node; bounded per-subscriber queues; subscribers: a counter, a logger and one forwarder worker |
| Forwarder | `internal/app` | One worker goroutine: sends this node's `file.added` events to every registered peer, 3 tries, then drops |
| Storage store | `internal/storage` | One `Store` per node owning one root directory (`DATA_DIR`); its commit hook updates the catalogue inside the commit critical section |
| IPC listeners | `internal/ipc` | Optional TCP/UDP packet/message listeners recording into a shared inbox |
| Recovery | `internal/storage` | `Store.Recover` rebuilds the store index from disk at startup, before readiness turns true |

### Created per request

- One goroutine per accepted HTTP connection (`net/http`), one request
  context, one bounded body reader per upload (`io.LimitReader` +
  `http.MaxBytesReader`)
- One bounded in-memory copy per file read (`Store.Open` returns a copy,
  so no file handle outlives the request)
- One private temporary file per upload (`.tmp-*`), renamed into place or
  removed on failure
- One event per verified commit (`file.added`), queued per subscriber
- One gRPC client per `/v1/remote-files` request: `rpcfiles.Fetch` builds
  a client, makes the one call and closes it, so no connection is pooled
  or held between requests

### Dependencies, without a central coordinator

- config → every component: values are validated once at startup, before
  any listener binds
- HTTP handlers → registry, catalogue, store: routes read and write node
  state; no handler owns another component
- upload handler → store (`Put`): the store verifies and commits; inside
  the commit, its hook → catalogue (`Catalog.Set`): the catalogue changes
  only inside the commit, so it can never disagree with what is served
- upload handler, after `PutReport` returns → event bus (`file.added`) →
  counter, logger, forwarder: the handler — not the store — publishes,
  and only after the commit succeeded, so events are prompts for work that
  is already done
- forwarder → each peer's `/v1/peer/events` (HTTP): delivery is retried
  three times and then dropped, never blocking the bus
- inbound `/v1/peer/events` → event bus (republished as
  `peer.file.added`, never re-forwarded): a peer's announcement of its
  own commit
- gRPC `ListFiles` → catalogue: a peer's read of this node's view
- `/v1/remote-files` → `rpcfiles.Fetch` → another node's gRPC service: a
  per-request client, closed after the call

`Wire` constructs and connects everything once at startup and then only
owns shutdown; at runtime no component coordinates the others. The event
bus is process-local, the registry holds only registered peers, and every
node runs the same wiring with different configuration values — three
instances of one program, not a client and a server. Docker's DNS
resolves service names; it does not know identities, authenticate anyone
or synchronise anything.

Shutdown: SIGTERM (`docker compose stop`) and Ctrl+C cancel the same
context. The node drains HTTP within 2× the operation timeout, then closes
listeners, workers and the bus. Compose's `stop_grace_period` (10 s) is
the outer bound: Docker sends SIGKILL if the drain overruns it. A second
signal during shutdown is caught but does not force-kill — the grace
period is the real deadline.

One image, three nodes: the services share `image: cw2-node:week08` in
the `x-node` block. Compose still runs a build per service (the same
steps each time), but the tag lands on one image, and all three
containers run that one image ID — checked in the evidence with
`docker inspect -f '{{.Image}}'` per container, not inferred from the
name. Without the shared tag, Compose would build and keep three
untagged per-service images; with it, "three real application nodes run
from the same documented image" is a recorded fact.

The Compose healthcheck calls `/healthz`, deliberately: it proves the
process is serving HTTP, which holds for both build targets — the supplied
deploycheck serves only `/healthz` — and `restart: 'no'` means an
unhealthy mark is an observation, not a kill. With the real node it does
not prove readiness: a node still recovering storage is alive but not yet
useful. Readiness is the stronger, separate condition, shown by probing
`/readyz` directly in the evidence; conflating the two in the healthcheck
would make the deploycheck scaffold unrepeatable. Neither check says
anything about peers.

## 2 External configuration contract

Precedence everywhere: an explicit CLI flag beats the environment, the
environment beats the documented local default. A listen address or
`DATA_DIR` taken from the environment marks container mode: listening may
then bind any interface (an empty host such as `:8080`, or `0.0.0.0`,
means all interfaces), while local mode keeps the CW1 loopback-only rule
for safe defaults.

| Variable | Flag | Default (local) | Required | Format and validation |
|---|---|---|---|---|
| `NODE_ID` | `-id` | `node-a` | container: yes | 1-32 letters, digits, `-`, `_`. Stable identity reported by this instance |
| `HTTP_ADDR` | `-http` | `127.0.0.1:8081` | no | `host:port`. Local: loopback only. Container: any bind address, empty host allowed |
| `GRPC_ADDR` | `-grpc` | empty (disabled) | no | `host:port`, same listen rule as HTTP |
| `HTTP_ADVERTISE` | `-http-advertise` | empty (not advertised) | container: yes, when HTTP listens on all interfaces | Plain origin URL `http://host:port` (Week 9: `https`). Explicit port; the host is a well-formed IP or DNS name and never the unspecified address |
| `GRPC_ADVERTISE` | `-grpc-advertise` | empty (not advertised) | container: yes, when gRPC listens on all interfaces | `host:port`, same host rule |
| `DATA_DIR` | `-data-dir` | empty (storage disabled; content routes answer 503) | container: yes | A directory owned exclusively by this node; created if missing |
| `PEER_SEEDS` | `-peer-seeds` | empty (no seeds) | no | Comma-separated `host:port` entries, each a well-formed host that is not the unspecified address. A syntactic check, not proof of reachability; validated and logged at startup, unused until Week 10's membership gossip — not an authenticated peer list |
| (CW1-only) | `-tcp`, `-udp`, `-seed`, `-timeout` | as in CW1 | no | Loopback listen rule in local mode; `-timeout` 0 < t ≤ 30 s |

Nothing is required in local mode: defaults make a safe teaching node. In
container mode, `NODE_ID` and `DATA_DIR` are required (without them every
container would share the `node-a` identity and serve no files), and a
wildcard listen requires its matching advertise address (an all-interfaces
bind with nothing advertised names no host).

Peer, seed and advertise hosts are deliberately broad — any well-formed
IP or DNS name, not just loopback or lab-style names. An advertised
address is untrusted input, not authorisation to contact any host: it is
dialled only by explicit action (an event forward to a registered peer, a
`/v1/remote-files` query), and Week 9's mutual TLS plus Week 10's verified
membership are the real controls on who is contacted and trusted.

Startup validation runs before any listener binds: an invalid value fails
with a message naming the setting and the expected shape. The messages use
the flag form — `invalid -http "…"` — which is the same setting as
`HTTP_ADDR` when the value came from the environment. No value is a
secret; Week 9 introduces file-based secret configuration and this table
gains TLS/JWT entries then.

`.env.example` at the submission root holds the Compose-level placeholders
(`GO_IMAGE`, `APP_PACKAGE`); per-node values live in `compose.yaml`, one
service block per node.

## 3 Three-node mapping (Section 4 exercise)

| Value | node-a | node-b | node-c | Same or different |
|---|---|---|---|---|
| `NODE_ID` | `node-a` | `node-b` | `node-c` | different: each instance's identity |
| `HTTP_ADDR` | `0.0.0.0:8080` | `0.0.0.0:8080` | `0.0.0.0:8080` | same: each container has its own network namespace, so the same port is a different port |
| `GRPC_ADDR` | `0.0.0.0:9090` | `0.0.0.0:9090` | `0.0.0.0:9090` | same, same reason |
| `HTTP_ADVERTISE` | `http://node-a:8080` | `http://node-b:8080` | `http://node-c:8080` | different: a service name another node can dial |
| `GRPC_ADVERTISE` | `node-a:9090` | `node-b:9090` | `node-c:9090` | different, same reason |
| `DATA_DIR` | `/data` | `/data` | `/data` | same path, different volume |
| `PEER_SEEDS` | `node-b:9090` | `node-c:9090` | `node-a:9090` | different: the supplied ring — each node's initial candidate is the next one round |
| host port | `127.0.0.1:8081→8080` | `127.0.0.1:8082→8080` | `127.0.0.1:8083→8080` | different, and host loopback only |

What changes for B and C: the identity, the advertised addresses, the
seeds, and the published host port. What stays the same: the listen
ports (each container has its own network namespace) and the `/data`
path.

The seeds follow the supplied `compose.yaml` ring (A→B→C→A). They are
validated and logged at startup and otherwise unused until Week 10 —
nothing dials them yet — so the ring is the recorded shape of "one initial
candidate per node", which is the smallest set that connects all three
when Week 10's gossip replaces the fixed seeds. The workbook's example
shows both other endpoints for A; listing every other node is what full
membership will do then.

Why three services can each use `/data` without sharing content: the path
is the mount point, not the storage. `compose.yaml` mounts a different
named volume at each service's `/data` — `data-a`, `data-b`, `data-c` —
so the three `/data` directories are three unrelated directories on the
host. A file committed on A is invisible to B until it is transferred
over the network; a shared writable directory would hide a missing P2P
transfer and break the Week 7 single-owner rule.

## 4 Week 9 secure profile (`compose.secure.yaml`)

The standalone secure profile runs the same `cmd/node` binary with
`SECURITY_MODE=required`: the client API answers HTTPS (host ports
127.0.0.1:8441-8443 to container port 8443), the gRPC service (container
9443) requires verified client certificates, and a separate peer HTTPS
listener (container 9444) serves `/v1/peer/events` with mandatory mTLS.
Tokens are checked on every non-health route: GET/HEAD needs the reader
role, everything else the writer role. Do not combine the file with the
cleartext `compose.yaml` — the node refuses missing material under
`SECURITY_MODE=required` rather than start unprotected.

The deployment needs a `secrets/` directory that Git ignores and never
ships:

```
secrets/
  ca.crt, ca.key            # the teaching CA (the CA key stays host-only)
  jwt.key                   # the shared HS256 signing key, 32 raw bytes
  node-a/server.crt server.key
  node-b/server.crt server.key
  node-c/server.crt server.key
```

### Regenerating the lab credentials

Run this with no node running on the current credentials — the rotation
replaces a running lab's identity:

```
# from the repo root
rm -rf secrets
cd source && go run ./cmd/devcert -out ../secrets
```

`devcert` writes the CA, the per-node certificate/key pairs (DNS SANs
`node-X` and `localhost`, IP SAN 127.0.0.1, URI SAN
`spiffe://cw2.local/node-X`, both server and client auth usages, 48-hour
node validity, one minute of notBefore backdating for clock differences)
and the 32 raw signing-key bytes. A test token for a client is minted
with:

```
# from source/; the token prints to stdout, 5 minutes by default
go run ./cmd/devtoken -key ../secrets/jwt.key -role writer
```

The key file is used exactly as read — never trimmed. Every node mounts
its own `server.key`, the shared `jwt.key` and the public `ca.crt` as
read-only Compose secrets; the CA signing key is never mounted into a
node. Docker Compose secrets make files available to selected services
but do not encrypt the source files: the private `secrets/` directory on
the host is the actual control.

From a clean clone, after generating the credentials above, the marker
reaches a first authorised request in four steps (all from the
submission root):

```
docker compose down                    # stop the cleartext profile if up
docker compose -f compose.secure.yaml up --build -d --wait
curl --cacert secrets/ca.crt https://localhost:8441/healthz
W=$(go run -C source ./cmd/devtoken -role writer)
curl --cacert secrets/ca.crt -w '\nHTTP %{http_code}\n' -X PUT \
     -H "Authorization: Bearer $W" \
     -H "X-File-Size: 17" \
     -H "X-File-SHA256: 62f1356c1a4ff4f5797d89d85eeb90c4c02a10a47d9a045a31cb0b7bfc689c06" \
     --data-binary @source/testdata/week7-content.txt \
     https://localhost:8441/v1/files/week9.txt
```

`--wait` returns only when all three healthchecks pass. The healthz call
needs no token; every other route answers 401 without one and 403 for a
reader on a write route. The upload must be a PUT — POST is 405 — and
its size and digest claims must match the body's bytes; the fixture's are
17 and the digest above.
