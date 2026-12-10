# Threat and permission model (CW2 Weeks 9-10)

The closed-lab trust boundary: a private Docker network (`compose.secure.yaml`),
host HTTPS ports 8441-8443 published on loopback only, a teaching CA whose key
never leaves the host's private `secrets/` directory, and one shared HS256
signing key mounted into every node. Everyone inside the boundary is presumed
a teaching actor; a local process outside it can still *reach* the published
HTTPS listeners — certificate and token validation are the controls, not
unreachability. This is a teaching arrangement, not a production PKI.

## 1 Assets

- Stored file content and its metadata (the volumes `data-a/b/c`)
- The per-node synchronisation state: the version records
  (`.sync/versions.json` — each name's committed `(Version, WriterID)`)
  and the membership watermarks and incarnation counter (`.membership/`),
  both inside the data root, never reachable as stored file names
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
| `POST /v1/peer/events` (9444) | mandatory mTLS | operation authorisation per call | the certificate identity must equal the event's origin (403 `origin_mismatch`), and the origin must be in the peer registry (403 `unknown_origin`); in secure mode that registry is filled only by peers that passed the roster check, so enrolment applies indirectly; the event is re-published locally, never forwarded on |
| `POST /v1/peer/announce` (9444) | mandatory mTLS | the heartbeat itself | certificate identity enrolled on `PEER_ROSTER`; `identity_mismatch`/`not_enrolled`/`self_announce` answered before the table is touched |
| `GET /v1/peer/catalogue` (9444) | mandatory mTLS | — | certificate identity enrolled on `PEER_ROSTER`; the served records are this node's committed state |
| `GET /v1/peer/files/{name}` (9444) | mandatory mTLS | — | certificate identity enrolled on `PEER_ROSTER`; bytes re-verified on read |
| `GET /v1/membership` (8443) | HTTPS + valid token | reader | this node's own live view: self, live members, candidates |
| `cmd/devtoken` | local only, not a network endpoint | — | access to the private `jwt.key` file |

`announce`, `catalogue` and `files/{name}` require a verified client
certificate AND enrolment on the closed roster — a CA-signed identity that is
not on the roster is refused (403 `not_enrolled`) before any handler logic
runs. On `announce` the 8-slot busy check (503 `busy`) runs before the
roster check, so a full handler set answers busy first.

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
- **A trusted but misbehaving peer (Week 10)** — a node whose certificates
  are valid but whose behaviour is not. Its sub-cases and the controls:
  - *Equivocation*: the same writer and version advertising different bytes.
    `syncstate.Compare` returns `ErrEquivocation`, the plan quarantines
    that NAME only (every other name keeps syncing), the evidence is
    logged (writer, version, both sizes and digest prefixes), and only a newer
    version of that name or an operator clears it. The peer's whole
    catalogue is not trusted on faith, and never partially — a remote
    record is validated before comparison.
  - *Bad or malicious versions*: an advertising peer claiming versions it
    never wrote. The receiver commits the winner's OWN `(Version,
    WriterID)` unchanged, rechecks the comparison under the per-name
    commit lock, and verifies size and digest on the bytes themselves —
    a lie about content fails the digest check; a lie about ordering
    still leaves every node picking the same winner from the same records.
  - *Announcement replay*: an old captured announcement re-sent. Only a
    strictly newer `(Incarnation, Sequence)` refreshes a peer; equal is a
    duplicate, older is stale, and neither refreshes `LastSeen`, so a
    replay cannot keep a dead peer alive — watermarks are retained even
    after expiry, so an expired peer cannot be resurrected by its old
    messages either.
  - *Membership flooding*: unbounded announcements or candidate lists.
    The closed `PEER_ROSTER` admits only enrolled identities, the table's
    capacity is set from the roster size (3 in the lab; 128 is the most
    the table accepts as a setting) and counts stored watermarks including
    expired peers, the announcement body rides the 4 KiB bound, the
    response lists at most 32 live members (the receiving side validates
    the candidates it keeps), and only 8 announce handlers run at once.
  - *A stale peer*: one that stopped announcing. Its TTL (4 s against a
    1 s heartbeat) removes it from the live view at its original deadline
    — nothing refreshes a peer but its own newer announcements — and the
    sync loop then does not dial it. Detection delay is bounded by the
    TTL, not a hard guarantee.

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

- **A trusted peer can still win any name (Week 10's honest limit).**
  Nothing ties a record's `WriterID` to the peer that advertises it, and
  versions are not signed: a valid-certificate peer can make its bytes win
  any name by advertising a higher version. The system stays consistent —
  every node converges on the same winner — but the winner is the
  attacker's choice. The digest check guarantees the bytes match the
  advertised record, not that the record is truthful. Signed versions or
  writer-identity binding would close it; both are future work, recorded
  here rather than fixed.

## 5 Failure behaviour

Untouched security TODOs fail closed: no access is granted for being
unfinished. Missing, malformed or invalid credentials answer 401 (gRPC:
`Unauthenticated`); a valid credential without permission answers 403 (gRPC:
`PermissionDenied`). A secure client never retries with plaintext or relaxed
verification after a certificate failure, and a missing key or CA file is a
startup error, never an unprotected fallback listener.

Synchronisation failures preserve state (Week 10): a failed or truncated
fetch leaves the existing content AND its version record untouched (the
existing version stays stored and served), while the NEW version — or any
partial copy of it — is advertised nowhere: not in the store, not in the
version records, not in the served catalogue. A failed peer is backed off
(3 s doubling to a 30 s cap) rather than retried every round, and shutdown
cancels in-flight exchanges so no partial file survives the stop.
