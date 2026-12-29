# mixed-5

Copy this folder into an AckFork checkout, then run the same test against either build.

```sh
# passes
ACKFORK_TARGET=safe go test -count=1 ./regress/cases/mixed-5

# fails with: contract violated [double-confirmation]
ACKFORK_TARGET=early go test -count=1 ./regress/cases/mixed-5
```

PowerShell: `$env:ACKFORK_TARGET="early"; go test -count=1 ./regress/cases/mixed-5`
