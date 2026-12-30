# Compared with tools other people wrote

```sh
go run ./scripts/versus -out docs/evidence/v2     # fetches, builds and runs everything, about 3 minutes
go run ./scripts/versus -from docs/evidence/v2    # prints the tables again from the raw lines
```

Needs Go, Python 3.10 or later, and a network connection the first time. Measured on 30 December 2026 on Windows 11, 28 logical processors, go1.27.5, Python 3.13.5. Raw lines: `versus-checker.jsonl`, `versus-reducer.jsonl` and `versus-setup.json` in [evidence/v2](evidence/v2).

| Tool | Version | License | Integrity | Job here |
|---|---|---|---|---|
| [Porcupine](https://github.com/anishathalye/porcupine) | v1.3.1 | MIT | `compare/porcupine/go.sum` | Judge a history against a model |
| [picire](https://github.com/renatahodovan/picire) | 26.11 | BSD-3-Clause | SHA-256 in `compare/requirements.txt` | Reduce a list with delta debugging |

Both run unmodified. What is ours is a harness of about 150 lines for Porcupine and an adapter of about 60 lines for picire.

## Checkers

**What this shows, and what it cannot.** AckFork already uses Porcupine as one of its two checkers. So this is not one algorithm against another. It asks whether AckFork's own steps around it (parsing, grouping of retries, direct rules, missing evidence) change a verdict, and what they cost. The Porcupine harness has its own parser and its own model, written from the [format description](history-format.md) and working on single attempts. AckFork's model works on grouped requests. A third check in Python tries every order of up to seven attempts and shares nothing with either.

A claim without an answer may take effect at any later time or never, on all three sides. An unanswered read is left out. Both checkers may search for two seconds.

| Histories | Judged by both | Left out | Same verdict | With an open claim | Porcupine undecided | Python check agrees with both | AckFork, median | Porcupine, median |
|---|---|---|---|---|---|---|---|---|
| Shipped examples | 2 | 3 | 2 | 0 | 0 | 2 of 2 | 113 us | 44 us |
| Lab mechanisms | 6 | 0 | 6 | 1 | 0 | 6 of 6 | 128 us | 41 us |
| Real service | 120 | 0 | 120 | 0 | 0 | 120 of 120 | 98 us | 34 us |
| Random, 2 to 6 calls | 3,000 | 0 | 3,000 | 702 | 0 | 3,000 of 3,000 | 110 us | 38 us |
| Random, 10 calls | 40 | 0 | 40 | 23 | 0 | too large | 251 us | 93 us |
| Random, 25 calls | 40 | 0 | 40 | 21 | 0 | too large | 537 us | 213 us |
| Random, 50 calls | 40 | 0 | 40 | 26 | 0 | too large | 1.1 ms | 0.4 ms |
| Random, 100 calls | 40 | 0 | 39 | 24 | 1 | too large | 2.1 ms | 0.7 ms |
| Random, 200 calls | 40 | 0 | 35 | 21 | 5 | too large | 4.8 ms | 1.7 ms |

"Same verdict" compares the contract verdict. In 818 of the 3,328 histories both say that the contract holds, and some client never got an answer. AckFork then reports the status `inconclusive`, because an open claim is not a finished job. Porcupine has no such second answer. The raw lines hold both the status and the contract verdict.

The medians hide that the two behave differently once a history breaks the contract:

| Histories | Kept, count | AckFork | Porcupine | Broke, count | AckFork | Porcupine | Broke, and AckFork was faster |
|---|---|---|---|---|---|---|---|
| Random, 2 to 6 calls | 1,892 | 114 us | 38 us | 1,108 | 100 us | 39 us | 3 |
| Random, 50 calls | 26 | 1.2 ms | 0.4 ms | 14 | 1.0 ms | 1.0 ms | 7 |
| Random, 100 calls | 24 | 2.2 ms | 0.6 ms | 16 | 1.9 ms | 15.9 ms | 11 |
| Random, 200 calls | 21 | 4.9 ms | 1.4 ms | 19 | 3.8 ms | 360 ms | 15 |

- **No verdict was ever contradicted.** In six large histories Porcupine alone ran out of its two seconds, a number that depends on the machine, and AckFork had an answer. Those histories hold a direct contradiction, such as two receipts for one seat, that a simple rule finds without a search.
- **Porcupine alone is about three times faster on histories that keep the contract, and on short ones.** AckFork also validates every record, applies the direct rules, runs a second checker on small histories and writes an explanation. The times include parsing on both sides and no program start. Building the harness took 1.2 s, installing picire 17 s.
- **AckFork is faster on long histories that break the contract**, by the median from 100 calls on. It stops at the first direct contradiction. Porcupine has to search all orders before it can say that none fits. This is an effect of rules made for one contract, not of a better search.
- **Left out**: one file is malformed, one describes another contract, and one lacks records. AckFork calls the last one inconclusive. Porcupine has no notion of a missing record, so asking it would not be fair.
- **Where Porcupine is the better choice**: any contract other than this one, partitioned models, its own visualization, or speed on histories that turn out to be fine. AckFork adds the reading of incomplete evidence, the named rule and the two records to look at.

## Reducers

picire gets the list of action IDs that AckFork may remove and searches with its default settings. For every list it proposes, AckFork's `review.Probe` answers with **the same predicate the paired strategy uses**: the same failure for the same customers, and a candidate that still passes the full review with its controls. The pinned actions, the limit of 400 engine runs, the cache of the predicate and the counting are the same too. The cases are the 128 of the [evaluation set](v2-evaluation.md).

| | Cases | Valid pairs | With new harm | Single removals left | Actions left | Baseline events left | Engine runs | Proposals | Time in the search itself |
|---|---|---|---|---|---|---|---|---|---|
| picire, ddmin | 128 | 128 | 2 | none | 924 | 79,051 | 5,713 | 4,241 | 156 ms |
| picire, ddmin* | 128 | 128 | 2 | none | 909 | 78,841 | 6,044 | 4,854 | 183 ms |
| AckFork, paired | 128 | 128 | 2 | none | 873 | 78,847 | 5,953 | not separate | not separate |
| AckFork, hybrid | 128 | 128 | 2 | none | 872 | 79,119 | 3,856 | not separate | not separate |

| Case by case | AckFork needs fewer runs | Same | picire needs fewer runs | AckFork leaves fewer actions | Same | picire leaves fewer actions |
|---|---|---|---|---|---|---|
| Paired against ddmin | 52 | 13 | **63** | 25 | 102 | 1 |
| Paired against ddmin* | 70 | 9 | 49 | 20 | 106 | 2 |
| Hybrid against ddmin | 103 | 3 | 22 | 26 | 100 | 2 |
| Hybrid against ddmin* | 106 | 1 | 21 | 21 | 104 | 3 |

- **With the same predicate, picire's ddmin was cheaper than AckFork's paired strategy**: 5,713 runs against 5,953, and cheaper in more of the cases. Against ddmin* it was the other way round, 6,044 against 5,953.
- **As a bare search the two are a trade.** An independent review took fault weakening and pair removal out of paired. It then needed 5,499 runs and left 934 actions, against 5,713 and 924 for ddmin: 3.7% cheaper, 1.1% larger. That variant is not in the raw lines.
- **Paired left 5.5% fewer actions than ddmin.** It also tries to remove a fault together with the action that ends it. Delta debugging meets such a pair only if the two happen to stand together. That is knowledge about this input format, not a better algorithm.
- **Hybrid needed 32.5% fewer runs than ddmin**, because it asks a cheaper question first and checks the answer with the full predicate afterwards. It also knows from the recipe format which inputs cannot apply any more, such as a heal without its partition, and skips those without a run. The same review measured hybrid without that knowledge at 4,234 runs, 25.9% fewer than ddmin. Both are different ways of asking, so the first two rows are the like-for-like comparison and this one is not.
- Part of paired's bill is work picire does not do: it also weakens faults, for example a shorter crash. That changes the events of a case, not its number of actions.
- picire stops at one remaining item. In at most 21 of the 128 cases it got that far, and the adapter then asked whether none at all would do.
- **"None" under single removals holds for the predicate of the search**, which demands the same words to the same customers. For picire it was tested from outside, for the two AckFork strategies it is their own claim, which `ackfork verify -replay` repeats. Under the looser test for a valid pair, the review found an action that could still go in 9 of the 128 cases, for both.
- **All four add harm to another customer in the same 2 cases** (`early isolated-leader 50` and `early normal 77`). A valid pair keeps the original harm. It does not promise that no other appears.

**Where picire is the better choice**: anything that is not an AckFork recipe. It reduces any list or file with any test script, runs tests in parallel, and is maintained by people who study test case reduction.

## Not compared

- **Whole workflow.** No tool was found that runs two versions on the same faults and judges a one-shot contract with the same meaning. A ranking would compare different jobs.
- **Ease of use.** Nobody was observed using any of these. The setup steps above are listed, not timed with people.
- **Other simulators and reducers.** The ones [credited in the design notes](design.md#prior-work) were read about, not run.
