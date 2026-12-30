# second-buyer

Copy this folder into an AckFork checkout, then run the same test against either build.

```sh
# passes
ACKFORK_TARGET=safe go test -count=1 ./regress/cases/second-buyer

# fails with: contract violated [receipt-wrong-buyer]
ACKFORK_TARGET=crossed go test -count=1 ./regress/cases/second-buyer
```

PowerShell: `$env:ACKFORK_TARGET="crossed"; go test -count=1 ./regress/cases/second-buyer`
