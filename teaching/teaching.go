// Package teaching holds responders that are wrong on purpose. Only the lab and
// the labeled builds under builds/ use them. The consensus engine, the network
// and every checker are the same as in a safe run.
package teaching

import (
	"ackfork/lab"
	"ackfork/raft"
)

// Early confirms a claim as soon as it sits in the leader's own log.
type Early struct{ lab.Safe }

func (Early) Name() string { return "early" }
func (Early) Proposed(l lab.Local, c raft.Command) *raft.Outcome {
	if c.Kind != "reserve" || l.Owner != "" {
		return nil
	}
	return &raft.Outcome{Result: "confirmed", Owner: c.Buyer, Receipt: raft.Receipt(c)}
}

// Stale answers reads from local state while the node believes it leads.
type Stale struct{ lab.Safe }

func (Stale) Name() string { return "stale" }
func (Stale) Before(l lab.Local, c raft.Command) *raft.Outcome {
	switch {
	case c.Kind != "read" || !l.Leader:
		return nil
	case l.Owner == "":
		return &raft.Outcome{Result: "free"}
	}
	return &raft.Outcome{Result: "owned", Owner: l.Owner}
}

// Silent commits claims and never tells anyone. It removes the contradiction by
// removing the service.
type Silent struct{ lab.Safe }

func (Silent) Name() string { return "silent" }
func (Silent) Applied(c raft.Command, o raft.Outcome) *raft.Outcome {
	if c.Kind == "reserve" {
		return nil
	}
	return &o
}

// Refuse turns every claim away.
type Refuse struct{ lab.Safe }

func (Refuse) Name() string { return "refuse" }
func (Refuse) Before(_ lab.Local, c raft.Command) *raft.Outcome {
	if c.Kind != "reserve" {
		return nil
	}
	return &raft.Outcome{Result: "occupied"}
}

// All lists every in-process responder by name. "safe" is the default everywhere.
var All = map[string]lab.Responder{"safe": lab.Safe{}, "early": Early{}, "stale": Stale{}, "silent": Silent{}, "refuse": Refuse{},
	"forgetful": Forgetful{}, "crossed": Crossed{}, "stale-install": StaleInstall{}, "lost-write": LostWrite{}, "parked": Parked{}}

// Names lists them in the order menus show.
var Names = []string{"safe", "early", "stale", "silent", "refuse", "forgetful", "crossed", "stale-install", "lost-write", "parked"}
