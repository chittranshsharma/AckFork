# Testing a real service

AckFork can drive a service it knows nothing about, written in any language, and judge what its clients saw. The service runs as its own program with its own threads, disk and clock.

## Quickstart

You need Go and Python 3. The example is a booking service on SQLite with two versions. `v1` looks at the seat and then writes. `v2` writes only if the seat is still free.

```sh
go run ./cmd/ackfork external examples/booking/last-seat.json \
  -targets examples/booking/targets.json -baseline v1 -candidate v2 -out evidence.json
```

Open `evidence.json` in the workbench with **Open**, or run `ackfork verify evidence.json`. Add `-export NAME` to write a Go test for the candidate. The one in `regress/services/last-seat` was made this way:

```sh
go test ./regress/services/last-seat                      # v2 passes
ACKFORK_SERVICE=v1 go test ./regress/services/last-seat   # v1 fails
```

## Three kinds of evidence

| | `audit` | `external` | `review` |
|---|---|---|---|
| What runs | nothing, it reads a recording | your program | a program built on the lab |
| Order of events | as recorded | arranged at barriers you add | fixed by a seed |
| Same input, same run | not applicable | often, never guaranteed | always |
| Consensus rules, replicas, disks | not checked | not checked | checked |
| Best result | `legal` | `held-on-this-schedule` | `fixed-on-this-case` |

The same workload does not mean the same schedule. The operating system decides which thread runs next, so an unlucky order may never come up again. A barrier removes the choice that matters: every call waits at one named point until all have arrived. Everything after that point is still free.

## Results

| Result | Meaning | Exit code |
|---|---|---|
| `held-on-this-schedule` | The baseline broke the same rule in every coordinated run. The candidate answered every request correctly in all of its runs, with and without barriers. | 0 |
| `candidate-broke` | The candidate broke the contract at least once. | 1 |
| `candidate-silent` | Some request to the candidate got no definite answer in time. | 1 |
| `baseline-did-not-fail` | There is nothing to compare. | 1 |
| `flaky` | The baseline failed only sometimes, or in different ways. | 2 |
| `inconclusive` | A run ended early, a reply was malformed, a barrier was missed, or there was only one run. | 2 |

Every run starts a new process on an empty data folder, which is removed afterwards. A contradiction seen by clients counts against the candidate even if the run then went wrong. For the baseline it counts as a reproduction only if the planned schedule happened.

## Wrapping your own service

Write a small adapter next to the service. [`examples/booking/adapter.py`](../examples/booking/adapter.py) is a complete one in the Python standard library. It imports both versions unchanged. Its barrier sits in the database connection, just before an `UPDATE`, so neither version had to be edited.

The adapter:

1. reads `ACKFORK_DATA` (a private folder for all of its files) and `ACKFORK_TOKEN` from the environment,
2. listens on a free port of `127.0.0.1` and prints one line, `{"protocol":"ackfork.service/v1","url":"http://127.0.0.1:50123"}`,
3. answers the commands below, and refuses any without the token in `X-AckFork-Token`,
4. exits when its standard input closes, so that it never outlives AckFork.

Every command is a `POST` with a JSON body.

| Command | Body | Answer |
|---|---|---|
| `/describe` | `{}` | `{"protocol":"ackfork.service/v1","name":"booking","version":"v1","operations":["reserve","read"],"barriers":["before-write"],"restart":true}` |
| `/reset` | `{"resource":"show-01/A17"}` | `{}`. The seat exists and is free. AckFork checks with a read. |
| `/invoke` | `{"operation":"reserve","resource":"show-01/A17","client":"asha","buyer":"asha","request":"req-asha","attempt":1,"deadline_ms":8000}` | `{"result":"confirmed","owner":"asha","receipt":"9f2c"}` |
| `/barrier` | `{"name":"before-write","parties":2}` | `{}`. The next two calls to get there wait for each other. |
| `/arrived` | `{"name":"before-write"}` | `{"arrived":2}` |
| `/shutdown` | `{}` | `{}`, then a clean exit within three seconds |

- `reserve` answers `confirmed`, `occupied`, `conflict`, `queued` or `retry`. `read` answers `free` or `owned`. Only the first three and the last two are definite.
- The same `request` with a higher `attempt` is a retry. The buyer must get the same receipt again.
- An error is any other status with `{"error":{"code":"unsupported","message":"..."}}`. Use `unsupported` for commands and names you do not know. Any other code ends the run as unusable, because the outcome is unknown.
- A reply may take 64 KiB at most. A reply after the deadline is not waited for.
- `restart: true` promises that data survives a kill.

A barrier needs a limit of its own, so a call that never comes cannot hang the service. AckFork reads the count afterwards and does not use a run in which somebody was missing.

## Files you write

**Targets** say how to start each version. Commands start in the folder of this file, and the first word is looked up on `PATH`. The listed files are hashed into the evidence, so a reader can tell which source ran.

```json
{
  "schema": "ackfork.targets/v1",
  "targets": [
    { "id": "v1", "label": "Look, then write", "command": ["python", "-B", "adapter.py", "v1"], "files": ["adapter.py", "v1/booking.py"] }
  ]
}
```

**Experiments** say what the clients do. The calls of one step go out together. The next step starts when all have an answer or have passed the deadline. [`retry-restart.json`](../examples/booking/retry-restart.json) shows a kill, a restart and a duplicate delivery.

```json
{
  "schema": "ackfork.experiment/v1",
  "name": "Last seat, two buyers",
  "resource": "show-01/A17",
  "deadline_ms": 8000,
  "steps": [
    {
      "calls": [
        { "client": "asha", "operation": "reserve", "buyer": "asha", "request": "req-asha" },
        { "client": "kabir", "operation": "reserve", "buyer": "kabir", "request": "req-kabir" }
      ],
      "barrier": { "name": "before-write", "parties": 2 }
    }
  ]
}
```

## Trust

- Only `-targets` on the command line can name a program. An experiment, an evidence file and a browser request cannot, and opening evidence runs nothing.
- The evidence holds the records of every run, the hashes and the service's own description. It has no commands, paths, tokens or error output.
- A reader judges the records again and refuses a file whose stored result does not follow from them. That shows the file is consistent, not that the runs took place. `ackfork seal` binds it to its source, and `ackfork verify -targets FILE` runs the experiment again. The two answers stay [apart](trust.md).
- A target is your own trusted code. A private folder and a short environment keep runs apart. They are not a sandbox.

## Measured

30 runs per version and mode on Windows 11, raw records in [`evidence/v2/external-last-seat.json`](evidence/v2/external-last-seat.json).

| Version | Barriers | Runs | Kept | Broke |
|---|---|---|---|---|
| v1 | yes | 30 | 0 | 30 |
| v2 | yes | 30 | 30 | 0 |
| v1 | no | 30 | 1 | 29 |
| v2 | no | 30 | 30 | 0 |

Without barriers v1 still failed in 29 of 30 runs, because two requests sent together usually overlap in this small service. One run got lucky. How often that happens depends on the machine, and only the barrier makes the failure dependable.

## Client loss

A single-call step without a barrier can set `"fault": "drop-request"` or `"fault": "drop-reply"`. The driver withholds the request before sending it or withholds the real service response after validating it. Both model a timeout at the client without waiting out the deadline. These are client-boundary faults. The service network and internal clocks are untouched.

Run the [loss example](../examples/booking/loss.json) from the repository root after building the CLI.

```sh
ackfork external examples/booking/loss.json -targets examples/booking/targets.json -baseline v1 -candidate v2 -repeat 3 -out loss-evidence.json
```

The first read should show Asha's ownership after reply loss and a free seat after request loss. After the restart, retrying the same request should settle the claim. Both versions can pass, in which case the command reports that the baseline did not fail. Each completed run records the fault kind and step. Verification checks those records against the workload, client identities and observed timeouts. Concurrent clients within a step can arrive in either order.
