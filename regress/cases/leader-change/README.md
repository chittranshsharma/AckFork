# leader-change

Copy this folder into an AckFork checkout, then run the same test against either build.

```sh
# passes
ACKFORK_TARGET=safe go test -count=1 ./regress/cases/leader-change

# fails with: progress failed [stranded-request]
ACKFORK_TARGET=parked go test -count=1 ./regress/cases/leader-change
```

PowerShell: `$env:ACKFORK_TARGET="parked"; go test -count=1 ./regress/cases/leader-change`
