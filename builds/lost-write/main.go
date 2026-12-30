// Command lost-write is a teaching build that goes on after a failed disk write.
package main

import (
	"ackfork/target"
	"ackfork/teaching"
)

func main() { target.Main(teaching.LostWrite{}, "Ignores failed writes", true) }
