# 6CC545 CW1 source

The Go module for the CW1 node (`example.edu/6cc545/cw1`), built on the module's Week 1-5 scaffolds. The submission README one level up is the entry point: it has the full run order, ports, API summary and known limitations.

## Build and test

```text
go build ./...
go test ./... -count=1 -timeout 60s
go vet ./...
go test -race ./... -count=1 -timeout 120s
sh scripts/test-results.sh      # writes ../docs/test-results.txt
```

The supplied acceptance tests are `TestWeek0N_*` and `TestSmoke_*`; the others are additions. `scripts/generate.sh` regenerates the gRPC bindings with the pinned plugins (see `DEPENDENCIES.md`).

## Start two nodes

Bash: `sh scripts/run-node-a.sh` and, in another terminal, `sh scripts/run-node-b.sh`.
PowerShell: `./scripts/run-node-a.ps1` and `./scripts/run-node-b.ps1`.
Each script builds `bin/node` and runs it in the foreground with HTTP, TCP, UDP, gRPC and its seed file enabled. Ctrl+C stops it.

| Node | HTTP | TCP | UDP | gRPC |
|---|---|---|---|---|
| node-a | 127.0.0.1:8081 | 127.0.0.1:7001 | 127.0.0.1:7101 | 127.0.0.1:9091 |
| node-b | 127.0.0.1:8082 | 127.0.0.1:7002 | 127.0.0.1:7102 | 127.0.0.1:9092 |

## Safety

Loopback and synthetic test data only. These services have no TLS or authentication and must not be exposed to other networks.
