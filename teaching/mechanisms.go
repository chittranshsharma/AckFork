package teaching

import (
	"ackfork/lab"
	"ackfork/raft"
)

// Forgetful leaves the table of finished requests out of its snapshots. A node
// that comes back from one treats a retry as a new request.
type Forgetful struct{ lab.Safe }

func (Forgetful) Name() string { return "forgetful" }
func (Forgetful) Rebuild(_ string, _, next raft.State) raft.State {
	next.Machine.Done = nil
	return next
}

// Crossed keeps finished answers for retries, and looks them up by seat instead
// of by request ID.
type Crossed struct{ lab.Safe }

func (Crossed) Name() string { return "crossed" }
func (Crossed) Before(l lab.Local, c raft.Command) *raft.Outcome {
	if c.Kind != "reserve" || !l.Leader {
		return nil
	}
	for _, s := range l.Saved { // at most one is confirmed, so the order does not matter
		if s.Resource == c.Resource && s.Out.Result == "confirmed" {
			return &raft.Outcome{Result: s.Out.Result, Owner: s.Out.Owner, Receipt: s.Out.Receipt}
		}
	}
	return nil
}

// StaleInstall takes the position of a received snapshot and keeps its own old
// contents.
type StaleInstall struct{ lab.Safe }

func (StaleInstall) Name() string { return "stale-install" }
func (StaleInstall) Rebuild(how string, old, next raft.State) raft.State {
	if how == "install" {
		next.Machine = old.Machine
	}
	return next
}

// LostWrite ignores a failed disk write and acknowledges the entry anyway.
type LostWrite struct{ lab.Safe }

func (LostWrite) Name() string         { return "lost-write" }
func (LostWrite) IgnoresFailedWrites() {}

// Parked accepts a claim while it knows no leader, says it is queued, and has no
// queue.
type Parked struct{ lab.Safe }

func (Parked) Name() string { return "parked" }
func (Parked) Before(l lab.Local, c raft.Command) *raft.Outcome {
	if c.Kind != "reserve" || l.Known {
		return nil
	}
	return &raft.Outcome{Result: "queued"}
}

// Mechanism describes one root cause apart from what a client sees of it. The
// checkers never read this. Tests compare it with what they found on their own.
type Mechanism struct {
	Policy   string   `json:"policy"`
	Cause    string   `json:"cause"`
	Trigger  string   `json:"trigger"`
	Fix      string   `json:"fix"`
	Family   string   `json:"family"`   // generated schedules
	Scenario string   `json:"scenario"` // the smallest explanation
	Rule     string   `json:"rule"`     // what a client can observe in that scenario
	Without  []string `json:"without"`  // inputs that are the trigger. Remove them and nothing goes wrong.
}

// Snapshots in Without stands for the recipe's automatic snapshots.
const Snapshots = "snapshots"

// Mechanisms lists every fault that came with version 2.
var Mechanisms = []Mechanism{
	{"forgetful", "Snapshots leave out the table of finished requests.", "Every node restarts from a snapshot between a lost answer and its retry.", "The table is part of the replicated state and travels in the snapshot.", "rolling-restart", "retry-after-restart", "not-linearizable", []string{"stop-a", "start-a", "stop-b", "start-b", "stop-c", "start-c"}},
	{"forgetful", "Snapshots leave out the table of finished requests.", "The first answer is late, the client retries, and the retry reaches a restarted node.", "The table is part of the replicated state and travels in the snapshot.", "rolling-restart", "late-answer", "conflicting-replies", []string{"stop-a", "start-a", "stop-b", "start-b", "stop-c", "start-c"}},
	{"crossed", "Finished answers are looked up by seat instead of by request ID.", "A second buyer asks the leader after the seat is sold.", "Answers are stored and found by request ID, and the buyer has to match.", "second-buyer", "second-buyer", "receipt-wrong-buyer", []string{"claim-kabir"}},
	{"stale-install", "A received snapshot moves the position and leaves the old contents.", "A replica catches up by snapshot and then leads.", "Position and contents are replaced together.", "lagging-replica", "lagging-replica", "double-confirmation", []string{Snapshots}},
	{"lost-write", "A failed disk write is ignored and the entry acknowledged.", "The disk of a needed follower fails, and the follower restarts.", "A node that cannot write stops before it answers anyone.", "disk-failure", "disk-failure", "double-confirmation", []string{"disk-b"}},
	{"parked", "A node without a leader says a claim is queued and forgets it.", "The claim arrives during an election.", "The node asks the client to retry elsewhere.", "leader-change", "leader-change", "stranded-request", []string{"split-all", "heal"}},
}
