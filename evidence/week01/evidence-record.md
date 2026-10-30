# Week 1 Evidence Record

**Student:** 100862089
**Week:** 1 — Base node (CLI + /healthz)
**Repository:** see `repository.txt`
**Tag:** week01
**Commit:** b0aefde (tagged commit; implementation in 317c076)
**Go version:** go1.27.1
**OS:** darwin/arm64 (macOS)

## Evidence index

| File | Shows |
|---|---|
| `01-baseline.txt` | Untouched scaffold: all 5 assessment tests FAIL |
| `02-tests.txt` | `go test -v`, `go vet`, `go test -race` with command lines and exit codes |
| `03-two-node-run.txt` | Two nodes, health checks, wrong-method 405, 6 deliberate startup failures, node A shutdown + restart |

## What was implemented

1. **W01_CONFIG** — `Config.Validate()` checks node ID (1-32 safe chars), HTTP address (loopback host:port), and timeout (above 0, at most 30s). The optional `-tcp`, `-udp` and `-grpc` addresses accept empty (disabled) or a valid loopback address.
2. **W01_HEALTH** — GET /healthz returns `{"node_id":"<id>","status":"ok"}`. Non-GET methods return 405 with Allow: GET and JSON error body.

## Failure diagnosis

The baseline `TestWeek01_OccupiedPort` failed with the config TODO, not with a bind error. `app.Run` calls `c.Validate()` before `net.Listen`, so an unimplemented `Validate` returns an error and the test never reaches the port bind. This means the test validates the wrong failure mode — it confirms that config is checked early, but does not exercise the "port already in use" path until `Validate` is implemented. The fix was completing `W01_CONFIG` first, which unlocked all three app-level tests.

## Commit log

```
$ git log --format='%h %ad %s' --date=iso
8244b55 2026-10-03 11:36:49 +0100 Week 1: validate configuration, health handler, shutdown logging, tests
8c70e72 2026-10-03 11:36:19 +0100 Import Week 1 scaffold, unchanged
b1bc102 2026-10-03 11:36:11 +0100 Repository setup: ignore macOS .DS_Store files
```

Correction added 2026-10-30: the log above came from an earlier attempt at building this history. In the submitted repository the same three commits are `317c076`, `333bdfe` and `30c04cd`. See the history note in `implementation-log.md`.

## Design note (117 words)

Each node is a separate process with its own identity, ports, and state. The node ID (`node-a`) is a logical name; the address (`127.0.0.1:8081`) is a network endpoint. Keeping them separate means the same binary can run as different nodes just by changing flags. Configuration validation checks syntax only and happens before binding — this avoids a check-then-bind race where a port tests free but is taken before the real bind. The health endpoint claims only that this process is responding. It does not prove peers are reachable, data is consistent, or any future service is available. Shutdown uses a fresh context (the main context is already cancelled) and waits for in-flight requests before releasing the port.

## Sources

- Go Authors (n.d.) *Tutorial: Create a Go module*. Available at: https://go.dev/doc/tutorial/create-module (Accessed: 30 October 2026).
- Go Authors (n.d.) *Package flag*. Available at: https://pkg.go.dev/flag (Accessed: 30 October 2026).
- Go Authors (n.d.) *Package net/http*. Available at: https://pkg.go.dev/net/http (Accessed: 30 October 2026).
- Go Authors (n.d.) *Package context*. Available at: https://pkg.go.dev/context (Accessed: 30 October 2026).

## AI-use statement

Added 2026-10-30: No AI assistant was used for the Week 1 work. While preparing the final submission, Claude (Anthropic) added this record's header fields, the commit correction above, the word-count correction and the source list.
