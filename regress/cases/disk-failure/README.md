# disk-failure

Copy this folder into an AckFork checkout, then run the same test against either build.

```sh
# passes
ACKFORK_TARGET=safe go test -count=1 ./regress/cases/disk-failure

# fails with: contract violated [double-confirmation]
ACKFORK_TARGET=lost-write go test -count=1 ./regress/cases/disk-failure
```

PowerShell: `$env:ACKFORK_TARGET="lost-write"; go test -count=1 ./regress/cases/disk-failure`
