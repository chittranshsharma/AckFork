# retry-after-restart

Copy this folder into an AckFork checkout, then run the same test against either build.

```sh
# passes
ACKFORK_TARGET=safe go test -count=1 ./regress/cases/retry-after-restart

# fails with: contract violated [not-linearizable]
ACKFORK_TARGET=forgetful go test -count=1 ./regress/cases/retry-after-restart
```

PowerShell: `$env:ACKFORK_TARGET="forgetful"; go test -count=1 ./regress/cases/retry-after-restart`
