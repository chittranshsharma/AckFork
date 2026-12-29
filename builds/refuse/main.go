// Command refuse is a teaching build that hides the bug by refusing everyone.
package main

import (
	"ackfork/target"
	"ackfork/teaching"
)

func main() { target.Main(teaching.Refuse{}, "Refuses every claim", true) }
