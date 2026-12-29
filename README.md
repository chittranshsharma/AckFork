# AckFork

**Did the fix repair what customers were promised, or did the service just stop answering?**

![AckFork showing two receipts for seat A17, a timeline of the network split, and the evidence behind the first receipt](docs/images/opening.png)

A reservation service told Asha she had seat A17. It told Kabir the same thing. The replicas agree in the end, so checking the database finds nothing wrong.

AckFork is a local workbench for reviewing the change that is supposed to fix this. It reproduces the failure in a deterministic Raft lab, runs the old and the new build on the same inputs, judges what clients were told, shrinks the failure, and exports it as a Go test.

It is a laboratory for one contract: one item, free at the start, sold once and never released. It is not a database and not a general consistency checker.

## Quick start

You need Go 1.24 or later. Dependencies and the built web app are in the repository.

```sh
git clone https://github.com/chittranshsharma/AckFork.git
cd AckFork
go run ./cmd/ackfork build     # compiles the five example services under builds/
go run ./cmd/ackfork serve     # http://127.0.0.1:7117
```

Without Go, serve `web/dist` with any static file server, for example `npx serve web/dist`. The same engine runs in the browser as WebAssembly. Or open `examples/cases/mixed-5.report.html`, a recorded case that needs nothing at all.

## What it does

### Review a change

![A comparison that reads Fixed on This Case, with ten inputs reduced to five and the reason each one stayed](docs/images/compare.png)

Give two builds the same recipe. The answer is one of ten decisions, and only one of them is a fix. Silence, refusing everyone and trading one bug for another are not.

```sh
go run ./cmd/ackfork review last-seat
```

```text
decision   fixed-on-this-case
full case  two separate builds
           The baseline breaks the contract. The candidate keeps it and answers everyone in time.
               baseline early         candidate safe
contract       violated               legal
progress       satisfied              satisfied
protocol       passed                 passed
evidence       complete               complete
control no faults      ok true  contract legal, progress satisfied, asha won
control claims swapped ok true  contract legal, progress satisfied, kabir won
control next seed      ok true  contract legal, progress satisfied, kabir won
```

The protocol passed on both sides. Consensus never broke. The service answered before consensus was done.

Add `-reduce -export my-case -check-export` to shrink the failure, write a Go test, and run that test against the faulty build, the fix, and two builds that only hide the bug.

### Audit your own history

![An imported client recording that breaks the contract, with what clients saw and what the recording cannot show](docs/images/audit.png)

Record what your clients sent and saw, then judge it. No simulator, no servers, no credentials.

```sh
go run ./examples/seatservice -bug > history.jsonl     # an unrelated HTTP service with a real race
go run ./cmd/ackfork audit history.jsonl               # exit 1, names the two records
```

The [format](docs/history-format.md) is one JSON object per line. `capture/` records it from Go tests.

### Explore a failure

Step through time, see which disks held a claim when the answer left, change what happens next and run that as a branch. The original run never changes.

## How it works

```mermaid
flowchart LR
  R[Recipe: inputs, faults, seed] --> L[Lab: one scheduler]
  L <--> C[Raft step function]
  L <--> P[Responder: safe or faulty]
  L --> H[Client history]
  L --> T[Event trace]
  X[Your own JSONL] --> O
  H --> O[Contract checker]
  T --> J[Progress and protocol checks]
  O --> D[Decision]
  J --> D
  D --> S[Reducer] --> G[Go test, case file, report page]
```

The checker works from client records alone. It never sees the trace, the policy name or a stored verdict. [docs/design.md](docs/design.md) explains the decisions, the storage format and the trust boundaries.

## Measured results

Every number comes from a command in [docs/benchmarks.md](docs/benchmarks.md). Raw output is in [docs/evidence](docs/evidence). The faulty responder is wrong on purpose.

**2,100 seeded schedules**

| | Safe responder | Early confirmation |
|---|---|---|
| Schedules | 1,050 | 1,050 |
| Broken promises | 0 | 324 |
| Broken Raft rules | 0 | 0 |

**Shrinking 117 held-out failures**, frozen by hash before any strategy ran on them

| | Failure only | Recovery-aware | Paired |
|---|---|---|---|
| Smaller case still shows a valid fix | 81 | 117 | 117 |
| Search runs | 1,203 | 1,563 | 3,898 |
| Search and verification runs | 2,031 | 2,499 | 4,834 |
| Cases that also harm a new customer | 13 | 6 | 4 |

Paired reduction checks the fix at every step and was the original idea here. A cheap rule matched it: never leave a fault open that the original ended. That took **59.9% fewer search runs**, or **48.3% fewer runs once verification is counted**. Paired reduction keeps a guarantee the rule lacks, and a test pins a case where the rule fails.

**Also**: 28 of 28 deliberately broken rules were caught by tests. Stepping through a 5,174-event trace took 16.8 ms per step in the median and 52.4 ms at the 95th percentile.

## Limitations

- **Simulated.** Network, clock, disks and power loss are simulated. The file log and process kills are real. No power cut was tested.
- **Not a proof.** A verdict covers one history. The sweep covers the schedules it lists.
- **One contract.** No release, refund, expiry, transfer or quantity.
- **Windows:** `scripts\verify.ps1` passed on Windows with Go 1.27.5, including the Go tests, regression checks and local server startup. macOS has only been cross-compiled locally.
- **Held-out is not external.** The corpus was made for this project by an AI agent that could not see the reducer. It has two kinds of failure. [Its known biases](docs/held-out-corpus.md).
- **Not compared with other tools.** Deterministic simulation, trace reduction and linearizability checking all have better-known ones, [credited here](docs/design.md#prior-work). None was run.
- **No outside users or reviewers.** There is no usability evidence.
- **Separate builds are trusted code.** They are not sandboxed.

## Tests

```sh
go test ./...
go run ./scripts/mutate                  # breaks 28 rules, one at a time
cd web && npm ci && npm run check && npm run build && npm test
npx playwright install chromium && npm run e2e
```

`regress/cases/` holds two exported regressions. Point them at any build:

```sh
ACKFORK_TARGET=early go test -count=1 ./regress/cases/last-seat      # red, on purpose
```

```powershell
$env:ACKFORK_TARGET="early"; go test -count=1 ./regress/cases/last-seat; Remove-Item Env:ACKFORK_TARGET
powershell -ExecutionPolicy Bypass -File scripts\verify.ps1
```

## Credits

[Porcupine](https://github.com/anishathalye/porcupine) (MIT, vendored) is one of the two history checkers. The consensus code follows [the Raft paper](https://raft.github.io/raft.pdf) and copies no implementation.

## Use of AI

The code, tests and documents were written with Claude, an AI assistant, under the author's direction. Separate AI agents wrote the held-out benchmark cases and did the audits listed in [docs/design.md](docs/design.md#second-audit). They were independent of the code they tested, not of the project. No outside person has reviewed it.

## License

[MIT](LICENSE), Copyright (c) 2026 Chittransh Sharma. Bundled code from other projects keeps its own terms, listed in [THIRD_PARTY_LICENSES.txt](THIRD_PARTY_LICENSES.txt).
