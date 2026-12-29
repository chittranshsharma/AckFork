// Command safe is a build of the correct responder.
package main

import (
	"ackfork/lab"
	"ackfork/target"
)

func main() { target.Main(lab.Safe{}, "Replies after commit", false) }
