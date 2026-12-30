# Design

## The question

Two versions of a service may pick different winners and both be right. They may agree and both be wrong. A version that stops answering has no contradictions at all. So each side is judged alone, on five separate questions, before anything is compared.

| Question | Source | Values |
|---|---|---|
| Was the contract kept? | Client records only | legal, violated, inconclusive |
| Did the service do its job in time? | Client records, and replica agreement if the recipe asks for it | satisfied, failed, unknown |
| Did consensus rules hold? | Lab observer | passed, violation, unknown |
| Did an answer leave with no commit behind it? | Event trace | none, sent |
| Is the evidence enough? | Gaps, truncation, inputs that could not be applied | complete, partial, incompatible |

| Decision | Meaning |
|---|---|
| `fixed-on-this-case` | Baseline broke the contract. Candidate kept it, finished, and passed three control runs. |
| `both-legal` | Nothing broke, so nothing was fixed. |
| `still-failing` | Same rule broken by both. |
| `different-violation` | The symptom changed, or the candidate sent an answer with no commit behind it. |
| `regressed` | Only the candidate breaks it. |
| `stalled` | No contradiction, and not everyone was answered. |
| `control-failed` | Looks fixed here, fails with no faults, with the claims swapped, or on the next seed. |
| `inconclusive`, `not-comparable`, `infrastructure-error` | No sign-off. The reason is given. |

Both versions run twice. Different digests for one recipe end the comparison.

When the case was also reduced, both the full and the reduced case are judged, and the full case decides. A passing reduced case never becomes the headline of a failing full one. The page, the command line, the case file and the exported test all say so.

## Packages

| Path | Job | May import |
|---|---|---|
| `history/` | contract, JSONL, verdicts | standard library, Porcupine |
| `capture/` | recorder for your own tests | `history` |
| `raft/` | pure consensus steps, replicated store | nothing local |
| `lab/` | scheduler, network, disks, clients, invariants, traces | `raft`, row types from `history` |
| `teaching/`, `builds/` | responders that are wrong on purpose, and their programs | `lab`, `raft`, `target` |
| `storage/` | file log and snapshots | `raft` |
| `external/` | runs and judges a real service over HTTP | `history` |
| `review/`, `regress/` | judge, compare, reduce, cases, exports | the above |
| `evidence/` | manifests, signatures, levels of checking, rebuilds | the above |
| `api/`, `server/`, `cmd/`, `web/` | one request surface, two hosts, one interface | the above |
| `compare/`, `scripts/` | harnesses for other tools, experiments | the above. `compare/porcupine` is a module of its own |

`history` never imports the engine. Faults live in `teaching/` only.

## Consensus

`raft.Step(state, input)` returns a new state and an ordered list of effects. It performs none of them. Two choices matter:

- **One queue per node.** The host performs effects in order and stops at an unfinished disk write. A vote or acknowledgment can never leave before the write it depends on. A leader's own append requests wait too, so a follower's acknowledgment implies the leader has the entry.
- **Applying is a separate input.** A commit schedules it. That makes room for a snapshot to arrive in between, and a late callback for an index the snapshot already covers is ignored.

Reads go through the log. There is no lease, no read index, no pre-vote and no membership change. An isolated leader keeps believing it leads. The lab uses that on purpose.

| Rule | Paper | Test |
|---|---|---|
| One vote per term, stored first | 5.2, Figure 2 | `TestVoteOncePerTerm` |
| Fresh log wins the vote | 5.4.1 | `TestVoteFreshness` |
| Count voters, not messages | 5.2 | `TestDuplicateVotesAreNotAMajority` |
| Previous entry must match, heartbeats included | 5.3 | `TestAppendConsistencyCheck` |
| Replace only a conflicting suffix | 5.3 | `TestConflictingSuffixIsReplaced` |
| Commit by counting only in the current term | 5.4.2 | `TestOldTermEntryCommitsOnlyThroughCurrentTerm` |
| Follower commits only what was verified | Figure 2 | `TestFollowerCommitIsBoundedByTheVerifiedPrefix` |
| New leader commits an empty entry | 8 | `TestLeaderWritesNoopAndCommitsWithMajority` |
| Snapshot carries saved answers | 7, 8 | `TestSnapshotInstall` |

## The lab

One queue ordered by tick, then external inputs in written order, then insertion order. Every random draw is a hash of the seed and a stable name such as "link A to B, message 17", so an extra message somewhere does not reshuffle the rest.

- A partition is checked when a message arrives. Healing does not bring anything back.
- A crash drops memory, queued effects and unfinished writes. Messages already in flight still arrive. Timers and callbacks from the earlier incarnation do not count.
- Crashes can be armed for a boundary: before or after a flush, after applying, before or after a snapshot flush.
- Pending work is plain data, so a run can be copied at any event. Restoring any copy reaches the same digest as a full replay.
- A branch is a new recipe with the parent's digest and the exact place where it starts. The shared prefix is compared event by event.

An observer with a view no node has checks election safety, log matching, commit stability, durable quorum, apply order, state machine safety and leader completeness. State machine safety compares the whole store of every replica at each applied entry, not only the entries.

A run started on disks that already hold data says so in its history. Its verdict is then inconclusive at best, because earlier customers are not in the recording.

### Exact places in a run

Many events share one tick, so a tick is not a place. A **cursor** is the digest of the run, the number of an event, a side (before or after), and an ID made from the event's content. A cursor from another run is refused.

The scheduler works in **units**: taking in one input, or performing one queued effect. A run can be stopped between any two units and nowhere else. Some events belong to one unit, for example a role change and the term change with it. A cursor between them is refused, with the real bounds and the reason. The page then offers the nearest places that exist.

A branch may hold, drop or bring forward a pending message, let a flush fail, add inputs, or replace the future. It becomes a recipe of version 2 with the number of units before the cut and a digest of all events up to there, so it replays from tick zero without the parent. If the prefix comes out different, the run is refused.

Checkpoints are an optimization and never a source of truth. A copy shares the finished part of the event list and copies everything else. Up to 64 are kept per run and 8 runs at a time. If a run has been dropped, it is computed again and the answer says `cold`.

Comparing two runs gives the first event that differs, the state of each replica on both sides, and the first difference a client could see.

### Responders

A **responder** decides when to answer a client. It sees only the node's own belief and its applied owner. The faults are responders of a few lines each in `teaching/`. Five of them also use small hooks, for example what goes into a snapshot, that `safe` does not have. [The catalogue](failures.md) lists cause, trigger and symptom of each. Vote counting, the network and the checkers are identical in every run.

## The checker

Two rule sets, in this order:

1. **Direct contradictions**: two receipts, changing answers to one request, a receipt naming someone else, "free" after "sold". Each survives missing records.
2. **Search**: is there any sequential order that explains every answer? Porcupine and a separately written enumerator both answer, on up to nine operations. If they ever disagree, the result is a tool error, not a verdict.

An unanswered claim may have happened at any later moment, or never. Both checkers allow for that. An unanswered read constrains nothing. Order comes from the `ord` field, never from the position of a line.

With a partial order, violation is certain if even the weakest known order fails. Legality is certain only if every complete order passes. If the operation-level check cannot decide a complete recording of at most ten rows and eight operations, the fallback enumerates recorder orders consistent with the edges. Every such order must admit a legal linearization, although the linearization can differ. The fallback caches equivalent interval constraints. Mixed outcomes or an exhausted work budget remain inconclusive.

## The reducer

It removes inputs, never recorded events, and reruns from tick zero. A smaller recipe survives if the baseline still breaks the same rule for the same customers, who were told the same things, **and** the candidate still passes the whole review, its three control runs included. Claims in the contradiction and requests with a deadline are pinned. The deadline and horizon never move.

Removal goes by halves, then singles, then a fault together with whatever ends it, then weaker faults. At the end every remaining single removal is tried once more. Only then does the result claim that no single input can go. It never claims to be the smallest possible case.

`needs-heal` is a constructed example of why both halves matter. The failure alone does not need the network to heal. The fix does.

That is the **paired** strategy. **Hybrid**, the default since version 2, gives the same guarantee with fewer runs. It guesses with the cheap rule below, asks the full question about the result, walks back along its accepted steps if the answer is no, and ends with the same trial of every remaining removal. The last check of all reuses nothing. If a version crashes on some smaller case, the result no longer claims that no input can go.

Two cheaper strategies exist for comparison. **Baseline-only** never runs the candidate. **Recovery-aware** does not either, but refuses to leave a partition or a crash open if the original ended it. In the first measurements it kept as many valid comparisons as the paired strategy with 59.9% fewer search runs, so the extra runs buy a guarantee and little else. In version 2 it lost 1 of 128 and was still the cheapest. [Numbers](benchmarks.md#reduction).

Every engine run counts against the limit, and a test compares the reported number with a counter around the engine.

## Storage

Each record has a length, a checksum of the length and a checksum of the payload. A record that simply stops at the end of the file is an unfinished write and is cut off. A last record that ends in zeros is one too, because a file can grow before its data arrives. Any other complete record with a bad checksum stops recovery, even if it is the last one, because guessing there could drop an acknowledged vote. The price of the zero rule: a last record whose final byte decayed to exactly zero would be taken for an unfinished write. Snapshots are published by rename before the log is rewritten. A crash in between is recoverable, and tested. It can leave the new snapshot with the previous term and vote, which the protocol tolerates.

The first failed write makes the log refuse every later one, because the file no longer matches what the node believes. The directory is flushed as well as the file, so that a new log cannot lose its name. Windows cannot flush a directory, and what a power cut does there is not known.

`TestKilledProcessKeepsReceiptsAndDropsUncommitted` kills a real child process. It does not simulate power loss. The lab's disk model does that, and nothing here tests an actual power cut.

## Trust

- Imported files are data. Decoding is strict and bounded, and a key may not appear twice in any spelling, because the page and this program would then read different values. Verdicts inside a case are recomputed and compared, never believed. This shows that records are consistent, not that they are genuine. Without `-replay` nothing checks that a stored history follows from its stored events. A case without its control runs shows no fix until it is replayed.
- A browser can name a registered build by ID. Only the command line can add one.
- The server listens on loopback, checks `Host` and `Origin`, and accepts JSON only.
- An exported test is fixed text. Recipe data goes into `fixture.json` and nowhere else.
- A report page carries its case as inert JSON under a policy that blocks every request.
- What a file proves about itself is split into levels, and none of them stands for another. [The trust model](trust.md).
- Only a targets file named on the command line can start an outside service.
- Separate builds are trusted local code. They run in an empty directory with a timeout and almost no environment. That is hygiene, not a sandbox.

## Interface

The visual decisions follow Apple's Human Interface Guidelines. What came from them: system type at desktop sizes, semantic colors in both appearances, one translucent layer for the toolbar, one or two prominent buttons a view, no in-app appearance switch, 44-point targets on narrow screens, and every status in words as well as color. Contrast is recomputed by a test.

The rest follows from the subject. The one distinctive element is the ticket whose stub shows which disks held the claim. The same three letters appear on the receipt, in the evidence and in the lanes, so "one of three" means the same thing everywhere.

The page renders what the engine recorded. It runs no consensus of its own. In the static build the engine itself is the Go code compiled to WebAssembly.

## Prior work

Each of these does part of this better, and some do most of it. This list comes from reading them. Only Porcupine was run, next to [picire](https://github.com/renatahodovan/picire), a delta debugging tool. [The comparison](comparison.md).

- Simulation and pinned failures: [Moirae](https://github.com/pchrysostomou/moirae), [Faultline](https://github.com/hmdsefi/faultline), [detersim](https://github.com/SHzzzAyys/detersim), [ldgr](https://github.com/ldgr-rs/ldgr), [raft-control-plane](https://github.com/AshrithaG/raft-control-plane), [Antithesis](https://antithesis.com/docs/product/debugging/)
- Comparing two systems: [Ordeal](https://docs.byordeal.com/concepts/system-differential/)
- Reducing distributed failures: [DEMi](https://www.usenix.org/conference/nsdi16/technical-sessions/presentation/scott)
- Interactive traces: [Oddity](https://arxiv.org/abs/1806.05300), [RaftScope](https://github.com/ongardie/raftscope)
- Checking histories: [Porcupine](https://github.com/anishathalye/porcupine), [Jepsen](https://github.com/jepsen-io/jepsen)

The bet here is narrower: a review workflow for one contract, where a fix has to be shown and not just a missing failure.

## Independent review of version 1

A separate AI reviewer read the checker, the protocol and the comparison without having written them. It reported nine defects by reading alone. All nine were turned into failing tests, confirmed, and fixed.

| Found | Effect before the fix |
|---|---|
| Read attempts and claims shared one name space | A receipt could be hidden, and two winners judged legal |
| Only the first answer to a read was checked | Two different owners judged legal |
| A refusal to one buyer settled another's open claim | Incomplete history called complete |
| `Owner` replaced `owner` in a record | A second spelling could change evidence |
| Leader completeness ignored terms | A legal late leader reported as a violation |
| A failed control was dropped on verification | A blocked change could read as fixed |
| Verdicts without observations were ignored | A client history could carry a claimed fix |
| A replay that replayed nothing passed | "Verified" with no check behind it |
| An empty expectation made silence a success | A silent build could be signed off |

## Second audit

On 30 December 2026 two AI reviewers that had not written the code tested it from separate copies, with fuzzers and models of their own. They found no safety bug in `raft.Step`. Everything they reported was first turned into a failing test here.

| Found | Effect before the fix |
|---|---|
| Save after a failed write | Acknowledged, then lost on restart |
| New log file never named on disk | A power cut could remove the first acknowledged writes. Shown on a model, not on hardware |
| Zero-filled last record | A node refused to start |
| Second run on used disks | A correct build reported as double-booking |
| Observer started from compacted disks | False alarms, and one missed rule |
| Replicas compared by log entries only | A replica with a different store went unreported |
| End of recording stamped too early | Valid branches refused |
| Owner read from a map with two items | Different digests for one input |
| Long logs copied into every event | One small recipe could use 900 MB |
| Times above 2^60, such as nanoseconds | False violation, or a refusal |
| Calls written after their answers | A stale read judged legal |
| First call lost, retry recorded | A refusal instead of "inconclusive" |
| One finding per pair of receipts | A 750 KB file could exhaust memory |
| Case with its review removed | A failed control read as a fix |
| Two spellings of one key in a case | The page could show a verdict that was never checked |
| Candidate that answers without a commit | Signed off as a fix |
| Control run whose inputs were skipped | Passed here, failed in the exported test |
| Export with a bad reduction or an unknown build | Wrote a test the fix itself fails |
| Two buyers with one request ID | The second one's missed deadline was hidden |
| Output and time limits for separate builds | Neither held |
| Two requests at once on the build list | A data race |
| Exit codes | Bad flags gave 2, missed deadlines gave 0 |

The same audit found these in the reducer: elapsed time always reported as zero, failures matched by rule name alone, one engine run per case not counted, and paired reduction that skipped the control runs.
