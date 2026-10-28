# Implementation log

| Date | Task / commit | Decision and reason | Test run and result | Feedback acted on | Sources |
|---|---|---|---|---|---|
| 2026-10-03 | Week 1 first implemented | Config validation, health handler, shutdown logging. | All tests pass, vet and race clean. | — | R1, R3, R4, R7, R17 |
| 2026-10-28 | Final integration | HTTP now bound before the supplied Wire starts TCP, UDP and gRPC, so a busy HTTP port stops the node before anything else answers. Added port tests, scripts/test-results.sh, the submission README, docs/api-and-protocols.md and the diagrams. | 01-clean-build.txt: clean clone of 2bfc7ba, 6 exit 0. 02-two-node-run.txt: 27 exit 0, 2 non-zero (the expected oversized TCP and malformed UDP rejections). 03-stop-restart.txt: 4 exit 0, 3 non-zero (occupied port, and HTTP gone after the stop). 04/05 node logs: full shutdown lines for every stop. | First run redone: the nodes had been stopped by a helper script, so no shutdown lines were written; Week 4 and 5 records corrected to say so. | R4, R7, R10, R16 |
