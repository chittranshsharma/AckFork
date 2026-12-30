![AckFork — One seat. Two confirmations.](docs/images/ackfork.svg)

<div align="center">

[![CI](https://github.com/chittranshsharma/AckFork/actions/workflows/test.yml/badge.svg?branch=main)](https://github.com/chittranshsharma/AckFork/actions/workflows/test.yml)
[![Go](https://img.shields.io/badge/Go-1.24%2B-007d9c?logo=go&logoColor=white)](go.mod)
[![WebAssembly](https://img.shields.io/badge/WebAssembly-browser_engine-5548bd?logo=webassembly&logoColor=white)](cmd/wasm)
[![License](https://img.shields.io/badge/license-MIT-128273)](LICENSE)

**[Run the demo](#quick-start) · [Inspect the failure](#the-failure) · [Architecture](#architecture) · [Benchmarks](#benchmarks) · [CLI reference](docs/interfaces.md)**

</div>

# AckFork

**A time-travel debugger for distributed systems that turns a double booking into a failing Go test.** Replay a three-node Raft cluster, change the fate of one message, then run two builds against the same failure.

| 2,100 simulated runs | 324 double bookings | 0 Raft invariant violations |
|:---:|:---:|:---:|
| Seven workload families | All from early confirmation | Across both versions |

The replicas agreed on the final owner. **The customers had two receipts.** [Reproduce the sweep](docs/benchmarks.md).

![The A17 timeline with the network split, two customer receipts and evidence that the first reply left before commit](docs/images/opening.png)

## Quick start

With **Go 1.24+**, the vendored dependencies and prebuilt UI are enough to run the lab.

```sh
git clone https://github.com/chittranshsharma/AckFork.git
cd AckFork
go run ./cmd/ackfork build
go run ./cmd/ackfork serve
```

Open **[localhost:7117](http://127.0.0.1:7117)**. Select **Unsupported Answer** to see Asha’s receipt, then **Contradiction** to jump to the moment Kabir gets his. Choose **Compare Safe Run** to test the fix.

- **No Go installed?** Open [the standalone recording](examples/cases/mixed-5.report.html) from your downloaded copy. For interactive simulation, run `npx serve web/dist` and open the URL it prints.
- **Prefer the terminal?** Run `go run ./scripts/check` for a guided tour that checks each command’s exit code.

## The failure

At tick **242**, Asha gets a confirmation for A17. Only **one of three** replicas has her claim on disk. The service needs two. A partition isolates the leader, the other replicas elect a new one, and Kabir gets the same seat. Asha’s entry never commits.

| What you check | What you find |
|---|---|
| Final replica state | One owner. All replicas agree. |
| Raft protocol | Every monitored invariant holds. |
| Client history | Two successful claims for a seat that can never be released. |

The bug lives at the boundary between **appending a log entry** and **promising the result to a customer**. The [faulty responder](teaching/teaching.go) answers at proposal time. The safe responder waits for the committed operation to be applied.

### Fork the execution

Pause at an event and open **Change**. Pick a pending message, hold or drop it, then run a branch. The debugger preserves the parent and shows both the first changed event and the first change a customer could observe.

Checkpoints preserve pending deliveries, timers and replica state. Adjacent events can share a tick and still lead to different futures. Atomic steps show their boundaries. [See the scheduler](lab/branch.go) · [Inspect 420 replay comparisons](docs/evidence/v2/travel.jsonl)

### Shrink the failure into a regression

![A full and reduced comparison with ten inputs reduced to five and an explanation for each remaining input](docs/images/compare.png)

```sh
go run ./cmd/ackfork review last-seat -reduce -export my-case -check-export
```

The exported test exercises four behaviors. A candidate has to keep the contract **and** answer its customers in time.

| Build | Expected test result | Reason |
|---|---|---|
| `early` | 🔴 Fail | Confirms before commit |
| `silent` | 🔴 Fail | Leaves a claim unanswered |
| `refuse` | 🔴 Fail | Reports an empty seat as occupied |
| `safe` | 🟢 Pass | Waits for application and returns a consistent answer |

A reduced pass cannot override a failure on the original schedule. [Browse the exported Go tests](regress/cases) · [Read the decision rules](review/compare.go)

## Architecture

```mermaid
flowchart TD
  R[Seed + workload + faults] --> S[Deterministic scheduler]
  S <--> N[Three Raft replicas]
  S --> T[Event trace + checkpoints]
  T --> B[Branch at an event]
  B -->|Edited future| S
  S --> H[Customer observations]
  E[External HTTP service or JSONL] --> H
  H --> O[Independent history checker]
  O --> V[Build comparison]
  T --> P[Protocol + progress checks]
  P --> V
  V --> D[Failure reducer]
  D --> G[Go regression test]
  D --> C[Replayable case + evidence]
```

| Layer | Implementation |
|---|---|
| [Consensus](raft) · [Storage](storage) | Elections, replication, snapshots, write-ahead log and recovery after process kills |
| [Simulation](lab) | Virtual clocks, partitions, retries, crashes and checkpoint restoration |
| [History checker](history) | Direct contradiction witnesses, Porcupine and bounded exhaustive search over legal orders |
| [Review](review) | Separate executables, deadline checks, control runs and four reduction strategies |
| [Evidence](evidence) | Build identities, replay checks, reproducible builds and optional Ed25519 signatures |
| [Workbench](web/src) | React and TypeScript with the same Go engine running locally or in WebAssembly |

The history checker receives only client observations. It cannot consult the simulated leader’s state or the name of the fault. [Engineering notes](docs/design.md)

## Benchmarks

### What does it cost to preserve a valid fix?

On **128 frozen failures across seven mechanisms**, hybrid reduction preserved every valid comparison with **30.1% fewer total engine runs** than paired reduction.

| Strategy | Valid comparisons | Search runs | Including verification | Inputs left |
|---|---:|---:|---:|---:|
| Baseline only | 93/128 | 2,844 | 3,766 | 844 |
| Recovery-aware | 127/128 | **2,801** | **3,822** | 907 |
| Paired | 128/128 | 5,953 | 6,977 | 873 |
| **Hybrid** | **128/128** | 3,856 | 4,880 | 872 |

Recovery-aware was cheapest. It lost one valid comparison. Hybrid tries inexpensive removals first, then verifies the candidate and rolls back guesses that lose the fix. On the [earlier 117 cases](docs/benchmarks.md#reduction), recovery-aware matched paired at lower cost.

### What else was measured?

| Experiment | Result |
|---|---|
| [Safe vs. early confirmation](docs/benchmarks.md) | 0 vs. 324 violations on the same 1,050 schedules per version |
| [Checkpoint restoration](docs/evidence/v2/travel.jsonl) | 420/420 branches matched replay from zero |
| [Python + SQLite](docs/evidence/v2/external-last-seat.json) | Under a coordinated race, v1 failed 30/30 runs and v2 passed 30/30 |
| [Porcupine and picire](docs/comparison.md) | Porcupine was faster on legal histories. picire’s ddmin used 4% fewer runs than paired reduction. |

[Raw results](docs/evidence/v2) · [Evaluation protocol](docs/v2-evaluation.md) · [Reproduction commands](docs/benchmarks.md)

## Bring your own service

<details>
<summary><strong>Audit a JSONL recording without running a cluster</strong></summary>

![Client history audit showing the conflicting receipts and the limits of the evidence](docs/images/audit.png)

```sh
go run ./examples/seatservice -bug > history.jsonl
go run ./cmd/ackfork audit history.jsonl
```

The second command intentionally exits with code 1 and identifies the conflicting records. Use the [recording format](docs/history-format.md) or the [Go recorder](capture) for your own tests.

</details>

<details>
<summary><strong>Reproduce a race against a real HTTP service</strong></summary>

```sh
go run ./cmd/ackfork external examples/booking/last-seat.json -targets examples/booking/targets.json -baseline v1 -candidate v2 -out evidence.json
```

Requires Python 3. The adapter coordinates concurrent requests to a SQLite service. You can also restart the process, drop a request or withhold a reply. [Adapter guide](docs/external-services.md)

</details>

<details>
<summary><strong>Share a case and verify it from source</strong></summary>

```sh
go run ./cmd/ackfork review last-seat -reduce -case case.json
go run ./cmd/ackfork seal case.json -out sealed.json
go run ./cmd/ackfork verify -replay -rebuild sealed.json
```

Integrity, replay, reduction, binary reproduction and publisher identity have separate results. [Trust model](docs/trust.md)

</details>

## Scope and limitations

- **Contract.** A single item starts free, can be claimed once and is never released. There are no refunds, transfers or expirations.
- **Simulation.** Network, clock and power loss are simulated. File writes and process kills are real. External services use real threads, so exact replay is unavailable.
- **Evidence.** Results cover the tested histories. The faults and workloads are project-authored. There has been no outside human review or user study.
- **Execution.** Registered builds and service adapters run as trusted local programs without sandboxing. Legacy traces lack policy identity bindings.

[Verified V2 CI run](https://github.com/chittranshsharma/AckFork/actions/runs/52787109157) · Linux, Windows, macOS, browser tests and reproducible builds.

## Tests

```sh
go test ./...
go run ./scripts/mutate                  # breaks 82 rules, one at a time
go run ./scripts/repro                   # builds everything twice and compares
cd web && npm ci && npm run check && npm run build && npm test
npx playwright install chromium && npm run e2e     # or set CHROME_PATH to an installed Chrome
```

`go run ./scripts/check -full` runs all of this and every experiment behind the numbers above. It needs Node, Python 3.10, a Chromium for Playwright and a network connection.

`regress/cases/` holds eight exported regressions, and `regress/services/` one for the SQLite service. Point them at any build:

```sh
ACKFORK_TARGET=early go test -count=1 ./regress/cases/last-seat      # red, on purpose
```

```powershell
$env:ACKFORK_TARGET="early"; go test -count=1 ./regress/cases/last-seat; Remove-Item Env:ACKFORK_TARGET
powershell -ExecutionPolicy Bypass -File scripts\verify.ps1
```

## Documents

| | |
|---|---|
| [Design](docs/design.md) | How it works and why |
| [Failure catalogue](docs/failures.md) | Causes, triggers, symptoms |
| [Real services](docs/external-services.md) | Quickstart and protocol |
| [Trust model](docs/trust.md) | What a result file proves, signing, reproducible builds |
| [Measurements](docs/benchmarks.md), [rules of the experiment](docs/v2-evaluation.md), [other tools](docs/comparison.md) | |
| [Commands and requests](docs/interfaces.md) | Exit codes, bodies, tests, coverage |
| [Version 1 to 2](docs/migration.md) | What changed |
| [Acceptance report](docs/v2-acceptance.md) | Requirement by requirement, with what is missing |

## Credits

[Porcupine](https://github.com/anishathalye/porcupine) (MIT, vendored) is one of the two history checkers. [picire](https://github.com/renatahodovan/picire) (BSD-3-Clause) is downloaded by the comparison script and not part of this repository. The consensus code follows [the Raft paper](https://raft.github.io/raft.pdf) and copies no implementation.

## Use of AI

The code, tests and documents were developed with Claude and Codex under the author's direction. Separate AI agents wrote the held-out benchmark cases and did the audits listed in [docs/design.md](docs/design.md#second-audit) and [docs/v2-acceptance.md](docs/v2-acceptance.md#reviews). They were independent of the code they tested, not of the project. No outside person has reviewed it.

## License

[MIT](LICENSE), Copyright (c) 2026 Chittransh Sharma. Bundled code from other projects keeps its own terms, listed in [THIRD_PARTY_LICENSES.txt](THIRD_PARTY_LICENSES.txt).
