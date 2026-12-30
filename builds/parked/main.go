// Command parked is a teaching build that says a claim is queued and has no queue.
package main

import (
	"ackfork/target"
	"ackfork/teaching"
)

func main() { target.Main(teaching.Parked{}, "Forgets queued claims", true) }
