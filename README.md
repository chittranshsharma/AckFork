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
go run ./cmd/ackfork build     # compiles the ten example versions under builds/
go run ./cmd/ackfork serve     # http://127.0.0.1:7117
```

To see all of it in a terminal, in well under a minute once compiled:

```sh
go run ./scripts/check
```

It audits a recording, compares a faulty version with a fix, with one that goes silent and with one that ignores its disk, reduces the failure, seals the result, checks it again from the source, and does the same with a real SQLite service if Python 3 is installed. Every exit code is compared with the documented one.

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

Step through a run event by event and see which disks held a claim when the answer left. Stop just before or after any event, hold or drop one message, let one disk write fail, and run that as a branch. AckFork then shows the first event that differs and the first difference a customer could notice. The original run never changes.

### Test a real service

```sh
go run ./cmd/ackfork external examples/booking/last-seat.json \
  -targets examples/booking/targets.json -baseline v1 -candidate v2 -out evidence.json
```

The service can be in any language. It runs as its own program, and a small adapter lets AckFork line up the calls at the moment that matters. [Quickstart](docs/external-services.md).

### Hand over a result

```sh
go run ./cmd/ackfork review last-seat -reduce -case case.json
go run ./cmd/ackfork seal case.json -out sealed.json
go run ./cmd/ackfork verify -replay -rebuild sealed.json
```

The reader sees what was checked and what was only claimed, line by line: the records, the replay, the reduction, the binaries, the signature. [What each line proves](docs/trust.md).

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

**Shrinking 128 failures of seven kinds**, on schedules that were drawn and frozen before the new reducer existed

| | Failure only | Cheap rule | Paired | Hybrid |
|---|---|---|---|---|
| Smaller case still shows a valid fix | 93 | 127 | 128 | 128 |
| Search runs | 2,844 | 2,801 | 5,953 | 3,856 |
| Runs including verification | 3,766 | 3,822 | 6,977 | 4,880 |
| Inputs left of 1,779 | 844 | 907 | 873 | 872 |

Paired reduction checks the fix at every step and was the original idea here. In version 1 [a cheap rule matched it](docs/benchmarks.md#reduction) on 117 failures with 59.9% fewer runs. Hybrid uses the cheap rule to guess and the full check to confirm. Hybrid used **35.2% fewer search runs than paired**, or **30.1% fewer runs including verification**. The cheap rule used fewer runs but lost one case.

**Against other tools**: Porcupine alone never disagreed in 3,328 histories and is about three times faster, except on long histories that break the contract. Delta debugging from picire needed 4% fewer runs than paired reduction for the same question. [Where to prefer them](docs/comparison.md).

**Also**: 82 of 82 deliberately broken rules were caught by tests. The page and all programs built twice in different folders were the same, byte for byte.

## Limitations

- **Simulated.** In the lab, network, clock, disks and power loss are simulated. The file log and process kills are real. No power cut was tested. A real service runs on real threads, and AckFork can schedule calls, restart the process, or [withhold a client request or reply](docs/external-services.md#client-loss).
- **Not a proof.** A verdict covers one history. The sweep covers the schedules it lists.
- **One contract.** No release, refund, expiry, transfer or quantity.
- **Platforms.** Version 2 was tested on one Windows 11 computer and in Ubuntu under WSL on the same machine. It has not run in hosted CI and not on macOS. Version 1 passed hosted CI on Windows, macOS and Linux.
- **The test sets are our own.** The failures come from generators and faults written for this project. [How they were drawn](docs/v2-evaluation.md), and [the known biases of the older set](docs/held-out-corpus.md).
- **Few comparisons.** Two tools were run on the parts of the job they share with this one. Better-known simulators and checkers are [credited](docs/design.md#prior-work) and were not run.
- **No outside users or reviewers.** AI agents reviewed it. That is not usability evidence.
- **Separate builds and outside services are trusted code.** They are not sandboxed.
- **A signature names a key, not a person.** There is no key server and no revocation.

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

The code, tests and documents were written with Claude, an AI assistant, under the author's direction. Separate AI agents wrote the held-out benchmark cases and did the audits listed in [docs/design.md](docs/design.md#second-audit) and [docs/v2-acceptance.md](docs/v2-acceptance.md#reviews). They were independent of the code they tested, not of the project. No outside person has reviewed it.

## License

[MIT](LICENSE), Copyright (c) 2026 Chittransh Sharma. Bundled code from other projects keeps its own terms, listed in [THIRD_PARTY_LICENSES.txt](THIRD_PARTY_LICENSES.txt).
