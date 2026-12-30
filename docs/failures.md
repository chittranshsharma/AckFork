# Failure catalogue

What can go wrong with a one-shot claim, what a client sees of it, and which case in this repository shows it. A **cause** is a mistake in the service. A **rule** is what the client records prove. They are listed apart, because one cause can break different rules and one rule can have several causes.

## Rules a client history can break

| Rule | What the records say | Found by |
|---|---|---|
| `double-confirmation` | Two buyers hold a receipt for one seat | direct rule |
| `stale-read` | "Free" after a confirmed sale had ended | direct rule |
| `conflicting-replies` | One request got two different final answers | direct rule |
| `receipt-wrong-buyer` | A receipt that names someone else | direct rule |
| `not-linearizable` | No order of the calls explains all answers, for example "occupied" when nobody ever got the seat | search |

These need only client records, so they also apply to a recording or a real service.

## Obligations

Silence breaks no rule, so it is judged apart.

| Result | Meaning |
|---|---|
| Unanswered request | A client that waited to the deadline never got a definite answer |
| `stranded-request` | The service said "queued" or "retry" after the last trouble had ended, and nothing ever came of it. The client did all it was asked to |
| Replicas disagree | The recipe asks for equal replicas at the end, and they are not |

## Causes in the lab

All are wrong on purpose and live in `teaching/`. `safe` is the default everywhere, and no import or browser request can turn one of these into a write path of a real service.

| Version | Cause | What sets it off | What clients see in the shipped case | Fix | Case |
|---|---|---|---|---|---|
| `early` | Answers before a majority stored the claim | A split leader | `double-confirmation` | Answer after the commit | `last-seat` |
| `stale` | Reads its own copy without asking anyone | A split leader | `stale-read` | Reads go through the log | `stale-read` |
| `silent` | Never answers a claim | Anything | Unanswered request | | control |
| `refuse` | Refuses everyone | Anything | `not-linearizable` | | control |
| `forgetful` | Snapshots leave out the table of finished requests | Restarts between a lost answer and its retry | `not-linearizable`, `conflicting-replies` | The table travels in the snapshot | `retry-after-restart`, `late-answer` |
| `crossed` | Finds a finished answer by seat, not by request ID | A second buyer after the sale | `receipt-wrong-buyer` | Look up by request ID and compare the buyer | `second-buyer` |
| `stale-install` | A received snapshot moves the position and leaves the old contents | A replica catches up, then leads | `double-confirmation` | Replace both together | `lagging-replica` |
| `lost-write` | Ignores a failed disk write and acknowledges | A bad disk, then a restart | `double-confirmation` | Stop before answering | `disk-failure` |
| `parked` | Says "queued" without a queue | A claim during an election | `stranded-request` | Ask the client to retry elsewhere | `leader-change` |

Each of the last five has a trigger control: without the inputs named as the trigger, the faulty version behaves. `TestMechanisms` in `teaching/` checks this, and `docs/evidence/v2/mechanisms/` holds the two client histories of every case.

```sh
go run ./cmd/ackfork review lagging-replica -baseline stale-install -reduce
ACKFORK_TARGET=stale-install go test -count=1 ./regress/cases/lagging-replica     # red, on purpose
```

## Causes in real code

| Example | Cause | Language and store |
|---|---|---|
| `examples/seatservice` | Look, then write, with no lock | Go, memory |
| `examples/booking` v1 | Look, then write, in two statements | Python, SQLite |

## Not covered

Release, expiry, refunds, more than one unit, payments, clock skew, lying nodes, corrupted messages, membership changes, and disks that return wrong data without an error.
