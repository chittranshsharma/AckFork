// Command forgetful is a teaching build whose snapshots leave out finished requests.
package main

import (
	"ackfork/target"
	"ackfork/teaching"
)

func main() { target.Main(teaching.Forgetful{}, "Forgets finished requests", true) }
