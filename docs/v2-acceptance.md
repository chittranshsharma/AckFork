# Version 2: acceptance report

Each row says what was asked, where it is, which test guards it, what came out, and what is still missing. Measured on 30 December 2026 on one Windows 11 computer unless a row says otherwise.

```sh
go run ./scripts/check          # the short tour, 15 seconds once compiled
go run ./scripts/check -full    # everything below, about 17 minutes here
```

| Requirement | State |
|---|---|
| [1. Exact time travel](#1-exact-time-travel) | Pass |
| [2. More failure mechanisms](#2-more-failure-mechanisms) | Pass |
| [3. Hybrid reducer](#3-hybrid-reducer) | Pass. It beat the paired strategy and **lost on cost to the cheap rule** |
| [4. Services outside the lab](#4-services-outside-the-lab) | Pass, for one item per service, process restart and client request or reply loss |
| [5. Comparison with real tools](#5-comparison-with-real-tools) | Pass. Both tools win somewhere |
| [6. API, commands and page](#6-api-commands-and-page) | Pass in Chromium. No person with a screen reader has tried it |
| [7. Reproducible evidence](#7-reproducible-evidence) | Pass on Windows and Linux. The new CI job has never run |

| | Implementation | Tests | Command | Result | Evidence | Limit |
|---|---|---|---|---|---|---|
| 1 | `lab/branch.go`, `lab/diverge.go`, `web/src/Change.tsx`, `web/src/Branch.tsx` | `TestRestoreEqualsReplayAtEveryBoundary`, `TestTwoFuturesInsideOneTick`, `TestWarmBranchDoesNotReplayTheParent` | `go run ./scripts/travel -out travel.jsonl` | 420 of 420 branches equal a run from zero | `docs/evidence/v2/travel.jsonl` | Half the work, a fifth of the time |
| 2 | `teaching/mechanisms.go`, `history/audit.go`, `review/judge.go`, `lab/families.go` | `TestMechanisms`, `TestVerdictsDoNotReadTheFault`, `TestOracleOnMechanismRecordings` | `go test ./teaching ./history` | 5 causes, 4 new rules, each with a control | `docs/evidence/v2/mechanisms/`, `bench/v2/` | Faults are written on purpose |
| 3 | `review/hybrid.go`, `review/probe.go` | `TestHybridKeepsAVerifiedPairAtEveryLimit`, `TestEveryEngineRunIsCounted`, `TestHybridIsOneMinimal` | `go run ./scripts/reduction -out r.jsonl bench/v2/eval` | 128 of 128 valid, 3,856 search runs and 4,880 with verification | `docs/evidence/v2/reduction-eval.jsonl` | 37.7% more runs than the cheap rule |
| 4 | `external/`, `examples/booking/`, `regress/service.go` | `TestPythonExample`, `TestMisbehavingServicesNeverLookFine`, `TestRestartKeepsOrLosesData` | `ackfork external`, see the [quickstart](external-services.md) | v1 broke 30 of 30, v2 kept 30 of 30 | `docs/evidence/v2/external-last-seat.json` | Threads are not controlled |
| 5 | `scripts/versus`, `compare/` | The script fails on a contradiction with the third check | `go run ./scripts/versus -out DIR` | 3,328 histories, no contradiction. ddmin cheaper than paired | `docs/evidence/v2/versus-*` | Parts of the job, not all of it |
| 6 | `api/`, `cmd/ackfork/`, `web/src/` | `TestRequestMatrix`, `TestCommandMatrix`, `TestAnswersSayWhatToDo`, `web/e2e/app.spec.ts` | `go test -cover ./api ./cmd/ackfork`, `npm run e2e` | 94.1% and 86.8%, 44 of 44 browser tests | this page | Chromium only |
| 7 | `evidence/`, `scripts/repro`, `.github/workflows/test.yml` | `TestLevels`, `TestManifestIsDeterministicAndPrivate`, `TestRecheckTriesTheDeletions` | `go run ./scripts/repro`, `ackfork verify -replay -rebuild FILE` | two builds, no difference | `docs/evidence/v2/repro.json` | [What no level catches](trust.md#what-no-level-catches) |

## Follow-up verification

The tables above and the original release checks below record the first V2 pass. The follow-up reran the Windows Go suite and the Linux short race suite. After an unavailable executable exposed a missing-trace error, the changed API also passed a separate Linux race run. Current direct coverage is 93.0% for the API and 86.3% for the CLI. Chrome passed 45 of 45 tests, including copying an event on a 360px screen. The 12 web unit tests passed.

| Behavior | Regression test |
|---|---|
| A forced overlap, an ambiguous order and a forced contradiction | `history.TestForcedOverlap` |
| Changed policy or missing trace identity | `lab_test.TestTraceBindsPolicy` |
| Swapped custom aliases, including checking registered bytes locally | `review.TestAliasBinding`, `TestLocalAliasesWithoutExecution` |
| Retain checkpoints after a fresh import or a matching separate execution | `api.TestReplayedImportsRetainCheckpoints`, `api.TestSeparateReviewRetainsMatchingLocalTimeline` |
| Client identity, line reordering, loss and retries with a real service | `external.TestClientMustMatchSchedule`, `TestExternalLoss`, `TestPythonExample` |
| Cross-platform example verification with native build digests | `TestNativeComparisonVerifiesDependentBindings` |

## 1. Exact time travel

A place in a run is named by the digest of the run, the event number, the side (before or after), the tick and the event's own ID. Some events come out of one indivisible step. A place inside such a step is refused with its real bounds and the reason, never moved.

The page and the API branch from the nearest checkpoint and say how they got there. If the run is no longer in memory, it is computed again from the start, and the answer says `cold`. A matching imported trace is reconstructed once on opening. Case verification retains checkpoints from its mandatory fresh replay. The next cursor lookup can reuse them.

The two futures of `TestTwoFuturesInsideOneTick` start at neighboring events of one tick, and the buyers are told different things. The same case runs in the browser suite.

**Limits.** Works for the built-in versions. Separate binaries still run from the start for independent judgments. The interactive reviewer retains a local timeline only for matching built-in behavior. It cannot copy an arbitrary process. Checkpoints save little time on runs this short.

## 2. More failure mechanisms

[Five root causes](failures.md) were added: answers forgotten after a restart, a cached reply for another buyer, a stale state after a snapshot, a refused disk write that is ignored, and a request left behind after a leader change. Four rules can now be broken besides the two older ones: `conflicting-replies`, `receipt-wrong-buyer`, `not-linearizable` and `stranded-request`.

Each has a trigger control, a corrected version, two recorded client histories and an exported test. Checked against an exhaustive model, the verdicts on small random histories agree.

**Limits.** The faults were written for this project, by the author of the checker. They are not a sample of what goes wrong in production.

## 3. Hybrid reducer

[The rules and the threshold were written first](v2-evaluation.md). All four conditions held, so hybrid is the default. [All numbers, weak spots included](benchmarks.md#version-2-reduction).

| 128 cases, 400 runs | Valid pairs | Engine runs |
|---|---|---|
| Failure only | 93 | 2,844 |
| Cheap rule | 127 | **2,801** |
| Paired | 128 | 5,953 |
| Hybrid | 128 | 3,856 |

**Limits.** Someone who reviews the smaller case anyway is better off with the cheap rule. "No single input can go" is not the smallest possible case.

## 4. Services outside the lab

A service is a program in any language that speaks a small HTTP protocol on this computer. The example is a SQLite service in Python, untouched, with an adapter that holds two calls at the moment between the read and the write.

The verdicts have their own words, `held-on-this-schedule` and `candidate-broke` among them. An outside service never gets "fixed", and what cannot be seen (internal rules, exact replay, checkpoints) is listed as not available.

**Limits.** AckFork controls when calls go out and one restart. The program is not sandboxed. Only the owner's own configuration file can name a program to run.

## 5. Comparison with real tools

[The full comparison](comparison.md). Upstream Porcupine v1.3.1 and picire 26.11 ran unmodified.

- **Porcupine is about three times faster** on histories that keep the contract. AckFork is faster on long ones that break it.
- **picire's ddmin needed 4% fewer runs than the paired strategy** with the same question, and left 5.8% more inputs.
- Hybrid needed fewer runs than both variants of picire, by asking a cheaper question first. That is not the same comparison.

**Limits.** AckFork uses Porcupine inside, so agreement between them is weaker evidence than it looks. The third check in Python shares nothing with either, and covers up to seven attempts. No tool was found for the whole job.

## 6. API, commands and page

| Package | Direct statement coverage before | Now | Asked for |
|---|---|---|---|
| `api` | 15.7% | 94.1% | 80% |
| `cmd/ackfork` | 4.8% | 86.8% | 75% |

The full case decides every headline. A candidate that fails the full case and passes the reduced one is reported as no fix, by the API, the commands, the page and the exported test. `TestReducedPassNeverHidesAFullFailure` uses a schedule in which this happens by itself.

**Limits.** Tested with an installed Chrome 159 at desktop, phone and 200% zoom sizes, with an automatic accessibility scan in light and dark. No other browser, no person with a screen reader, no user study. At phone widths the Copy Link control uses a 44px icon button with an accessible name.

## 7. Reproducible evidence

`ackfork seal` binds a result to its source, tools, builds, controls, records and reduction steps. `ackfork verify` answers [on separate levels](trust.md) and has no overall mark. A signature counts only against a key that the reader supplies.

Two builds in different folders gave the same bytes for every program, the WebAssembly engine and each file of the page. Windows and Linux programs differ from each other, as they must.

**Limits.** `revision` in the evidence is the last commit, and the state is `dirty`, because version 2 is not committed. The digest over all files is what identifies the source.

## Checks

| Check | Where | Result |
|---|---|---|
| All 22 steps of `scripts/check -full` | Copy of the public files only, no Git folder, Windows | 20 as documented. The other two were wrong expectations in the tests, corrected and run again |
| `go vet ./...`, `gofmt -l` | Windows | nothing to report |
| `go test -count=1 ./...` | Fresh copy, Windows | pass |
| `go test -race -short ./...` | Ubuntu under WSL | pass, no race |
| 1,050 safe and 1,050 early schedules | Fresh copy, Windows | 0 and 324 broken promises, as in version 1 |
| Both corpora drawn again | Fresh copy, Windows | 63 and 128 cases, same bytes |
| Reduction experiment | Fresh copy, Windows | every count in the published tables again |
| Exact branches | Fresh copy, Windows | 420 of 420 |
| Porcupine and picire, freshly fetched | Fresh copy, Windows | every count again |
| `scripts/mutate` | Fresh copy, Windows | 82 of 82 caught |
| Browser tests | Fresh copy, Windows, Chrome 159 | 44 of 44 |
| `scripts/repro` | Windows | no difference between two builds, nor with `web/dist` |
| `scripts/repro` | Ubuntu under WSL | two builds the same, and the page the same as the one built on Windows, except for the digests of native programs in one recorded example |
| `scripts/verify.ps1` | Fresh copy, Windows PowerShell 5.1 | all 14 passed |
| macOS | | not run |
| Hosted CI | | not run for version 2 |

Not run: hosted CI for version 2, macOS, any browser but Chrome, a power cut. Commands for a Mac:

```sh
go test -count=1 ./... && go test -race -short ./...
go run ./scripts/check -full
```

## Reviews

Before the follow-up fixes, four AI agents reviewed version 2 separately, each with its own copy and the task to break it. They are the same kind of model that wrote the code. **No outside person has reviewed it.**

| Subject | Confirmed defects | What happened |
|---|---|---|
| Scheduler and branches | 9 | 8 fixed. 1 addressed later by the v2 identity digest |
| Verdicts and evidence | 12, five of them serious | 11 fixed. 1 addressed later by matching clients to scheduled calls |
| Fairness of the benchmarks | 0 wrong numbers, 8 misleading sentences | All 8 corrected |
| Use of commands and page | 10 | 9 fixed. 1 addressed later by the phone Copy Link control |

Among them: two claims under one display name could hide a contradiction, an unanswered read could pass as a fix, edited reasons in a case file were believed, swapped build names went unnoticed, and a history with zero seats was read as one seat. Every fix to a verdict, a recording or a command has a test that failed before it. Eight of the new rules, and one gap found while checking them, are also broken on purpose by `scripts/mutate`.

What held: 8,354 branches equal to a replay from zero, 80,000 histories in recorded order with no wrong verdict, 934 reductions with no false claim about single inputs, and about 145,000 altered bytes in a signed file, none of which passed.

Of 5,000 histories with only partly known order, 203 were called inconclusive although an exhaustive search could decide them. The follow-up recorder-order fallback brought this to **0 of 5,000** on the same independent local test. The reference classified 1,394 legal, 1,049 violations and 2,557 genuinely inconclusive. This covers the small generated sample only, not arbitrary histories.

## Kept from version 1

The 117 older failures are unchanged, byte for byte. So are 65 recorded digests, three case files and every command. The result that a cheap rule matched the original idea of this project is still [in the measurements](benchmarks.md#reduction).
