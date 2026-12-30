package regression_test

import (
	_ "embed"
	"testing"

	"ackfork/regress"
)

//go:embed fixture.json
var fixture []byte

// Run with ACKFORK_TARGET set to a program under builds/. The default is safe.
func TestRegression(t *testing.T) { regress.Run(t, fixture) }
