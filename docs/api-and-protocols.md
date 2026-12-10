# API and protocol contracts

Scope: CW1 nodes on loopback, extended in CW2 Week 6 by node-to-node event delivery (section 11) and in Week 9 by the secure profile: with JWT_KEY_FILE/SECURITY_MODE set, every non-health route requires a bearer token (401/403 with the JSON labels in the error table), the client API is HTTPS, and peer events move behind the 9444 mTLS listener, and in Week 10 by the membership and synchronisation channel on 9444 (POST /v1/peer/announce, GET /v1/peer/catalogue and GET /v1/peer/files/{name} (each requiring a verified client certificate and enrolment on PEER_ROSTER) and POST /v1/peer/events (certificate identity bound to the event's origin, the origin required in the peer registry) — section 13, docs/membership.md and docs/synchronisation.md §5). In local teaching mode the node keeps the plain-HTTP CW1-Week 8 scope on purpose (see the README inherited-local-mode statement). Every value below is local to one node process; nodes share types, never state.

The code follows the supplied Week 1-6 scaffolds: their function signatures, wiring (`internal/app/stage.go`), fixtures and response shapes are kept, and the TODO functions are student work. Where this node does more than the scaffold asks, the section says so.

## 1. HTTP conventions

- Every response body is JSON: `Content-Type: application/json; charset=utf-8` and `X-Content-Type-Options: nosniff`.
- Errors use one shape, `{"error":"<label>"}`, with a non-2xx status. A 2xx never carries an error, and error bodies never contain Go error text, file paths or stack traces.
- Every response has `X-Request-ID`. A client may send its own (1-64 chars of `A-Z a-z 0-9 . _ -`); anything else is replaced with a random 16-hex-digit ID. The node logs one line per request: `req=<id> <method> <path> -> <status> (<duration>)`. Bodies and query strings are not logged.

### Error labels

| Status | Label | Meaning |
|---|---|---|
| 400 | `empty_body` | No JSON value in the body |
| 400 | `expected_object` | Top-level value is `null`, an array, a string or a number |
| 400 | `malformed_json` | Not valid JSON |
| 400 | `duplicate_field` | A top-level key appears twice, compared the way `encoding/json` matches names (case-insensitive, Unicode folding) |
| 400 | `unknown_field` | A key the resource does not define |
| 400 | `invalid_field_type` | Right key, wrong JSON type, e.g. `{"status":5}` |
| 400 | `trailing_data` | Anything other than whitespace after the object, including a second object |
| 400 | `invalid_status` | Well-formed request with a value outside the allowed set |
| 400 | `invalid_<field>` | A peer or file field failed model validation, e.g. `invalid_http_address`, `invalid_id`, `invalid_sha256` |
| 400 | `invalid_event` | `/v1/peer/events`: an event field breaks the event rules (section 11) |
| 400 | `unsupported_kind` | `/v1/peer/events`: only `file.added` is accepted between nodes |
| 400 | `event_from_self` | `/v1/peer/events`: the event claims to come from this node |
| 400 | `peer_is_self` | A node was asked to record itself as a peer |
| 403 | `unknown_origin` | `/v1/peer/events`: the event's origin is not in this node's peer registry |
| 404 | `not_found` | No such route |
| 404 | `peer_not_found` | No peer with that ID in this node's registry |
| 409 | `duplicate_peer` | A peer with that ID is already recorded; the existing record is unchanged |
| 409 | `duplicate_file` | A file with that name is already in this node's catalogue; the existing record is unchanged |
| 409 | `peer_has_no_grpc_address` | `/v1/remote-files`: the recorded peer has no gRPC address |
| 400 | `invalid_peer_id` | `/v1/remote-files`: `peer_id` missing, repeated or malformed |
| 400 | `remote_invalid_argument` | the peer's gRPC service returned `InvalidArgument` |
| 502 | `peer_identity_mismatch` | something answered at the peer's gRPC address, but as a different node |
| 502 | `bad_peer_response` | the peer answered with data that breaks the contract (e.g. an invalid hash) |
| 502 | `peer_error` | any other gRPC error from the peer |
| 503 | `peer_unavailable` | gRPC `Unavailable`: nothing listening, connection refused |
| 503 | `shutting_down` | `/v1/peer/events`: the node's event bus is already closed |
| 504 | `peer_timeout` | gRPC `DeadlineExceeded`: no answer within the timeout |
| 405 | `method_not_allowed` | Method not supported; the `Allow` header lists the ones that are |
| 413 | `body_too_large` | Body over 4096 bytes |
| 415 | `unsupported_media_type` | `Content-Type` missing or not `application/json` |
| 415 | `unsupported_charset` | A `charset` parameter other than `utf-8` |
| 500 | `internal_error` | Unexpected server fault (not reachable by any current test) |
| 401 | `unauthenticated` | Week 9: missing, malformed or invalid bearer credential; carries `WWW-Authenticate: Bearer` |
| 403 | `forbidden` | Week 9: a valid credential without the required role (reader on a write route) |

## 2. `GET /healthz` and `GET /readyz`: liveness and readiness

| Request | Status | Body |
|---|---|---|
| `GET /healthz` | 200 | `{"node_id":"node-a","status":"ok"}` |
| `GET /readyz` (wiring finished, storage recovered) | 200 | `{"node_id":"node-a","status":"ready"}` |
| `GET /readyz` (wiring or recovery still running) | 503 | `{"error":"not_ready"}` |
| any other method on either | 405, `Allow: GET` | `{"error":"method_not_allowed"}` |

A 200 from `/healthz` means this process is serving HTTP. It does not mean peers are reachable, and it does not change when `/v1/status` is set to `degraded`.

A 200 from `/readyz` means the node's own wiring has finished — listeners bound, event bus running, and storage recovery (`Store.Recover`) complete — so the node can usefully serve. The server accepts connections as soon as the HTTP listener is bound, so during startup every route except `/healthz` and `/readyz` answers 503 `not_ready`: a client that does not check readiness gets "not ready", not an empty file list or a 404 for a file that exists on disk. Readiness never depends on peers — another node being down is part of the intended system behaviour, not this node's readiness.

## 3. `/v1/status`: simulated service status

A value a user sets for the demonstration, one per node. Allowed values: `healthy` (initial) and `degraded`. It is not a measurement.

| Request | Status | Notes |
|---|---|---|
| `GET /v1/status` | 200 | Current value |
| `POST /v1/status` with a valid body | 200 | Value replaced; response is the new representation |
| Other method | 405 | `Allow: GET, POST` |
| Missing or non-JSON `Content-Type` on POST | 415 | |
| Body over 4096 bytes | 413 | |
| Malformed, `null`, array, unknown or duplicate field, wrong type, trailing data, invalid value | 400 | Label says which |

### Examples

```
GET /v1/status
-> 200 {"status":"healthy"}

POST /v1/status
Content-Type: application/json
{"status":"degraded"}
-> 200 {"status":"degraded"}

POST /v1/status
Content-Type: application/json
{"status":"broken"}
-> 400 {"error":"invalid_status"}
```

### Request rules

- **Media type:** `application/json`, case-insensitive. Parameters are allowed; `charset` must be absent or `utf-8`, since JSON exchanged between systems must be UTF-8 (RFC 8259 §8.1).
- **Size:** at most 4096 bytes, counted while reading (`http.MaxBytesReader`), not taken from `Content-Length`. Trailing whitespace counts. A chunked body with no `Content-Length` is capped the same way. On 413 the server also closes the connection rather than draining the rest of the upload.
- **Shape:** exactly one JSON object.

### Check order

method → media type → size → empty/shape → duplicate keys → decode (syntax, types, unknown fields) → trailing data → allowed value → store.

So a large body with the wrong `Content-Type` gets 415 without being read, and an oversized body that also has an unknown field gets 413.

### Invariant

**A POST that gets any non-2xx response leaves the stored status exactly as it was.** The supplied `TestWeek02_REST` checks the stored value after every rejected case; `TestStatusLabelsAndStoredState` and `TestDecodeBoundaries` also check the error labels, and the Week 2 evidence shows the value unchanged around each rejected request.

### Design choices

- **200, not 201.** The POST changes an existing resource and returns its representation. 201 would mean a new resource was created at a new URL, which suits Week 3's `POST /v1/peers` instead.
- **POST, not PUT.** The workbook's contract uses POST. Since setting the status is a full, idempotent replacement, PUT would also fit and would tell clients a retry is safe. Changing it now would break the documented contract, so it is noted rather than changed.
- **Status rule in the state package.** The supplied `state.Status.Set` owns the allowed values, so a later transport (gRPC) can reuse the same rule without going through HTTP.
- **Resource rather than one "do everything" endpoint.** Each URL names one piece of state, and the method says what happens to it. That keeps status codes meaningful and lets each resource be tested on its own.

### Known limitations

- `encoding/json` matches keys case-insensitively, so `{"Status":"degraded"}` is accepted as `status`. Duplicates are rejected, but case variants on their own are not.
- Duplicate-key checking covers top-level keys only. No current request has nested objects.
- `unknown_field` is detected from `encoding/json`'s error text because there is no typed error for it.
- Two concurrent POSTs: the last write wins, and each response reports the value that request wrote. There is no version or ETag, so a client cannot detect a lost update.

## 4. Models

Defined in `internal/model`, shared by every transport. Validation returns `*model.ValidationError{Field, Reason}`; HTTP maps it to `400 invalid_<field>`.

### Peer

```json
{"id":"node-b","http_address":"127.0.0.1:8082","grpc_address":"127.0.0.1:9092","status":"unknown","recorded_unix":1792665886}
```

| Field | Rule |
|---|---|
| `id` | 1-32 of `A-Z a-z 0-9 _ -` |
| `http_address` | required, loopback `host:port` |
| `grpc_address` | empty (no gRPC offered) or loopback `host:port` |
| `status` | `unknown`, `online` or `offline`: a recorded claim, never measured |
| `recorded_unix` | set by the receiving node when it stores the record; clients cannot send it |

### File metadata

```json
{"name":"notes.txt","size":25,"sha256":"9648293436ebf6c089d9c8dee2ad2797faab546b51513b236879ae5d01544936","modified_unix":1790589600}
```

| Field | Rule |
|---|---|
| `name` | 1-128 bytes of valid UTF-8; no `/`, `\` or control characters (including NUL and newline); not `.` or `..` |
| `size` | bytes, not negative |
| `sha256` | exactly 64 lowercase hex characters |
| `modified_unix` | seconds, not negative |

Metadata describes a file; it is not the file. A well-formed hash does not show that this node holds or has verified the bytes. Names are compared exactly, so `Notes.txt` and `notes.txt` are different entries; CW2 storage on a case-insensitive filesystem will need its own rule.

## 5. `/v1/peers`: this node's peer registry

| Request | Status | Body |
|---|---|---|
| `GET /v1/peers` | 200 | a JSON array of peers sorted by `id`; `[]` when empty |
| `POST /v1/peers` with a new valid peer | 201, `Location: /v1/peers/<id>` | the stored peer, including `recorded_unix` |
| `POST` with an ID already recorded | 409 `duplicate_peer` | existing record unchanged (no overwrite) |
| `POST` failing validation | 400 `invalid_<field>` | |
| `POST` with the node's own ID | 400 `peer_is_self` | (an addition: `SetSelf` is called during wiring) |
| `POST` with `recorded_unix` or any other extra field | 400 `unknown_field` | |
| `GET /v1/peers/{id}` | 200 or 404 `peer_not_found` | (an addition to the supplied routes) |
| other methods | 405 | `Allow: GET, POST` on the list, `Allow: GET` on one peer |

POST bodies go through the same decoder as `/v1/status` (4096-byte cap, one object, duplicate keys rejected). The POST body type has no `recorded_unix` field, which is how clients are kept from setting it.

**What a peer record means.** It is what this node was told by a client. Recording B in A does not contact B, does not change B, and does not show B is up; A keeps listing B after B stops. There is no heartbeat or gossip in CW1.

**Concurrency rule.** `Registry` owns `map[id]Peer` behind an `RWMutex`. `Add` validates first (no lock), then checks for the ID and inserts under one write lock, so exactly one of several concurrent adds of the same ID succeeds. `Snapshot` copies under the read lock and sorts after releasing it. No network I/O happens while the lock is held.

## 6. `/v1/files`: this node's file metadata

| Request | Status | Body |
|---|---|---|
| `GET /v1/files` | 200 | a JSON array of file metadata sorted by `name` |
| other methods | 405, `Allow: GET` | |

The catalogue is filled at startup from the node's seed file. The Week 1-6 JSON metadata `POST /v1/files` is retired in Week 7: a local file can only enter the catalogue through a verified storage commit (`PUT /v1/files/{name}`, section 12), so every catalogue entry is storable. Reading and writing real content is section 12.

### Seed file (`-seed`)

```json
[{"name":"alpha.txt","size":18,"sha256":"de48a92e8b78dfa9288813be0bf4873d721e3bf816e90ab8d5dad1153498c36d","modified_unix":1700000000}]
```

A JSON array, read by the supplied `loadSeed` in `internal/app/stage.go`: at most 64 KiB, decoded with `json.Unmarshal`, then passed to `Catalog.Replace`, which validates every record and rejects duplicate names before storing anything. A bad seed stops the node at startup (exit 1) before any server answers, and its ports are released. The supplied fixtures `testdata/node-a-files.json` and `node-b-files.json` describe the synthetic files under `testdata/node-a/` and `testdata/node-b/`; `TestSeedFixturesMatchFiles` loads them through `loadSeed` and checks every size and hash against the bytes.

Limitation of the supplied loader: `json.Unmarshal` ignores unknown fields and trailing data, so a misspelt key in a seed record is silently dropped; the record then usually fails validation (for example a missing `sha256`).

## 7. `GET /v1/messages`: accepted socket messages

| Request | Status | Body |
|---|---|---|
| `GET /v1/messages` | 200 | a JSON array of accepted messages, oldest first |
| other methods | 405 | `{"error":"method_not_allowed"}` |

Each entry is the message as received: `{"version":1,"request_id":"tcp-1","node_id":"node-a","text":"hello"}`. The supplied inbox (`state.Inbox`, wired in `stage.go`) keeps the 20 most recent and drops the oldest. It does not record the transport, the arrival time or how many messages scrolled out; the request IDs used in the evidence (`tcp-1`, `udp-1`) show which transport carried each one. Only messages that decoded and validated are ever stored. `node_id` is the sender's own claim.

## 8. Socket protocol (TCP and UDP)

Sequence and failure points: [`ipc-sequence.png`](ipc-sequence.png).

### Message and acknowledgement

```json
{"version":1,"request_id":"tcp-1","node_id":"node-a","text":"hello"}
{"version":1,"request_id":"tcp-1","receiver":"node-b","accepted":true}
```

| Field | Rule |
|---|---|
| `version` | must be `1`; anything else is rejected, not guessed at |
| `request_id` | 1-32 of `A-Z a-z 0-9 _ -`; echoed in the ack so the sender can match it |
| `node_id` | the sender's claimed ID (message only); not verified |
| `receiver` | the receiver's claimed ID (ack only); not verified |
| `text` | 1-512 bytes of valid UTF-8 |
| `accepted` | always `true` (supplied `makeAck`): a message that decodes and validates is always stored, and anything else gets no ack at all |

Decoding uses the same strict rules as HTTP bodies (`internal/strictjson`): one object, no unknown or duplicate keys, nothing after it. The client checks every ack with the supplied `checkAck` (same version and `request_id`, `accepted`, a receiver) and also requires a well-formed receiver ID; anything else is `ErrBadAck`.

Probes: the supplied `cmd/ipcclient` sends one valid message and prints the ack as JSON. `cmd/ipcraw` (an addition) sends a file's bytes unchecked, so malformed, wrong-version and oversized input can be exercised by hand.

### Limits and timing

| Limit | Value | Where it is enforced |
|---|---|---|
| Encoded message or ack | 4096 bytes | sender before writing; receiver before decoding |
| Text | 512 bytes | `Message.Validate` on both sides |
| Worst-case valid message | 3188 bytes | text of 512 control characters, each escaped as `\u00XX` (`TestWorstCaseEncodingFitsLimit`) |
| Exchange budget | `-timeout`, default 2s | client: earlier of the caller's deadline and `-timeout`, set once for the whole exchange; server: one deadline per TCP connection |
| Concurrent TCP handlers | 32 | connections over the cap are closed immediately |
| Inbox | 20 entries | oldest dropped first |

Because valid messages are at most 3188 bytes, the 4096 limit never rejects a valid message; it exists for broken or hostile input.

### TCP

```
+----------------------+---------------------------+
| length: uint32, BE   | JSON, exactly length bytes |
+----------------------+---------------------------+
```

One request frame and one ack frame per connection, then both sides close. The receiver reads the 4-byte header with `io.ReadFull`, checks `1 ≤ length ≤ 4096` **before** allocating, then reads exactly that many bytes. The sender writes header and body in one buffer and loops on short writes.

| Problem | Receiver does | Sender sees |
|---|---|---|
| length 0 or over 4096 | closes this connection | EOF, or `connection reset` if unread bytes were still queued |
| header or body cut short, or nothing arrives before the deadline | closes this connection after its budget | EOF |
| malformed JSON, unknown or duplicate field, bad version or fields | closes this connection, inbox untouched | EOF |
| over 32 handlers busy | closes the new connection at once | EOF |
| nothing listening | n/a | `connection refused` at dial |

None of these stop the listener; only cancellation does.

### UDP

One JSON message per datagram, no length prefix. The receiver reads into a 4097-byte buffer: a datagram that fills it was over the limit (with a 4096-byte buffer the OS would truncate it silently). Every problem in the TCP table is handled by **dropping the datagram and sending nothing**, so the sender sees only its own timeout and cannot tell a rejected message from a lost one. The client uses a connected socket, so only replies from the target address are read, and a closed port can surface immediately as `connection refused` (ICMP port unreachable) rather than a timeout.

### Retry policy

None, on either transport: a timeout or error is returned to the caller. The inbox does not de-duplicate by `request_id`, so a blind retry after a lost ack could store the message twice. Safe retries would need receiver-side de-duplication first.

### Shutdown

Cancelling the node's context closes the TCP listener and UDP socket, closes any in-progress TCP connections (so a stalled client cannot hold shutdown for its full budget), and waits for every handler to return (`TestShutdownWithStalledClient`). All ports can be re-bound immediately afterwards (`TestShutdownReleasesAllPorts`).

## 9. gRPC: `cw1.files.v1.FileService`

Contract: `source/api/files/v1/files.proto`. Generated Go: `files.pb.go` (messages) and `files_grpc.pb.go` (client and server stubs), produced by `scripts/generate.sh` with pinned plugins (`source/DEPENDENCIES.md`).

```proto
service FileService {
  rpc ListFiles(ListFilesRequest) returns (ListFilesResponse);
}
message ListFilesRequest  { string requester_id = 1; }
message ListFilesResponse { repeated FileMetadata files = 1; string node_id = 2; }
message FileMetadata      { string name = 1; int64 size = 2; string sha256 = 3; int64 modified_unix = 4; }
```

| Field | Meaning |
|---|---|
| `requester_id` | the caller's claimed node ID; format-checked, not authenticated |
| `files` | the responder's catalogue snapshot, the same object `/v1/files` serves, sorted by name |
| `node_id` | the responder's claimed ID |
| `FileMetadata` fields | the Week 3 model; `ToModel` re-validates every record received before it is returned |

### Generated versus hand-written

| Piece | Where | Who wrote it |
|---|---|---|
| `FileServiceServer` interface, `RegisterFileServiceServer`, `UnimplementedFileServiceServer` | `files_grpc.pb.go` | generated |
| `FileServiceClient`, `NewFileServiceClient` | `files_grpc.pb.go` | generated |
| `ListFilesRequest` etc. with `GetRequesterId()` getters | `files.pb.go` | generated |
| `Service.ListFiles` (validation, snapshot, conversion), `LogCalls` interceptor | `internal/rpcfiles/service.go` | student implementation of the supplied stub |
| `Fetch` (deadline, client options), `ToModel` (response validation) | `internal/rpcfiles/client.go` | student implementation of the supplied stub |
| gRPC server construction, limits, registration, bounded stop | `internal/app/stage.go` | supplied wiring (plus the interceptor line) |
| `/v1/remote-files` adapter and error mapping | `internal/httpapi/remote.go` | student implementation of the supplied stub |

The wire name `requester_id` becomes the Go field `RequesterId` because protoc-gen-go converts snake_case to Go's exported CamelCase; the JSON name and field number 1 stay as written in the `.proto`.

### Status codes

| Situation | Code returned or seen |
|---|---|
| `requester_id` empty or malformed | server returns `InvalidArgument` |
| caller's context already cancelled | server returns `Canceled` (via `status.FromContextError`) |
| request over 4 KiB | the client's send limit returns `ResourceExhausted` before sending; the server's 4 KiB receive limit backs it up |
| nothing listening at the address | client sees `Unavailable` (connection refused) |
| no answer within the deadline | client sees `DeadlineExceeded` |
| empty catalogue | `OK` with an empty `files` list, never an error |

### Bounds

| Bound | Value |
|---|---|
| Call deadline | `-timeout` (default 2s), set by the caller and sent to the server with the request; the server's log shows the remaining budget (`deadline_left=1.999s`) |
| Request size | 4 KiB (server receive limit, client send limit) |
| Response size | 64 KiB (server send limit, client receive limit); seed files are also capped at 64 KiB |
| Shutdown | `GracefulStop` for in-flight calls, cut off with `Stop` after `-timeout` |

`grpc.NewClient` only builds a client; nothing is dialled until the call, so an absent server shows up as the RPC's `Unavailable`, never as "connected". The transport is plain text (`insecure.NewCredentials()`) and loopback-only for CW1; CW2 replaces it with TLS.

### Compatibility

Field numbers, not names, identify fields on the wire. Planned rules: add new fields with new numbers (old clients ignore them, new clients see zero values from old servers); never reuse or renumber a field; when removing one, `reserve` its number and name; any change of type or meaning goes into a new `cw1.files.v2` package served alongside v1. For example, adding `string content_type = 5;` to `FileMetadata` would be compatible both ways.

## 10. `GET /v1/remote-files?peer_id=<id>`

A REST-to-RPC adapter on any node. It looks `peer_id` up in **this node's** registry, calls that peer's `FileService.ListFiles` with this node's ID as `requester_id` and the HTTP request's context (so a client that gives up cancels the call), and returns the responder's identity with its files:

```json
{"node_id":"node-b","files":[{"name":"diagram.txt","size":25,"sha256":"197756bc...","modified_unix":1700000000},{"name":"notes.txt","size":18,"sha256":"8895c34a...","modified_unix":1700000000}]}
```

| Situation | Status | Label |
|---|---|---|
| success | 200 | `node_id` is the responding peer |
| `peer_id` missing, repeated or malformed | 400 | `invalid_peer_id` |
| peer not in this node's registry | 404 | `peer_not_found` |
| peer recorded without a gRPC address | 409 | `peer_has_no_grpc_address` |
| remote `InvalidArgument` | 400 | `remote_invalid_argument` |
| remote `Unavailable` | 503 | `peer_unavailable` |
| remote `DeadlineExceeded` | 504 | `peer_timeout` |
| responder's `node_id` differs from `peer_id` | 502 | `peer_identity_mismatch` |
| response breaks the contract | 502 | `bad_peer_response` |
| any other gRPC error | 502 | `peer_error` |
| other methods | 405, `Allow: GET` | `method_not_allowed` |

The identity check catches a stale or wrong registry entry: without it, whatever node answers at that address would be reported as the requested peer. It is a consistency check, not authentication; a hostile process could still claim any ID until CW2 adds mutual TLS.

The RPC is bounded by `-timeout`, which is shorter than the HTTP server's write timeout (2 × `-timeout`), so a 504 can always be written.

## 11. Events (local publish/subscribe)

When something on this node changes, the node announces it on a bus, and the parts of the same process that care about that kind of change receive the announcement. The bus is local to one process: it does not cross to another node. Sending an event to a peer is a separate step, built later on top of this bus.

An event describes a change. It carries four strings and nothing else: no file contents, no tokens, and no timestamp. A timestamp would have to say whether it meant when the change happened or when a subscriber received it, and Week 6 does not need either.

| Field | Meaning | Rule |
|---|---|---|
| `id` | identifies this event in the origin node's history | non-empty, at most 64 bytes, and unique for that origin. The node builds it as `<start-time>-<counter>`, for example `1763254800123456789-1`. The start time is fixed when the process starts and the counter begins at 1, so a restart does not reuse an ID from the previous run, unless the system clock is set backwards |
| `kind` | the topic | non-empty and at most 64 bytes. Week 6 publishes only `file.added`. A subscription may name any valid topic, including one this node does not publish |
| `origin` | the node that produced the event | must pass `config.ValidID`: 1-32 of `A-Z a-z 0-9 _ -` |
| `name` | the file the change is about | must pass `model.ValidFileName`: 1-128 bytes of valid UTF-8; no `/`, `\` or control characters; not `.` or `..` |

```json
{"id": "1763254800123456789-1", "kind": "file.added", "origin": "node-a", "name": "report.txt"}
```

In Week 6, `file.added` means this node accepted that file's metadata into its own catalogue. `POST /v1/files` publishes `file.added` straight after `Catalog.Add` succeeds, and a rejected request publishes nothing. Week 7 moves the same event to after the file bytes are stored. Until then it is a metadata event, not evidence that the bytes are on disk.

Each subscriber has its own queue of 16 events. `New` allows 1-1024; this node uses 16. If that subscriber's queue is full, the new event is dropped for that subscriber only (drop-newest), and every other subscriber still receives it. `Publish` returns how many queues accepted the event (`Delivered`) and how many dropped it (`Dropped`). After the bus is closed, `Publish` returns `ErrClosed`. Publishing never waits for a slow subscriber: a full queue drops the new event instead of blocking, and the publisher does not wait for anyone to read it.

The bus is memory inside one process. A stop loses every queued event, and nothing is replayed after a restart. Each subscriber gets an event at most once, in the order it was published to that subscriber. Acceptance into a queue is not confirmation that the subscriber has processed the event. A missed event is repaired later by comparing file metadata (Week 10), not by replaying the bus.

The bus is created once, by `wireEvents` (`internal/app/events.go`), which `Wire` calls before it creates the `Registry` and the `Catalog`. Only the bus closes a subscriber channel; a consumer is given a read-only channel and only reads. `Cancel` and `Close` may be called any number of times, and each channel is closed at most once. `Cancel` leaves events already queued readable; once they are drained, the channel reports closed. The bus is closed last in `Wire`'s cleanup, after HTTP, gRPC and the sockets have stopped, so nothing can publish into a closed bus during a normal shutdown. Consumers then read whatever is still queued, see the closed channel and stop.

### Consumers and statistics

Each node subscribes three consumers when it starts. The counter counts the `file.added` events it has read. The logger writes one line, `event consumer=logger kind=… id=… origin=… name=…`, and never logs file contents. The peer-logger writes the same shape of line, with `consumer=peer-logger`, for `peer.file.added` events received from other nodes. It does not log file contents either.

`GET /v1/events/stats` returns ten counts, in two groups.

This node's own `file.added` publishes: `published` is how many publish calls succeeded. `delivered` is how many subscriber queues accepted them. There are three `file.added` subscribers (the counter, the logger and the forwarder), so one event adds 3. `dropped` is the dropped-event metric. `publish_errors` counts publish calls that returned an error. `counter_received` equals `published` minus the counter's own drops, once the counter has caught up. It can briefly be lower, because the counter reads in its own goroutine.

Peers: `forward_sent` is deliveries a peer accepted, counted once per peer. `forward_failed` is HTTP tries that failed. `forward_dropped` is events given up after every try. `inbound_accepted` is new events received from peers. `inbound_duplicates` is repeats that were ignored.

An event received from a peer is counted only in `inbound_accepted`, not in `published` or `delivered`. That is why a receiving node can show `published: 0`.

### Forwarding to peers

```text
node-a: POST /v1/files → Catalog.Add → bus "file.added" → forwarder (own queue of 16)
        → HTTP POST http://<peer http_address>/v1/peer/events   (one per registered peer)
node-b: /v1/peer/events → checks → bus "peer.file.added" → peer-logger
```

A Go channel never leaves its process. Only the HTTP request crosses between nodes.

The body is one event as JSON, with the lowercase keys from the example above: `id`, `kind`, `origin`, `name`. Between nodes, only `kind` `file.added` is accepted.

| Status | Body | When |
|---|---|---|
| 202 | `{"status":"accepted"}` | new event, queued on this node's bus (queued, not processed) |
| 200 | `{"status":"duplicate"}` | the same `(origin, id)` was already received; nothing is published again |
| 400 | the decoder's labels (`malformed_json`, `unknown_field`, …) | body is not one valid JSON object |
| 400 | `invalid_event` | a field breaks the event rules |
| 400 | `unsupported_kind` | `kind` is not `file.added` |
| 400 | `event_from_self` | `origin` is this node |
| 403 | `unknown_origin` | `origin` is not in this node's peer registry |
| 405 | `method_not_allowed` | not POST (`Allow: POST`) |
| 413 / 415 | `body_too_large` / `unsupported_media_type` | same rules as every POST |
| 503 | `shutting_down` | the bus is already closed |

Each node runs one forward worker. For each event it POSTs to every peer in the registry. It tries up to 3 times. Each try is limited by the node's `-timeout` (2 s by default), with 200 ms between tries, so one event takes at most about 6.4 s and is then dropped and counted in `forward_dropped`. If one peer fails, the whole event is retried, so peers that already accepted it receive it again and ignore it as a duplicate. Redirects are not followed. A slow or down peer never blocks `POST /v1/files`: the forwarder has its own queue of 16, and when that queue is full the bus drops new events for the forwarder only. Those drops are counted in `dropped`.

A notification does not travel forever. Three rules stop that. A received event is published locally as `peer.file.added`, and no forwarder listens to that topic. The forwarder sends only events whose `origin` is this node. The receiver ignores a repeated `(origin, id)` among the last 256 it has seen.

`origin` is a claim. In this closed lab the registry is the allow-list, but anything that can reach the port can claim to be a registered node. The traffic is plain HTTP on loopback. Week 9 adds TLS and authentication.

An event is only a prompt. Dropping or losing one does not lose anything that was stored. Node B can repair by comparing state: `GET /v1/remote-files?peer_id=node-a` on B fetches A's current catalogue over gRPC, including files whose notifications never arrived. Week 10 makes that comparison periodic, so it happens without anyone asking. It recovers because it reads the current catalogue, not a history of messages, so it does not depend on any one notification arriving. It is not consensus. Each node only learns what the other held at the moment it asked. Nothing makes every node agree on one order of changes, or on a winner when two nodes hold different bytes under the same name. Week 10 adds a deterministic rule for that clash. Agreement across the whole network stays out of scope.

Known limits of this forwarding:

- A node with no registered peers still logs `event forwarded`, but `forward_sent` stays 0.
- A permanent refusal (`403 unknown_origin`) is still tried 3 times. The cost is bounded, and the extra tries do not change the outcome.
- One worker sends to peers one after another within a single try, and all peers share that try's deadline. A slow peer that uses up the deadline makes the peers after it fail in that try too, so with several peers one slow node can cause an event to be dropped for all of them. With two nodes there is only one peer. A later week should use one forward worker per peer.
- The duplicate window is in memory and is forgotten when the process stops.

## 12. File content (Week 7)

`PUT /v1/files/{name}` stores real content. The client declares its expectations in two headers — `X-File-Size` (exact byte count) and `X-File-SHA256` (64 lowercase hex) — and sends the bytes as the raw request body. The body is bounded at 1 MiB + 1 byte by `http.MaxBytesReader`, and the store bounds its own streaming read at the claimed size + 1, so a body one byte over the claim fails without unbounded reading. On a verified commit the node answers `201` when the PUT created the name and `200` when it replaced an earlier version (RFC 9110), with the stored record as JSON in both cases. Which of the two it was is reported by the store from inside the commit critical section, so the answer is exact rather than guessed. The catalogue entry is upserted by the store's commit hook, inside that same commit critical section, so overlapping uploads of the same name can never leave the catalogue advertising one version while the store serves another. Only after the commit does `file.added` publish (section 11): a rejected write is never advertised, and a committed write is never rolled back because an event was dropped. The event runs after the lock is released, so for one name events may arrive in a different order from the commits; that is acceptable because an event is only a prompt to look again, never the record of state.

`GET /v1/files/{name}` returns the committed bytes as `application/octet-stream` with `X-File-Size` and `X-File-SHA256` headers describing exactly those bytes.

Status codes and labels:

| Status | Label | Cause |
|---|---|---|
| 201 | — | the PUT created the name |
| 200 | — | the PUT replaced an earlier version |
| 400 | `invalid_name` / `invalid_claim` / `unreadable_body` / `request_cancelled` | name rejected by the portable rule / missing, negative or malformed size or digest header / the body stream failed part way (a disconnected client) / the request context was cancelled |
| 409 | `integrity_mismatch` | the bytes that arrived did not match the claim (write direction) |
| 413 | `file_too_large` | claimed size above the store maximum |
| 500 | `storage_integrity` | the node's own stored copy failed verification on read (read direction) |
| 404 | `file_not_found` | no committed file under that name |
| 503 | `storage_disabled` | the node runs without `-data-dir` |

`ErrIntegrity` means different things by direction, so the two directions map it differently: from `PUT` it is the client's bytes not matching their claim (409, the client's fault); from `GET` it is the server's own stored copy found damaged (500, the server's fault). Error bodies carry the label only; the detail goes to the node log, never to the client.

The Week 1-6 JSON metadata `POST /v1/files` is retired: a local file can only enter the catalogue through a verified commit, so every catalogue entry is storable. Seeded files remain the start-of-life exception until Week 8's `Recover` rebuilds the catalogue from disk. One node owns one storage root (`-data-dir`, git-ignored under `data/`); a mutex in one process cannot coordinate another process writing to the same directory. Created-vs-replaced resets on restart: the store's in-memory index starts empty until Week 8's `Recover`, so uploading over a file already on disk after a restart answers 201 rather than 200.

## 13. The peer channel on 9444 (Week 10)

Every 9444 route in this section lives on the peer HTTPS listener and
requires a verified client certificate enrolled on `PEER_ROSTER`; the
same listener also carries `/v1/peer/events` from section 11 (whose
checks are the origin binding and registry membership described there).
Full contracts: `docs/membership.md` (the announcement and identity
rules) and `docs/synchronisation.md` (the conflict policy and the
wiring).

- `POST /v1/peer/announce` — the membership heartbeat. The body carries
  the announced `(Incarnation, Sequence)` and address; the identity is
  the handshake's verified certificate, never a JSON field. An accepted
  or stale-but-identical announcement answers 200 (`stale` for the
  latter, refreshing nothing); the response carries the RESPONDER's own
  announcement and lists at most 32 live members — it is the RECEIVING
  side that validates the candidates it keeps. Errors: 403
  `not_enrolled` (identity off the roster), 403 `identity_mismatch`,
  403 `self_announce`, 400 `invalid_announcement`, 503 `busy` (the 8
  handler slots are full) and 503 `table_full`.
- `GET /v1/peer/catalogue` — this node's versioned file records
  (JSON built from `syncstate.Versioned` records), each carrying size,
  SHA-256, `version` and `writer_id`. A record whose bytes the store no
  longer holds is skipped, not served. 403 `not_enrolled`; 405 for a
  non-GET method.
- `GET /v1/peer/files/{name}` — one file's bytes, read through the Week
  7 store so size and digest are re-verified on read. 403
  `not_enrolled`; 400 `invalid_name`; 404 `file_not_found`; 405 for a
  non-GET method.

Also on the client API (8443, reader token — not a 9444 route):

- `GET /v1/membership` — this node's own view: its self announcement, the
  live members with their `(Incarnation, Sequence)`, and the unconfirmed
  candidates.

The receiving side of the same channel: each node's sync workers dial the
9444 endpoints above with per-member clients whose `VerifyConnection` checks
the server certificate's SPIFFE ID equals the member's ID, plan with
`PlanWithConflicts`, and fetch winners under per-name commit ownership.
