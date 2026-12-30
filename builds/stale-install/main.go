// Command stale-install is a teaching build that takes a snapshot's position without its contents.
package main

import (
	"ackfork/target"
	"ackfork/teaching"
)

func main() { target.Main(teaching.StaleInstall{}, "Keeps old contents", true) }
