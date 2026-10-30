# Week 2 Evidence Record

**Student:** 100862089
**Week:** 2 — Design and test a JSON REST resource
**Repository:** see `repository.txt`
**Tag:** week02
**Commit:** a5f54a9 (tagged commit; implementation in f780d9c)
**Go version:** go1.27.1
**OS:** darwin/arm64 (macOS)

## What was built

- `GET /v1/status` and `POST /v1/status` on a simulated status resource
- `DecodeOne`: bounded decoder enforcing media type, 4096-byte body cap, single-object shape, duplicate-key rejection, unknown-field rejection
- `state.Status`: concurrency-safe status store with `sync.RWMutex`, validates before mutating
- Request ID middleware: `X-Request-ID` on every response, one log line per request
- Invariant: a rejected POST must leave the stored status unchanged
- The decoder and status handler are written inside the supplied `internal/httpapi/rest.go`, using its `MaxBody`, `InputError` and `RejectInput`. The supplied `internal/state/status.go` is used unchanged.

## Design choices

- **200, not 201 for POST.** The POST replaces an existing resource's representation. 201 would mean a new resource was created at a new URL, which suits Week 3's `POST /v1/peers` instead.
- **Status rule in the state package.** `state.Status.Set` owns the allowed values (`healthy`, `degraded`), so any future transport (gRPC) can reuse the same validation without going through HTTP.
- **One resource per URL.** `/healthz`, `/v1/status`, and later `/v1/peers` each answer a different question. Keeping them at separate URLs means each can be tested in isolation, status codes stay meaningful, and a client only gets the data it asked for. A single "do everything" endpoint would conflate errors and make the API harder to evolve.
- **400, 413 and 415 are kept separate.** A wrong media type, an oversized body, and a malformed value are different failures with different causes. Collapsing them into one code would force the client to parse the error label to understand what to fix, and would hide the fact that 413 and 415 are rejected before the body is fully read, while 400 means the body was read and found invalid.
- **Body read through `http.MaxBytesReader`, not `Content-Length`.** A chunked body has no `Content-Length` and a malicious client can lie about it.
- **Validate a candidate before mutating.** The handler decodes into a temporary value, validates it against the state rules, and only then stores it. A rejected request never touches the stored value.

## Key findings

- `encoding/json` keeps the last of duplicate keys and matches names with Unicode case folding (`ſtatus` = `status`). A `{"status":"broken","status":"degraded"}` body would set the status to `degraded` even though the first value is invalid. Fixed by scanning for duplicate keys with folding-aware comparison before decoding.
- `null` decodes into a struct as a silent no-op. Caught by checking the first byte of trimmed input before decoding.
- Wrapping `http.ResponseWriter` in middleware silently disables `http.MaxBytesReader`'s connection-close signal on oversized requests. The status recorder implements `Unwrap()` so `baseWriter` can reach the real writer.

## Limitations

- `encoding/json` matches keys case-insensitively, so `{"Status":"degraded"}` is accepted. Duplicates are caught, but case variants on their own are not rejected.
- The duplicate-key check covers top-level keys only. No current request has nested objects.
- No version or ETag on the status resource; two concurrent POSTs have a last-write-wins race.
- Only loopback addresses; no TLS or authentication. Do not expose these ports.

## Sources

- Fielding, R., Nottingham, M. and Reschke, J. (eds.) (2022) *HTTP semantics*. RFC 9110. Internet Engineering Task Force. Available at: https://www.rfc-editor.org/rfc/rfc9110 (Accessed: 22 October 2026).
- Go Authors (n.d.) *Package net/http*. Available at: https://pkg.go.dev/net/http (Accessed: 22 October 2026).
- Go Authors (n.d.) *Package encoding/json*. Available at: https://pkg.go.dev/encoding/json (Accessed: 22 October 2026).
- Go Authors (n.d.) *Package mime*. Available at: https://pkg.go.dev/mime (Accessed: 22 October 2026).

## Evidence index

| File | Shows |
|---|---|
| `01-baseline.txt` | Untouched Week 2 scaffold, TODOs not yet implemented |
| `02-tests.txt` | Week 2 tests, verbose: the supplied `TestWeek02_REST` plus the decode, duplicate-key, two-node and status tests, with exit code |
| `03-full-suite.txt` | `go vet ./...`, `go test ./...` and `go test -race ./...` with exit codes |
| `04-api-run.txt` | 23 checks: GET, POST degraded, 8 rejections with reads after each, X-Request-ID, two-node proof, non-mutation |

## Test results

All Week 1 regression tests pass. Week 2 additions:
- `TestWeek02_REST`: 13 cases (valid update, charset, malformed, unknown field, invalid, two objects, null, array, missing/wrong media type, oversized, unsupported method) — each checks stored state after the request
- `TestDecodeBoundaries`: 4 cases (one byte over limit, empty body, wrong charset, wrong field type)
- `TestDuplicateKeysRejected`: 3 cases (exact duplicate, case-insensitive, folding)
- `TestTwoNodesKeepSeparateStatus`: changing A does not affect B
- `TestStatusStartsHealthyAndRejectsUnknownValues`, `TestStatusConcurrentAccess`

`go vet`: clean. `go test -race`: clean.

## AI-use statement

An AI assistant was used to explain the workbook tasks (the decode-before-mutate pattern, the check order for request validation), suggest edge cases for boundary testing (duplicate keys, Unicode folding, null-as-silent-no-op), and help draft comments and this evidence record. All code changes are my own work and were verified by running the tests, vet, race detector, and the live two-node runs recorded in the evidence files.