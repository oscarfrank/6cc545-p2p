# Week 9 threat and permission model

The closed-lab trust boundary: a private Docker network (`compose.secure.yaml`),
host HTTPS ports 8441-8443 published on loopback only, a teaching CA whose key
never leaves the host's private `secrets/` directory, and one shared HS256
signing key mounted into every node. Everyone inside the boundary is presumed
a teaching actor; a local process outside it can still *reach* the published
HTTPS listeners — certificate and token validation are the controls, not
unreachability. This is a teaching arrangement, not a production PKI.

## 1 Assets

- Stored file content and its metadata (the volumes `data-a/b/c`)
- Node identity material: each node's certificate and key, and the claims its
  URI identity (`spiffe://cw2.local/node-a`) lets it make
- Authentication keys: `jwt.key` (shared HS256 signing key, mounted into every
  node), the CA key (never mounted into a node), the node TLS keys
- Service availability: the listeners a marker or peer depends on

## 2 Operation-to-permission mapping

Roles: `reader` may inspect permitted metadata and content; `writer` includes
read permission and may perform the permitted writes. The role comes only from
a validated token's claim, never from a user-supplied header saying so.

| Operation | Transport | Role | Peer identity condition |
|---|---|---|---|
| `GET /healthz`, `GET /readyz` | HTTPS, token may be omitted | none | a deliberate narrow exception: liveness only, no file listings or secret paths |
| `GET /v1/files`, `GET /v1/files/{name}` | HTTPS + valid token | reader (writer included) | — |
| `PUT /v1/files/{name}` | HTTPS + valid token | writer | — |
| `GET /v1/peers`, `GET /v1/peers/{id}` | HTTPS + valid token | reader | — |
| `POST /v1/peers` | HTTPS + valid token | writer | — |
| `GET /v1/status` | HTTPS + valid token | reader | — |
| `POST /v1/status` | HTTPS + valid token | writer | — |
| `GET /v1/events/stats` | HTTPS + valid token | reader | — |
| `GET /v1/messages` | HTTPS + valid token | reader | — |
| `GET /v1/remote-files` | HTTPS + valid token | reader | node-a forwards the caller's own validated token to node-b's `ListFiles`: a reader can only cause reads — no permission amplification |
| gRPC `ListFiles` (9443) | mTLS | the forwarded caller token's role (reader suffices for the read) | client certificate chained to the CA; the claimed requester bound to the certificate URI identity |
| Peer HTTPS (9444: `POST /v1/peer/events`, later announce and transfer) | mandatory mTLS | operation authorisation per call | client certificate verified; URI identity bound to the claimed peer before any state change |
| `cmd/devtoken` | local only, not a network endpoint | — | access to the private `jwt.key` file |

Until Task 9.6, `POST /v1/peer/events` sits on the client API (8443) and
the forwarder sends no token; 9.6 moves it behind the 9444 mTLS listener and
removes it from the client API, so no plaintext or token-only peer route
remains.

**Listeners kept for the inherited CW1 regression exercise:** the Week 4
TCP and UDP sockets are off unless their flags are set (an empty value
disables them); in local mode they may bind loopback only, and in container
mode a `-tcp`/`-udp` flag value may bind all interfaces like any other
listener — but neither Compose profile sets them, so they never run in the
deployment. They stay as the documented local regression exercise — TLS does
not wrap UDP datagrams, and the workbook preserves that exercise within its
teaching scope. `/v1/messages` reads the same inbox and stays available over
HTTPS with a reader token. Later peer-control messages use the authenticated
9444 transport.

## 3 Adversaries

- **An unauthenticated client** — including any local process that can reach
  the loopback-published HTTPS ports — completes TLS but reaches no protected
  handler: missing credentials answer 401 before the handler runs. The
  protection is certificate and token validation, not the port binding.
- **A reader-token holder** may read; a write attempt answers 403 —
  authenticated but not permitted.
- **A trusted node** (valid certificates) is an authenticated peer; its
  operations still pass identity binding and authorisation.
- **A leaked node TLS key file alone** lets the thief speak *as that node*
  until the 48-hour certificate expires: mTLS cannot tell a key thief from
  the node. Per-operation authorisation still applies, and the thief does
  not automatically hold the CA key or the signing key.
- **A compromised node** is the strongest case: `compose.secure.yaml` mounts
  `jwt.key` into every node, so taking over a node's container gives the
  attacker both that node's TLS key *and* the shared signing key — it can
  impersonate the node **and mint writer tokens for every node**. That is
  the concrete cost of HS256's shared key: there is no production
  separation between issuer and verifiers, and any compromised verifier can
  mint credentials. Asymmetric signing would separate them; it is optional
  this week, and the trade-off is recorded here rather than fixed.
- **An outsider without credentials** holds nothing a valid request needs: no
  trusted certificate, no token. TLS verification plus token validation
  reject it at the door.

## 4 Residual risk per layer

- **TLS** protects the channel, not the request: a validly authorised upload
  is only safe because the Week 7 size, name and storage checks still run
  after authentication. TLS also says nothing about what the peer does with
  the data after receiving it.
- **mTLS** proves the certificate holder, not the node's honesty: a trusted
  node can still misbehave, and a leaked key file impersonates that node
  until the certificate expires. The application must still bind the verified
  URI identity to the claimed peer and check per-operation authorisation —
  transport authentication is not authorisation.
- **JWT** is a bearer credential: anyone who obtains a token can use it until
  it expires; short lifetimes reduce but do not remove exposure. With the
  shared HS256 key, "correctly signed" does not mean "issued by the only
  issuer" — every verifier could have minted it. A leaked signing key
  differs from a leaked five-minute reader token in both scope (any role for
  any node, not one token's claims) and duration (until the key is rotated,
  not until expiry).
- **Secrets at rest**: `devcert` writes the output directory 0700 and the CA
  key 0600, but the node `server.key` files and `jwt.key` are 0644 —
  deliberately readable inside the read-only container secret mounts, exactly
  as the workbook describes. The private outer directory is therefore the
  actual control on the host; Docker Compose secrets are file mounts, not
  encryption. The store's volumes are likewise protected by the boundary,
  not by TLS, which guards only transit.

## 5 Failure behaviour

Untouched security TODOs fail closed: no access is granted for being
unfinished. Missing, malformed or invalid credentials answer 401 (gRPC:
`Unauthenticated`); a valid credential without permission answers 403 (gRPC:
`PermissionDenied`). A secure client never retries with plaintext or relaxed
verification after a certificate failure, and a missing key or CA file is a
startup error, never an unprotected fallback listener.
