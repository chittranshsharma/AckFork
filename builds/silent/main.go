// Command silent is a teaching build that hides the bug by not replying.
package main

import (
	"ackfork/target"
	"ackfork/teaching"
)

func main() { target.Main(teaching.Silent{}, "Never answers claims", true) }
