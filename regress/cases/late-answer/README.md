# late-answer

Copy this folder into an AckFork checkout, then run the same test against either build.

```sh
# passes
ACKFORK_TARGET=safe go test -count=1 ./regress/cases/late-answer

# fails with: contract violated [conflicting-replies]
ACKFORK_TARGET=forgetful go test -count=1 ./regress/cases/late-answer
```

PowerShell: `$env:ACKFORK_TARGET="forgetful"; go test -count=1 ./regress/cases/late-answer`
