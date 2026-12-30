# Version 2 reduction experiment: the rules, written first

This page was written on 30 December 2026, before the hybrid reducer existed and before any strategy ran on the evaluation set. The results are in [benchmarks.md](benchmarks.md#version-2-reduction).

## Two sets

| Set | Directory | Attempts per fault | Kept per fault, at most | Use |
|---|---|---|---|---|
| Development | `bench/v2/dev` | 120 | 10 | Build and tune on it freely |
| Evaluation | `bench/v2/eval` | 240 | 20 | Run once the reducer is finished. No tuning afterwards |

Both come from `scripts/corpus` with seeds that never meet. Seven faults take part: `early` and `stale` from version 1, and the five new ones.

A schedule has two layers. The first is one of the generated families, which leads towards the fault. The second is unrelated trouble: short splits, splits that change shape, restarts, slow links, lost replies, extra elections, bystanders and sometimes a third buyer.

```sh
go run ./scripts/corpus -check bench/v2     # hashes, then draws both sets again and compares every byte
```

## Which schedules count

Every attempt is in the manifest under one outcome. The outcomes add up to the attempts. A schedule is kept if `review.Compare` answers `fixed-on-this-case` for the faulty version against `safe`, up to the limit, in the order drawn. Repeated recipes are dropped and counted. Nobody picks cases by hand.

Rates over all attempts and results on kept cases answer different questions. The first says how often a fault shows. The second says how well a reducer works once a fault has shown. They are never mixed in one number.

## What is measured

Each strategy gets the same recipe, the same limit and the same check afterwards. The check runs outside the reducer with nothing cached.

- **Valid pair:** the same clients suffer the same harm, read from the records again by separate code, once the auditor has named the clients to look at, and `review.Compare` still answers `fixed-on-this-case` with all controls.
- **False fix claim:** the strategy says its result is verified and the check disagrees.
- **New harm:** harm to clients that the original did not show.
- **Runs:** every execution of either version, including controls, retries and the strategy's own final check. The outside check is counted apart. The end-to-end cost is the sum.
- **Kept:** actions and events left.
- **Time:** the median of three repetitions, with paired differences per case.

Limits: 40, 100 and 400 runs. The headline is 400.

## When the hybrid becomes the default

All four have to hold on the evaluation set at 400 runs, compared with `paired`:

1. no false fix claims
2. at least as many valid pairs
3. at least 20% fewer runs in total, the strategy's own checks included
4. a median number of kept actions within 10%

If one fails, `paired` stays the default. `recovery-aware` is reported next to both, whoever wins.

## Limits of this experiment

- One author wrote the generator, the faults and the reducers. The evaluation seeds are fresh. The families are the same as in development.
- The older corpus in `bench/heldout` has been evaluated before. It is a regression check here and not unseen data.
- `safe` has to finish, so faults that never end are missing.
- `stale` rarely shows in these schedules. Its share of the cases is small.

## After the evaluation

The reviews that followed found defects in the reducer's surroundings: controls that ignored requests added by a branch, a review that let an unanswered read pass, an unknown strategy that was accepted silently. They were fixed. Nothing was tuned. All 1,920 rows were then run again and are the same as before, times aside.
