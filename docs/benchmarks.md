# Measurements

Machine: 2 virtual cores of a shared Intel Xeon at 2.1 GHz, Linux, go1.27.5, Node 22.24, Chromium 1243. Measured 30 December 2026. Timings on your machine will differ. Counts will not, because the lab is deterministic.

Raw output is in [evidence/](evidence/).

## Seeded schedules

```sh
go run ./cmd/ackfork sweep -seeds 150 -out sweep.jsonl
```

Fixed in advance: seven generated fault families, seeds 1 to 150 for each, both responders on the same recipes. Two competing claims, up to three extra reads and a final read per schedule. Every fault ends by tick 1,600, answers are due by 3,300, the run stops at 3,400. The generator is `lab.Generate`.

| Responder | Family | Attempted | Legal | Violations | Inconclusive | Errors | Unfinished | Invariants broken |
|---|---|---|---|---|---|---|---|---|
| safe | normal | 150 | 150 | 0 | 0 | 0 | 0 | 0 |
| safe | isolated-leader | 150 | 150 | 0 | 0 | 0 | 0 | 0 |
| safe | dropped-reply | 150 | 150 | 0 | 0 | 0 | 0 | 0 |
| safe | crash-replay | 150 | 150 | 0 | 0 | 0 | 0 | 0 |
| safe | reorder | 150 | 150 | 0 | 0 | 0 | 0 | 0 |
| safe | compaction | 150 | 150 | 0 | 0 | 0 | 0 | 0 |
| safe | mixed | 150 | 150 | 0 | 0 | 0 | 0 | 0 |
| early | normal | 150 | 143 | 7 | 0 | 0 | 0 | 0 |
| early | isolated-leader | 150 | 0 | 150 | 0 | 0 | 65 | 0 |
| early | dropped-reply | 150 | 150 | 0 | 0 | 0 | 0 | 0 |
| early | crash-replay | 150 | 143 | 7 | 0 | 0 | 0 | 0 |
| early | reorder | 150 | 139 | 11 | 0 | 0 | 0 | 0 |
| early | compaction | 150 | 144 | 6 | 0 | 0 | 0 | 0 |
| early | mixed | 150 | 7 | 143 | 0 | 0 | 64 | 0 |

2,100 schedules, 13,254 checked operations, 1,494,823 events, 5.4 s, about 390 schedules a second. Legal, violations, inconclusive and errors add up to attempted in every row. Every violation was a double confirmation.

"Unfinished" for the early responder means the final read did not name a confirmed buyer, or a claim was never settled. It overlaps with violations.

Control: 350 schedules with the silent responder (`-policies silent -from 5001 -seeds 50`) gave 0 violations and 350 unfinished runs. A tool that only looked for contradictions would have passed all of them.

The early responder also fails without any injected fault, in 7 of 150 normal runs, when both claims reach the leader within a few ticks. In the dropped-reply family it never fails. The likely reason is that the lost answers cover the same moment, so one of the two receipts never arrives. That was not investigated further.

## Bounded exploration

```sh
go run ./cmd/ackfork explore last-seat -start 230 -depth 12
```

Every subset of losing the first 12 node messages after a tick. 4,096 runs each.

| Scenario | Responder | From tick | Legal | Violations |
|---|---|---|---|---|
| last-seat | safe | 230 | 4,096 | 0 |
| last-seat | safe | 640 | 4,096 | 0 |
| stale-read | safe | 640 | 4,096 | 0 |
| no-fault | early | 230 | 4,092 | 4 |

One seed and one timing each. Delays, crashes and later losses were not varied. The last row found double bookings that need only lost messages and no partition. The first one is printed as a replayable recipe with `-json`.

## May this change be signed off?

```sh
go run ./cmd/ackfork bench
```

12 constructed cases with the right answer written down beforehand. Each method answers a different question, so a wrong sign-off shows the limit of the question. None of these columns represents another product.

| Case | Right answer | Final state agrees | Output changed | Checker only | Full review |
|---|---|---|---|---|---|
| early confirmation, corrected | sign off | sign off | sign off | sign off | sign off |
| stale read, corrected | sign off | sign off | sign off | sign off | sign off |
| stress case, corrected | sign off | sign off | sign off | sign off | sign off |
| both versions double-confirm | block | sign off | block | block | block |
| candidate goes silent | block | sign off | sign off | sign off | block |
| candidate refuses everyone | block | block | sign off | block | block |
| candidate fixes the wrong bug | block | sign off | sign off | sign off | block |
| candidate introduces the bug | block | sign off | sign off | block | block |
| nothing was broken | block | sign off | block | block | block |
| stale read, silent candidate | block | sign off | sign off | sign off | block |
| wrong symptom removed | block | sign off | sign off | sign off | block |
| crash case, silent candidate | block | sign off | sign off | block | block |

Wrong answers: final state 8, output comparison 7, checker only 4, full review 0, out of 12. The cases were chosen to separate the methods, so these are not error rates. The checker is exact about contracts. It misses the two cases where the candidate goes silent, and the two where the candidate swaps one bug for another that no client noticed.

**Two labels were changed after the first version.** "Candidate fixes the wrong bug" and "wrong symptom removed" used to be labeled "sign off", and the review signed them off. An audit pointed out that the candidate's own trace showed an answer with no commit behind it. The review now blocks on that evidence, and the labels follow. With the old labels the full review would have 2 wrong answers.

## Reduction

```sh
go run ./cmd/ackfork bench -held-out bench/heldout -out docs/evidence/ablation.json     # about 5 minutes
```

Four strategies get the same failures and the same limits. Each result is then judged again outside the limit, with a reader of the raw client records that shares nothing with the reducer.

| Strategy | What a smaller case must keep | Runs of the fix |
|---|---|---|
| keep-seed | Everything. Nothing is removed. | none |
| baseline-only | The same failure | none |
| recovery-aware | The same failure, and an end for every fault that had one | none |
| paired | The same failure, and a candidate that still passes the full review, controls included | up to 4 per attempt |

"The same failure" means the same rule, the same requests and the same answers to the same customers. "Valid pair" adds that a full review of the smaller case still says `fixed-on-this-case`.

Three sets of cases:

- **exploratory**: seeds 1 to 300 of all seven families in `lab.Generate`, with both faults. Up to 10 cases per family and fault. Used while the strategies were being written.
- **held-out**: 117 cases from 13 other families, made by a separate generator and frozen by hash before any strategy ran on them. They were run once, after the last change to the reducer. [How it was made and what is biased about it](held-out-corpus.md).
- **constructed**: `needs-heal`, written to show the difference. One case, not evidence of frequency.

### Result

**Paired reduction, the strategy this project was built around, did not beat a cheap rule.** Recovery-aware reduction kept a valid comparison in all 117 held-out cases, as paired reduction did. Its cases were slightly larger, 606 inputs in total against 597.

What it saved depends on what is counted. Held-out cases, limit of 400 runs:

| | Baseline-only | Recovery-aware | Paired | Recovery-aware against paired |
|---|---|---|---|---|
| Search runs | 1,203 | 1,563 | 3,898 | **59.9% fewer** |
| Verification runs afterwards | 828 | 936 | 936 | the same |
| Both | 2,031 | 2,499 | 4,834 | **48.3% fewer** |
| Cases with additional harm | 13 | 6 | 4 | 2 more |

- **Search runs** are what a strategy spends to find the smaller case. They count against its limit.
- **Verification runs** are a full review of the result, the same for every strategy. The command always does it. Baseline-only needs fewer because a review stops early when the fix no longer works.
- Paired reduction has already checked its result, so skipping its verification would be defensible. Against that, recovery-aware with verification still needs 35.9% fewer runs.
- **Additional harm** means the smaller case also harms a customer the original did not. The original harm is still there. It makes a case less faithful, not invalid.

| Set | Strategy | Limit | Valid pairs | Additional harm | 1-minimal | Inputs, total | Search runs, total | Median runs | Search time |
|---|---|---|---|---|---|---|---|---|---|
| exploratory | baseline-only | 40 runs | 39 of 79 | 12 | 79 | 639 → 355 | 688 | 7 | 2.3 s |
| exploratory | recovery-aware | 40 runs | 79 of 79 | 1 | 79 | 639 → 400 | 848 | 9 | 3.2 s |
| exploratory | paired | 40 runs | 79 of 79 | 1 | 58 | 639 → 406 | 1,996 | 25 | 8.4 s |
| exploratory | keep-seed | 400 runs | 79 of 79 | 0 | – | 639 → 639 | 0 | 0 | 0.0 s |
| exploratory | baseline-only | 400 runs | 39 of 79 | 12 | 79 | 639 → 355 | 688 | 7 | 2.3 s |
| exploratory | recovery-aware | 400 runs | 79 of 79 | 1 | 79 | 639 → 400 | 848 | 9 | 3.2 s |
| exploratory | paired | 400 runs | 79 of 79 | 1 | 79 | 639 → 396 | 2,179 | 25 | 7.2 s |
| exploratory | baseline-only | 100 ms | 39 of 79 | 12 | 79 | 639 → 355 | 688 | 7 | 2.4 s |
| exploratory | recovery-aware | 100 ms | 79 of 79 | 1 | 79 | 639 → 400 | 848 | 9 | 3.2 s |
| exploratory | paired | 100 ms | 79 of 79 | 1 | 42 | 639 → 431 | 1,701 | 23 | 6.8 s |
| held-out | baseline-only | 40 runs | 81 of 117 | 13 | 116 | 1413 → 562 | 1,192 | 8 | 10.4 s |
| held-out | recovery-aware | 40 runs | 117 of 117 | 6 | 117 | 1413 → 606 | 1,563 | 12 | 14.2 s |
| held-out | paired | 40 runs | 117 of 117 | 4 | 77 | 1413 → 650 | 3,387 | 29 | 29.3 s |
| held-out | keep-seed | 400 runs | 117 of 117 | 0 | – | 1413 → 1413 | 0 | 0 | 0.0 s |
| held-out | baseline-only | 400 runs | 81 of 117 | 13 | 117 | 1413 → 562 | 1,203 | 8 | 9.8 s |
| held-out | recovery-aware | 400 runs | 117 of 117 | 6 | 117 | 1413 → 606 | 1,563 | 12 | 13.8 s |
| held-out | paired | 400 runs | 117 of 117 | 4 | 117 | 1413 → 597 | 3,898 | 29 | 31.2 s |
| held-out | baseline-only | 100 ms | 80 of 117 | 12 | 94 | 1413 → 606 | 989 | 8 | 7.6 s |
| held-out | recovery-aware | 100 ms | 117 of 117 | 6 | 70 | 1413 → 727 | 1,172 | 10 | 9.3 s |
| held-out | paired | 100 ms | 117 of 117 | 3 | 8 | 1413 → 980 | 1,576 | 14 | 13.8 s |
| constructed | keep-seed | 400 runs | 1 of 1 | 0 | – | 8 → 8 | 0 | 0 | 0.0 s |
| constructed | baseline-only | 400 runs | 0 of 1 | 0 | 1 | 8 → 5 | 7 | 7 | 0.0 s |
| constructed | recovery-aware | 400 runs | 1 of 1 | 0 | 1 | 8 → 6 | 12 | 12 | 0.0 s |
| constructed | paired | 400 runs | 1 of 1 | 0 | 1 | 8 → 6 | 26 | 26 | 0.1 s |

With 400 runs, per family. Three numbers are baseline-only / recovery-aware / paired.

| Family and fault | Cases | Valid, baseline-only | Valid, recovery-aware | Valid, paired | Inputs left | Search runs |
|---|---|---|---|---|---|---|
| exploratory normal early | 9 | 9 | 9 | 9 | 29 / 29 / 29 | 28 / 28 / 124 |
| exploratory isolated-leader early | 10 | 1 | 10 | 10 | 46 / 55 / 55 | 54 / 73 / 191 |
| exploratory dropped-reply early | 1 | 1 | 1 | 1 | 4 / 4 / 4 | 6 / 6 / 14 |
| exploratory crash-replay early | 10 | 8 | 10 | 10 | 42 / 48 / 45 | 85 / 85 / 267 |
| exploratory reorder early | 10 | 10 | 10 | 10 | 39 / 39 / 39 | 88 / 88 / 248 |
| exploratory compaction early | 9 | 9 | 9 | 9 | 31 / 31 / 31 | 65 / 75 / 236 |
| exploratory mixed early | 10 | 1 | 10 | 10 | 44 / 54 / 53 | 96 / 210 / 444 |
| exploratory isolated-leader stale | 10 | 0 | 10 | 10 | 58 / 68 / 68 | 56 / 78 / 190 |
| exploratory mixed stale | 10 | 0 | 10 | 10 | 62 / 72 / 72 | 210 / 205 / 465 |
| held-out split-twice early | 9 | 4 | 9 | 9 | 44 / 48 / 48 | 84 / 99 / 286 |
| held-out rolling-restarts early | 9 | 9 | 9 | 9 | 41 / 46 / 41 | 200 / 169 / 388 |
| held-out durable-crash early | 9 | 9 | 9 | 9 | 34 / 34 / 34 | 66 / 98 / 252 |
| held-out one-way-loss early | 9 | 9 | 9 | 9 | 39 / 39 / 39 | 62 / 78 / 190 |
| held-out slow-duplicating-links early | 9 | 9 | 9 | 9 | 35 / 35 / 35 | 93 / 93 / 261 |
| held-out five-node early | 9 | 4 | 9 | 9 | 42 / 47 / 47 | 118 / 184 / 370 |
| held-out stale-reader stale | 9 | 0 | 9 | 9 | 58 / 67 / 67 | 100 / 154 / 405 |
| held-out cut-off-branch stale | 9 | 0 | 9 | 9 | 58 / 67 / 67 | 80 / 145 / 377 |
| held-out snapshot-churn early | 9 | 7 | 9 | 9 | 40 / 44 / 42 | 92 / 125 / 329 |
| held-out lost-answers early | 9 | 9 | 9 | 9 | 34 / 35 / 34 | 56 / 75 / 198 |
| held-out forced-handover early | 9 | 9 | 9 | 9 | 53 / 53 / 53 | 111 / 110 / 269 |
| held-out picked-off-messages early | 9 | 9 | 9 | 9 | 39 / 40 / 39 | 57 / 70 / 201 |
| held-out pile-up early | 9 | 3 | 9 | 9 | 45 / 51 / 51 | 84 / 163 / 372 |

How to read this:

- **Every strategy kept the original failure in every case**, for the same customers. The reducers check that themselves, and the independent reader agreed 196 of 196 times for each.
- **Failure-only reduction is not always bad.** It kept the comparison in 81 of 117 held-out cases and lost none in seven families. It fails where the failure needs a partition and the fix needs the heal.
- **A short limit hurts paired reduction most.** At 100 ms it proved 8 of 117 held-out cases minimal, against 70 for recovery-aware.
- **Paired reduction has a guarantee, the cheap rule does not.** Its result passed the review by construction. The cheap rule can keep the wrong heal: when a second, later heal exists, it may drop the first. `TestRecoveryAwareCanKeepTheWrongHeal` pins one such case. In a search aimed at that weakness, 3 of 189 usable schedules fooled it.
- **Which to use:** recovery-aware when runs are expensive, because the command reviews the smaller case afterwards and says so if it is no longer a fix. Paired when the result has to be right the first time. Paired is still the default.

### Where usable failures exist

| Family | Fault | Seeds | Violations | Fixed by the safe build | Used |
|---|---|---|---|---|---|
| normal | early | 300 | 9 | 9 | 9 |
| isolated-leader | early | 300 | 300 | 300 | 10 |
| dropped-reply | early | 300 | 1 | 1 | 1 |
| crash-replay | early | 300 | 12 | 12 | 10 |
| reorder | early | 300 | 17 | 17 | 10 |
| compaction | early | 300 | 9 | 9 | 9 |
| mixed | early | 300 | 285 | 285 | 10 |
| normal | stale | 300 | 0 | 0 | 0 |
| isolated-leader | stale | 300 | 24 | 24 | 10 |
| dropped-reply | stale | 300 | 0 | 0 | 0 |
| crash-replay | stale | 300 | 0 | 0 | 0 |
| reorder | stale | 300 | 0 | 0 | 0 |
| compaction | stale | 300 | 0 | 0 | 0 |
| mixed | stale | 300 | 18 | 18 | 10 |

Stale reads turned up only in the two families that isolate a leader. Dropped replies gave one usable failure in 300 seeds. Those families cannot support a claim of their own.

### Corrected since the first version

- The first version reported 40 of 40 for paired and 3 of 40 for failure-only reduction. The 40 cases came from two families, `isolated-leader` and `mixed`, which are the ones where the heal matters most. The second 20 were called held-out, but came from the same generator at later seeds.
- It compared failures by rule name only. A reduction that moved the harm to another customer would have counted as a success. All 40 cases, and the 117 new ones, were rerun with the old reducer and checked for the same customers. None had moved.
- Its run counts were one too low per case, because the first baseline run was not counted.
- Paired reduction did not check the control runs. On `crash-replay 15` it returned a case that was no longer a verified fix. It now checks them, which is why it costs more than before.

## Broken on purpose

```sh
go run ./scripts/mutate
```

28 single-rule changes, one at a time. The tests of the changed package caught all 28. For the nine protocol changes, the quick seeded lab tests alone caught five. They missed voting for a stale log, counting old-term copies, committing past the verified prefix and running a stale apply. The lab's schedules are too polite for those, and the direct protocol tests are what guard them.

## Random testing against separate models

| What | Size | Result |
|---|---|---|
| `raft.Step` under a hostile host: reordering, loss, duplicates, crashes around every flush, compaction | about 22.5 million steps, 22,000 seeds, 3 and 5 nodes | no violation |
| Checker against an exhaustive judge written for this | 250,000 histories | 134 wrong or refused, from two defects, both fixed |
| Checker after the fixes | 300,000 new histories, 10% with nanosecond times | no disagreement |
| File log cut at every byte of every write | 1,857 images | all recovered |

These long runs were done once, by AI reviewers working on separate copies. The tests are in the repository with smaller defaults: `TestModelFuzz` (`SEEDS`, `STEPS`) and `TestOracleFuzz` (`ORACLE_N`, `ORACLE_SEED`).

## Browser

Playwright against the built app. The long trace has 5,174 events with heartbeats shown.

| | |
|---|---|
| Step to next frame, 5,174 events | median 16.8 ms, 95th percentile 52.4 ms. Earlier runs gave 20 to 50 ms, and 132 ms while other jobs used both cores. |
| App code, compressed | about 96 KB |
| Engine as WebAssembly, compressed | about 1.8 MB, loaded after the recorded example is on screen |

## Not measured

- No comparison with another tool. None was installed or run.
- No usability. Nobody outside the project has tried it.
- No real network, clock skew or power cut.
