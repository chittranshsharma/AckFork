# lagging-replica

Copy this folder into an AckFork checkout, then run the same test against either build.

```sh
# passes
ACKFORK_TARGET=safe go test -count=1 ./regress/cases/lagging-replica

# fails with: contract violated [double-confirmation]
ACKFORK_TARGET=stale-install go test -count=1 ./regress/cases/lagging-replica
```

PowerShell: `$env:ACKFORK_TARGET="stale-install"; go test -count=1 ./regress/cases/lagging-replica`
