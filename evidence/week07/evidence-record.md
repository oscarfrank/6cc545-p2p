# Week 7 Evidence Record (CW2)

## CW2 evidence record (template fields)

**Student number:** 100862089
**Week and task:** Week 7, concurrent file storage and integrity (Tasks 7.1-7.8)
**Immutable tag and full commit hash:** tag `week07`, on the final Week 7 commit `a0a78b191e13f451f632eb8e5b1c10b6996ceb62`, which changes documentation only (`docs/test-results.txt`); `git rev-parse week07^{commit}` prints its full hash. No commit after `8063c18` (the Task 7.6 code commit) changes any Go source. Evidence provenance, file by file: `01-baseline.txt` was captured at tag `week06`; `02-scaffold-import.txt` at the scaffold import; `03-fault-injection.txt` faults A-C at `9359486` and fault D at `a0a78b1`; `04-tests.txt`, `05-live-upload.txt` and `06-node-a.log` at `8063c18`; `07-concurrent-content.txt` at `a0a78b1`.
**Date/time and timezone:** 18 November 2026, WAT (UTC+01:00). Fault injection 19:08-20:31 (faults A-C) and 21:47 (fault D); test list 21:36:08; live upload run 21:37:31-21:37:59; concurrent-content check 21:47.
**OS, architecture, go version, CGO_ENABLED, C compiler:** macOS, darwin/arm64, go1.27.1, `CGO_ENABLED=1`, `CC=cc` (Apple clang), as recorded at the top of `04-tests.txt`.
**Docker/Compose versions and image digest where relevant:** not relevant; Week 7 uses no containers.
**Exact command and working directory:** every command is written in its transcript with its exit code. Tests ran in `source/`. The live run started node A with `sh scripts/run-node-a.sh` in its own terminal, stopped with Ctrl+C.
**Expected behaviour and requirement IDs:**
- CW2-AT2: a file can be received, validated, committed and read back; unsafe names and excessive input are rejected; SHA-256 metadata is verified against the bytes.
- CW2-AT7: failures are bounded and reported (bad claims, torn bodies, disconnected clients), and shutdown is clean.
- CW2-RT0: all CW1 behaviour and tests still pass.
**Observed output:** complete transcripts are listed in the evidence index below. Nothing in them is sensitive: no tokens, passwords or personal data.
**Pass / fail / not run and explanation:** pass.
- All five supplied storage acceptance tests pass, with and without `-race`, including the 12-goroutine same-name consistency test.
- The full suite, `go test -race -tags acceptance ./...` and `go test -race ./...` exit 0.
- The live run matches every expected result: 201 on create, 200 on read-back, 400/409/413 on the rejected name, wrong digest and oversize claim, one committed file on disk, one event published.
**Interpretation and limit of what the test establishes:**
- "No races detected" means no races in the paths that were run; it is not a proof for every execution.
- The concurrency tests prove one complete version per read, not that readers always see the newest version.
- The fault-injection rates are measured on scratch copies of the four specific injected faults, not on all possible concurrency bugs.
- Storage gives atomic visibility, not crash durability: nothing fsyncs the file or its directory, so a power loss can lose a committed write or its rename.
- A Week 6 log line can mislead: with no peers registered the node still logs `event forwarded ... tries=1` while `forward_sent` stays 0. Noted as a limit to tidy in Week 8; it does not affect any counter or behaviour.
**Failure correction and next action:** see "Failures found and corrected" below.
**AI/source acknowledgement:** see the AI-use statement and Sources below.

## 1. What was built

- `internal/storage`: `ValidateName` (portable ASCII rule, Windows reserved basenames), `Put`/`PutReport` (staged temporary file, bounded streaming, verified size and digest, atomic rename under the write lock, cleanup on every failure), `Open` (metadata first, bounded copy, size and digest verified), `Snapshot` (sorted detached copy), and the commit hook that runs inside the commit critical section.
- `PUT /v1/files/{name}` and `GET /v1/files/{name}` in `internal/httpapi`: claims in headers, labels-only errors, RFC 9110 status codes (201 created, 200 replaced) taken from the commit itself.
- One store per node from `-data-dir`; the catalogue is updated only inside the store's successful commit flow (`httpapi.CatalogueHook`), so every catalogue entry is storable. The JSON metadata `POST /v1/files` is retired.
- `cmd/request` gained a repeatable `-header` flag.

## 2. Lock scope, temporary files, event timing, restart

**Lock scope.** One `RWMutex` guards the metadata map, the visibility transition and the commit hook together. `Put` streams to its temporary file outside the lock (a slow client cannot stall readers or other writers), then takes the write lock for rename + map update + hook as one critical section. `Open` takes the read lock across the metadata lookup, the file open and the read of the bounded copy, so a read can never pair new bytes with old metadata. A writer waits for reads in progress; the wait is bounded by the time it takes to read at most the store maximum in bytes. Readers cannot starve a writer: Go's `RWMutex` blocks new readers once a writer is waiting.

**Temporary files.** Dot-prefixed, created by `os.CreateTemp` in the storage root: `ValidateName` can never accept one, so a temporary cannot collide with a stored name, and Week 8's `Recover` can recognise leftovers by the same convention. A single deferred removal covers every failure path — reader error, size or digest mismatch, close error, cancellation during streaming, failed rename. Fault injection shows why the design is needed: written straight to the visible path, a replacement is a partial file to every reader that opens it mid-write (100/100 runs, `03-fault-injection.txt`).

**Event timing.** `file.added` publishes only after the verified commit, never before: a failed write is never advertised, and a committed one is never rolled back for a dropped event. The event runs after the lock is released, so for one name events may arrive in a different order from the commits; that is acceptable because an event is only a prompt to look again, never the record of state. Week 10's reconciliation is the repair for anything missed.

**Restart behaviour.** Nothing is rebuilt yet: the store's in-memory index starts empty, so a file already on disk is invisible (404 on read) and uploading over it answers 201 rather than 200. Week 8's `Recover` rebuilds committed metadata from disk, removes leftover temporaries and revalidates names, sizes and hashes.

**Platform.** Atomic visibility was tested on macOS (APFS); the module's teaching deployment is Linux, where a same-filesystem rename is equally atomic. The bounded-copy `Open` means no file handle outlives the call, so the design also works where an open file can block a rename.

## 3. Discussion

**Why a catalogue update inside the commit.** The integration guide warns against "a second mutable catalogue becoming inconsistent with actual content". The first wiring updated the catalogue after `Put` returned; an AI review probe showed two overlapping uploads of one name could invert the order and leave the catalogue advertising an old version for good. The commit hook moves the update inside the store's write lock, which is the guide's other sanctioned option: update the catalogue only within the successful commit flow. A deterministic test proves the hook runs under the lock (a blocked hook keeps a reader from seeing the file), and a scratch copy with the hook moved outside the lock fails it in 20 of 20 runs.

**Claims are not facts.** The client's size and digest are expectations; the store verifies them against the bytes that arrive. A malformed claim is `ErrInvalidClaim` (400), a well-formed claim the bytes fail to match is `ErrIntegrity` (409 on write), and the server's own stored copy found damaged is also `ErrIntegrity` but 500 on read — the direction decides, not the error value.

## 4. Failures found and corrected

- **Uppercase reserved names accepted.** My own unsafe-name test caught `CON` and `COM1.csv` passing because the reserved-basename lookup was not lowercased. Fixed; the reject list now covers PRN, COM0/LPT0 and the rest, per Microsoft's current naming documentation.
- **Catalogue could disagree with the store.** The first 7.6 wiring ran the catalogue `Set` after `Put` returned; overlapping same-name uploads could invert it (found by the AI review). Fixed by the commit hook inside the critical section.
- **Disconnected client answered 500.** A body read error fell to the default error case (found by the AI review); fixed with the `unreadable_body` label (400), leaving `request_cancelled` for a cancelled request context.
- **Path redactions.** The `go env GOMOD` path in `02-scaffold-import.txt` and `04-tests.txt` was replaced with `<repo>` after capture, for anonymous marking; nothing else in those transcripts changed.

## 5. Evidence index

| File | Shows |
|---|---|
| `01-baseline.txt` | At tag `week06`: build, vet, full suite, events acceptance and race all exit 0 before any Week 7 change |
| `02-scaffold-import.txt` | The scaffold imported unchanged: smoke passes, storage acceptance fails at the five TODOs |
| `03-fault-injection.txt` | Three concurrency faults on scratch copies, each caught 100/100 runs, with diffs, counts and real failure lines |
| `04-tests.txt` | The workbook's Task 7.7 command list: environment record, the four commands, and `go test -race ./...` across the repo, all exit 0 |
| `05-live-upload.txt` | Live run against node A: 201 create, 200 read-back, 400 rejected name, 409 wrong digest, 413 oversize claim, one file on disk, one event published |
| `06-node-a.log` | The node's own log for the live run: request lines, the storage detail behind each error label, and a graceful Ctrl+C shutdown |
| `07-concurrent-content.txt` | The concurrency tests verbose under `-race`, supplied and mine, each `--- PASS`: the explicit concurrent-content check the workbook asks for |

## Sources

- Go Authors (n.d.) *The Go Memory Model*. https://go.dev/ref/mem (Accessed: 18 November 2026).
- Go Authors (n.d.) *crypto/sha256*. https://pkg.go.dev/crypto/sha256 (Accessed: 18 November 2026).
- Go Authors (n.d.) *os.Rename*. https://pkg.go.dev/os#Rename (Accessed: 18 November 2026).
- Go Authors (n.d.) *Data Race Detector*. https://go.dev/doc/articles/race_detector (Accessed: 18 November 2026).
- Microsoft (n.d.) *Naming Files, Paths, and Namespaces*. https://learn.microsoft.com/en-us/windows/win32/fileio/naming-a-file (Accessed: 18 November 2026).

## AI-use statement

An AI assistant (Claude Code) was used to research workbook concepts, review code and documentation, and suggest test cases and the fault-injection experiments. Its review found the catalogue inversion, the 500 on a disconnected client, and the 201/200 status-code question, all fixed by changes I made myself; it also measured the single-read version of the concurrency test whose detection rate is cited as an AI review in `03-fault-injection.txt`. Affected parts: `internal/storage` and its tests, `internal/httpapi`, `internal/app`, `internal/state`, `internal/config`, `cmd/request`, `implementation-log.md` and the Week 7 evidence. All code, tests and documentation are my own work; the AI made no edits. The detection rates recorded in the evidence are from my own runs, and I verified every change by running the tests and check scripts. The full statement for the week is in `implementation-log.md`.

## Corrections after tagging

The week07 tag was left in place; these corrections are documentation-only
commits after it: 212a500 (the corrections themselves), 6616171 (this
note), a5c8adc (naming the AI review in the log's problems column), and one
further follow-up that updated this note. Corrected: the provenance of each
evidence file (01-03 were captured before the Task 7.6 commit); the
test-list time (21:36, not 21:26); "two specific faults" to four; fault D
added to 03-fault-injection.txt with its own transcript, so the quoted
20-of-20 number has output behind it; the two fault-D command lines in
03-fault-injection.txt now show the scratch path as <scratch>, matching the
captured diff output (the command echoes had named a directory the run did
not use — the output lines were never touched); the concurrent-content
check made explicit in 07-concurrent-content.txt; the AI-use statements
name the AI review as the source of the catalogue inversion,
disconnected-client and 201/200 findings, and list the affected parts in
full; and a noted Week 8 limit for the event-forwarded log line with no
peers registered.
