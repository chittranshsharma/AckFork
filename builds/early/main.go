// Command early is a teaching build that confirms a claim before the majority has it.
package main

import (
	"ackfork/target"
	"ackfork/teaching"
)

func main() { target.Main(teaching.Early{}, "Early confirmation", true) }
