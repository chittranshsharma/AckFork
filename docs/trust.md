# What a result file proves

A case file carries verdicts, recordings and digests, and all of them were written by whoever made the file. `ackfork verify` separates what it checked from what it was told. There is no overall mark, because every line below can be true while another is not.

```sh
go run ./cmd/ackfork review last-seat -reduce -case case.json
go run ./cmd/ackfork seal case.json -out sealed.json
go run ./cmd/ackfork verify -replay -rebuild sealed.json
```

## Levels

| Level | Question | Answers |
|---|---|---|
| `integrity` | Are these the records that were sealed, and do the verdicts follow from them? | `intact`, `unsealed` (no manifest binds them), `altered` (names the part), `unreadable` (no result at all, or one of another version) |
| `replay` | Do the recipes give the same events here, controls included? | `agreed`, `mismatch`, `unavailable`, `not-run`, `not-applicable` |
| `reduction` | Does the reduction take the same steps here, and can really no input go? | `agreed`, `mismatch`, `unverifiable`, `unavailable`, `not-run`, `not-applicable` |
| `rebuild` | Does the source here give the binaries that ran? | `agreed`, `mismatch`, `unverifiable` (other source), `unavailable` (other system or tools), `not-run`, `not-applicable` |
| `publisher` | Did the holder of a key **you** chose sign it? | `authenticated`, `unsigned`, `unknown-signer`, `wrong-signer`, `invalid-signature` |
| `rerun` | Does an outside service give the same verdict today? | `agreed`, `mismatch`, `unverifiable`, `unavailable` |

The exit code answers what was asked: 0 if every requested level holds, 1 for a contradiction or a missing signature with `-trust`, 2 if a requested level could not be reached, 3 for a file that cannot be read. `-json` prints the same levels, and a test compares the two.

## What each level does not show

- **Integrity** does not show who wrote the file. An author can change a record and make a new manifest. Only a replay or a signature notices.
- **Replay** uses the versions built into the program you run, never code from the file. It shows that the events follow from the recipe on that code. It says nothing about the separate binaries, which is what `rebuild` is for.
- **Reduction** repeats every recorded attempt, also the rejected ones, then removes each remaining input for real. "None can go" is about single inputs. It does not mean the smallest possible case.
- **Rebuild** compares on one system with the same Go version. A Windows and a Linux program are never the same file, and nothing here claims they are.
  It also runs each rebuilt program on the recorded recipes. A program that carries the right name and gives other events is a mismatch.
- **Publisher** shows who vouches for the records, not that they are true.
- **Rerun** is about today. A real service has its own threads, so it can agree now and still say nothing about an old recording. The file digests in the evidence decide whether it is the same service at all.

## Trace and build identity

New traces use `ackfork.trace/v2`. The original event digest remains stable for cursors and comparisons. A required second digest binds it to the trace schema, engine and policy. Full and reduced case pairs separately bind each role, trace identity, build ID, label, binary digest and remaining build metadata. Existing v1 traces still open under the older checks.

The CLI also checks custom build IDs against locally registered executable bytes when available. It reads only paths in the local registry and never starts those files during this check. A mismatch blocks sign-off. Missing registrations are reported as unavailable. These consistency checks cannot authenticate an unsigned file. Use `-trust` with a known key to check authorship and `-rebuild` to compare against source.

## What no level catches

An independent review tried to pass off false results. The ones that worked are fixed. These remain:

- A local registration says which bytes are on this machine today. It cannot establish who built them. A changed registration may mean a version update.
- The title of a case and the `provenance` of a history are statements by the author.
- "No single input can go" is a claim about repeatable builds. A separate build that gives different answers from run to run can make it wrong without being noticed each time.
- Client names are checked against the scheduled calls. An author who changes both the schedule and recording can still make consistent unsigned evidence.
- Legacy v1 traces have only the event digest. Their policy and custom aliases are unbound.
- `-replay` does not repeat a reduction that allows more than 10,000 engine runs, and answers `unverifiable`. Below that, a file made for the purpose can still keep it busy for a while.

## The sealed file

`ackfork.sealed/v1` holds the result, unchanged in meaning, and a [DSSE](https://github.com/secure-systems-lab/dsse) envelope around a manifest (`ackfork.manifest/v1`). The manifest names:

- the digest of the result and of each part: recipes, policies, controls, observations of both sides, verdicts, reduction log, sign-off
- the source: Git commit if there is one, clean or dirty, and a digest over every public file, uncommitted ones included. It is the `h1` scheme of Go modules, one line per file. `docs/evidence/v2/repro.json` is left out, because it contains this digest
- Go version, target, build flags, dependency lock files, and the digest of each separate binary
- the files of an exported test, with `-export NAME`

Parts are hashed in one canonical form: names sorted, no spaces, numbers as written, repeated names refused. Measured times sit in a section of their own named `volatile`. They are bound too, and leaving them out of the rest is what makes two seals of one experiment equal.

It holds no user name, host name, folder or email address. `TestManifestIsDeterministicAndPrivate` checks this on the machine it runs on. Look at the free text of your own recipe before you publish it.

`seal` refuses a case that does not verify, and builds that the current source does not give.

## Signing

Optional. Keys are ordinary Ed25519 keys in PEM form, and signing uses Go's standard library.

```sh
openssl genpkey -algorithm ed25519 -out private.pem
openssl pkey -in private.pem -pubout -out public.pem
go run ./cmd/ackfork seal case.json -sign private.pem -out sealed.json
go run ./cmd/ackfork verify -trust public.pem sealed.json
```

The file names its key only as a hint. It never contains the key, and nothing is trusted until you pass one. Get the public key from the publisher in some other way than the file. There is no key server, no expiry and no revocation. If you need those, sign the sealed file with [Sigstore](https://www.sigstore.dev/) as well.

Do not commit the private key. The tests make keys that live as long as the test.

## Reproducible builds

```sh
go run ./scripts/repro
```

copies the public files into two new folders with paths of different length, installs the page's dependencies, builds everything in both with empty Go caches, and compares every program, the WebAssembly engine and each file of the page. It also compares the page with the committed `web/dist`. It exits with 1 on any difference. CI runs it on Linux with Go 1.27.5 and Node 24.16.0, the versions `web/dist` was built with.

`-spoil raft/raft.go` changes one file in the second folder, to see the check fail.

What made it work: `-trimpath` (no folder names), `-buildvcs=false` (a copy without Git gives the same file), `CGO_ENABLED=0`, `npm ci`, and an example recording without measured times. One file differs between systems for a good reason: the recorded example names the digests of the native programs that made it.

## In the browser

Opening a file runs the first three levels and shows them in words, one line each. Binaries cannot be rebuilt in a page, and it says so. Paste a public key to check a signature. A file whose records do not match is refused.
