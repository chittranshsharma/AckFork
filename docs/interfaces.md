# Commands, requests and what tests them

## Commands

`go run ./cmd/ackfork` prints the list. Every command takes `-json`. Results go to standard output and errors to standard error. Files are written next to their final name and then renamed, so a failed command leaves no half file. An exported test is never written over a different one unless `-force` says so.

| Exit | Meaning |
|---|---|
| 0 | The answer is yes: legal, fixed, held, verified |
| 1 | The answer is no: a violation, a missed deadline, no fix, a mismatch, a missing or wrong signature that was asked for |
| 2 | No answer: missing records, a limit, a flaky baseline, a check that could not run here |
| 3 | The input is wrong or of an unknown version |
| 4 | The tool itself failed |

`sweep` exits with 0 when it finds violations of the faulty versions, because it counts them. It exits with 1 only if the safe version breaks a promise or a protocol rule, or one of its runs fails.

| Command | Tested by |
|---|---|
| `audit`, `run`, `generate`, `review`, `verify`, `report`, `sweep`, `explore`, `bench`, `scenarios` | `TestCommandMatrix`: good, bad and missing input, wrong flags, the exit code and the message of each |
| `run -store`, `sweep` | `TestExitCodes`, `TestSweepContinuesAfterAnInterruption` |
| `build`, `register`, `review` with separate builds, `-export`, `-check-export`, `external`, `seal`, `verify -rebuild -trust -targets` | `TestSeparateBuildsFromACopy`, in a private copy of the module |
| `serve` | `TestServeAnswersOnLoopback`, and the tests in `server/` |
| `-json` | `TestJSONOutput` |
| Messages: what is wrong and what to do about it | `TestAnswersSayWhatToDo`, `TestExportKeepsAnotherTest` |
| Exit rules | `TestExitCodeRules`, `TestVerifyExitRules` |

## Requests

The page sends the same requests to a local server (`POST /api/<name>`) and to the engine compiled to WebAssembly. A refusal is `{"error": "..."}` with status 400. A request larger than its limit is refused before it is read.

| Request | Body | Answer |
|---|---|---|
| `info` | none | engine, builds, scenarios, limits, reducers |
| `run` | recipe, policy | a trace and its judgment |
| `fork` | recipe, policy, tick, actions | a branch at a tick, as in version 1 |
| `cursor` | recipe, policy, cursor | the exact place and the work pending there |
| `branch` | the same and a change | the branch, how its start was reached, what is different |
| `diverge` | recipe, policy, other recipe | the first difference, and the changes made by hand on each side |
| `generate` | profile, seed | a recipe |
| `review` | recipe, two versions, `separate`, `reduce`, `strategy`, `budget` | both cases and the sign-off |
| `case`, `export` | the same | a case file, the files of a Go test |
| `export/verify` | the same | the result of running that test. Local server only |
| `audit` | JSONL | a report |
| `trace`, `verify`, `external` | a file | the file, judged again |
| `assure` | a file and a public key | the levels of `verify`, with the signature checked |

No request can name a path, a command or an unregistered build. If the caller goes away, no new engine run starts.

`TestRequestMatrix` sends good and bad bodies to each. `TestCaseRoundTrip`, `TestExportIsRun` and `TestReviewStopsWhenTheCallerLeaves` cover the rest. `server/` tests the origin, host, size and content type rules.

## Coverage

```sh
go test -count=1 -cover ./...
```

Direct statement coverage of each package by its own tests, on Windows, 30 December 2026. "With callers" adds the tests of the other packages, in short mode.

| Package | Version 1 | Now | With callers |
|---|---|---|---|
| `api` | 15.7% | 94.1% | |
| `cmd/ackfork` | 4.8% | 86.8% | |
| `history` | 91.9% | 92.3% | |
| `review` | 85.5% | 88.9% | 91.7% |
| `lab` | 92.1% | 87.7% | 95.7% |
| `raft` | 97.9% | 97.9% | |
| `storage` | 83.2% | 83.2% | |
| `bench` | 78.5% | 80.2% | |
| `server` | 78.9% | 75.0% | 78.8% |
| `evidence` | new | 83.1% | 84.2% |
| `external` | new | 87.0% | 87.4% |
| `teaching` | | 52.8% | 100% |

Two packages went down. `lab` gained the generated families and a few helpers that only `teaching`, `review` and the experiments call. In `server`, the loop that listens on a port is run by the tests of the command.

Not covered: a full disk, a browser other than Chromium, a screen reader used by a person, and killing the program in the middle of writing to a real disk that then loses power.
