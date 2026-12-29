# History format, `ackfork.history/v1`

One JSON object per line. The first line is the envelope. The last line should be the end record.

```json
{"type":"envelope","schema":"ackfork.history/v1","experiment":"nightly-42","contract":{"id":"one-shot-claim/v1","resource":"show-01/A17","initial":"free","capacity":1},"provenance":{"kind":"test-recording","source":"checkout e2e"},"ordering":{"source":"single-monotonic-recorder"},"window":{"complete":true,"closedWorld":true}}
{"type":"invoke","id":"o1","ord":1,"client":"asha","op":"reserve","resource":"show-01/A17","buyer":"asha","request":"req-asha","attempt":"req-asha#1"}
{"type":"observe","id":"o2","ord":2,"request":"req-asha","attempt":"req-asha#1","result":"confirmed","owner":"asha","receipt":"T-1009"}
{"type":"end","count":2}
```

## The contract

One item. It starts free. The first successful claim owns it for good. A retry with the same request ID and buyer gets the same answer. The same ID with another buyer must be refused. Anything else (release, transfer, expiry, more than one unit, a second resource) is rejected as unsupported.

## Records

| Type | Fields | Meaning |
|---|---|---|
| `invoke` | `id`, `ord`, `client`, `op`, `resource`, `request`, `attempt`, and `buyer` for `reserve` | A call left the client. `op` is `reserve` or `read`. |
| `observe` | `id`, `ord`, `request`, `attempt`, `result` | Something reached the client, or it stopped waiting. |
| `edge` | `before`, `after` | One record happened before another. Only with `declared-edges`. |
| `end` | `count` | How many `invoke` and `observe` records there should be. |

| Result | Ends the request | Notes |
|---|---|---|
| `confirmed` | yes | Needs `owner` and `receipt`. |
| `occupied` | yes | May carry `owner`. |
| `conflict` | yes | Request ID already used with another buyer. |
| `free`, `owned` | yes, for that read | `owned` needs `owner`. |
| `timeout` | no | The client gave up. The claim may still have succeeded. |
| `retry`, `queued` | no | Not a receipt. |
| `pending` | no | Still open when the recording ended. |

Request, attempt and receipt are three different identities. Keep them apart when you export.

## Ordering

| Source | What counts as "before" |
|---|---|
| `single-monotonic-recorder` | `ord`, taken from one counter in one process |
| `declared-edges` | A call before its own reply, plus the edges you declare |
| `none` | A call before its own reply |

Wall clocks from different machines are not an ordering source. Without one, a verdict is still given when every possible order leads to it.

## Verdicts

| Exit | Status | When |
|---|---|---|
| 0 | `legal` | A legal order exists, the evidence is complete and every request was settled |
| 1 | `violation` | No legal order exists, or two records contradict each other directly |
| 2 | `inconclusive` | Records are missing, order matters and is unknown, a request was never settled, or the search ran out of budget |
| 3 | `invalid`, `unsupported` | The file breaks the format, or describes another contract |
| 4 | `tool-error` | The two checkers disagreed, or something failed |

Two receipts for two buyers stay a violation even when other records are missing. No missing record can explain them under this contract.

Limits: 16 KB a line, 5,000 records. Unknown fields, repeated keys, invalid UTF-8 and control characters are refused.

Use synthetic or redacted data. The file is read locally and sent nowhere.
