// Command crossed is a teaching build that looks up finished answers by seat.
package main

import (
	"ackfork/target"
	"ackfork/teaching"
)

func main() { target.Main(teaching.Crossed{}, "Answers by seat", true) }
