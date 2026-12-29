// Command stale is a teaching build that answers reads from a leader's local state.
package main

import (
	"ackfork/target"
	"ackfork/teaching"
)

func main() { target.Main(teaching.Stale{}, "Stale local read", true) }
