# Held-out reduction cases

In `bench/heldout`.

117 failing schedules from 13 families. They were generated and frozen on 30 December 2026, before any reduction strategy ran on them.

- **Manifest:** sha256 `670b85de66efbfb89d28469e5ac19ae88a41ba88818ad124c1b84675a7cb4ad8`. It holds the sha256 of every case. `TestHeldOutCorpusIsTheFrozenOne` fails if either changes.
- **Generator:** `scripts/heldout`, sha256 `c71d4b4b4f8fb00661aa1b143f56d87eb6038605362af77de21db93e27b271ab` when the corpus was made. It uses none of `lab.Generate`.
- **Who wrote it:** a separate AI agent, working in a copy of the project with the reducer and the benchmark removed. It is independent of the reducer's code, not of the project. No person outside the project was involved.

```sh
go run ./scripts/heldout -check bench/heldout      # hashes, then judges every case again
go run ./scripts/heldout -out heldout-again       # a few minutes, the same bytes
```

## How cases were chosen

Each family draws schedules from seed 20261230 and keeps the first nine that `review.Compare` calls `fixed-on-this-case`. 782 schedules were run and dropped because the faulty build happened not to fail on them.

## What to keep in mind

- **One revision.** A first attempt had 12 families, 10 cases each, and few stale reads. A family was added and the cap lowered. The decision used acceptance counts only.
- **Two kinds of failure.** 99 cases double-confirm, 18 read stale. The variety is in the schedules.
- **Baseline and family go together.** Every stale-read case comes from `stale-reader` or `cut-off-branch`.
- **`cut-off-branch` is aimed at the bug.** It isolates the first leader and reads from it.
- **Equal family sizes are not natural frequencies.**
- **Every fault ends,** because the safe build has to finish. Schedules with a permanent fault are absent.
- **Shared shapes.** 104 cases force at least one election, and every case ends with one read by "auditor".

## Evaluation

Run once, on 30 December 2026, after the reducer's last change. The results are in [benchmarks.md](benchmarks.md#reduction). Before that run, all 117 cases were judged again with the corrected review and all were still usable.

What changed between freezing and evaluation: the audit fixes in the checker, the lab and the review, the stricter failure signature, and the control runs in paired reduction. The last one came from an exploratory case. No held-out result was looked at before them. The old reducer was later run on these cases once, to see whether it had ever changed a victim. It had not.
