# From version 1 to version 2

Old files keep working. Nothing has to be converted.

| File | Version 1 | Version 2 | Reading old files |
|---|---|---|---|
| History | `ackfork.history/v1` | the same | |
| Recipe | `ackfork.recipe/v1` | the same, and `ackfork.recipe/v2` for recipes that need it | Same events, same digests |
| Trace | `ackfork.trace/v1` | the same | |
| Case | `ackfork.case/v1` | `ackfork.case/v2` | Read and judged by the old rules, see below |
| Exported lab test | `ackfork.regression/v1` | the same | |

A schema that this program does not know is refused by name. It is never read as something else.

`TestVersionOneRunsAreUnchanged` in `lab/` keeps 65 digests that were recorded with the old program. `review/testdata/` keeps three cases written by it.

## Recipe version 2

Used only for branches at an exact event, failing disks, slow replies and reboots. A version 1 recipe that contains any of these is refused. A recipe without them is still written as version 1.

## Case version 2

It adds the sign-off over **both** the full and the reduced case. In version 1 a passing reduced case could stand alone in a headline while the full case still failed. Now the full case decides, and both are shown.

One rule is new for version 2 cases: a client that was told "queued" or "retry" after the last trouble and never heard again counts as a failure of its own (`stranded-request`). Version 1 cases are still judged without it, so old verdicts do not change.

## Behavior that changed

| What | Before | Now |
|---|---|---|
| Default reducer | `paired` | `hybrid`. `-strategy paired` gives the old one. The size of the results is nearly the same. The [numbers](benchmarks.md#version-2-reduction) say why |
| Headline of a comparison | Could come from the reduced case | Comes from the full case |
| "No single input can go" | Claimed even if a version had crashed on a smaller case | Not claimed then |
| `verify` | Printed status and mismatches | Also prints one line per level. JSON gained `levels`, `manifest`, `external` and `signer`, and lost nothing |
| `register` with something that is not a build | Exit 4 | Exit 3 |
| A request the recipe does not ask about, never answered by the candidate | Could still count as a fix | `stalled` |
| Reasons, build names and the "separate builds" mark in a case | Taken as written | Compared with the recording. A version 2 case with other words is a mismatch. Version 1 cases are not checked for wording |
| History with `capacity` 0, or with half a character in a string | Accepted | Refused. Leaving `capacity` out still means 1 |
| `-export` over a different test of the same name | Replaced it | Refused, unless `-force` is given |
| `verify` on a file that is no result | `integrity altered` | `integrity unreadable`, still exit 3 |
| Separate builds | `-trimpath` | Also `-buildvcs=false` and `CGO_ENABLED=0`, so their digests differ from version 1 builds. Run `ackfork build` again |

## New commands

`external`, `seal`, and for `verify` the flags `-rebuild`, `-trust` and `-targets`. See [testing a real service](external-services.md) and [what a result proves](trust.md).

## Your own builds

A program made with `target.Main` against version 1 still registers and runs version 1 recipes. It refuses a version 2 recipe, which ends the comparison without a verdict. Compile it again against this version.
