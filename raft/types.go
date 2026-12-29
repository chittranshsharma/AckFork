// Package raft is a bounded Raft subset written from the paper: fixed
// membership, elections, log replication, commit rules, snapshots and a
// replicated reservation store.
//
// Step is pure. It never sleeps, sends, writes or looks at another node. The
// host performs the returned effects in order. It must finish a persist effect
// before performing any effect that follows it. Because a leader's own append
// requests wait behind its own flush, a follower's acknowledgment of an entry
// also implies the leader stored it.
package raft

const (
	Follower  = "follower"
	Candidate = "candidate"
	Leader    = "leader"

	ElectionMin = 150
	ElectionMax = 300
	Heartbeat   = 50
)

// Command is one client intent. "noop" is written by a new leader.
type Command struct {
	Kind     string `json:"kind"` // noop | reserve | read
	Resource string `json:"resource,omitempty"`
	Buyer    string `json:"buyer,omitempty"`
	Request  string `json:"request,omitempty"`
}

type Entry struct {
	Index int     `json:"index"`
	Term  int     `json:"term"`
	Cmd   Command `json:"cmd"`
}

type Outcome struct {
	Result  string `json:"result"` // confirmed | occupied | conflict | free | owned
	Owner   string `json:"owner,omitempty"`
	Receipt string `json:"receipt,omitempty"`
}

type Snapshot struct {
	Index   int     `json:"index"`
	Term    int     `json:"term"`
	Machine Machine `json:"machine"`
}

// Durable is everything a node must find again after a crash.
type Durable struct {
	Term int      `json:"term"`
	Vote int      `json:"vote"`
	Snap Snapshot `json:"snap"`
	Log  []Entry  `json:"log"` // entries after Snap.Index
}

// State is one node. Everything outside Durable is lost in a crash.
type State struct {
	Durable
	ID        int     `json:"id"`
	Size      int     `json:"size"` // members are 1..Size
	Role      string  `json:"role"`
	Leader    int     `json:"leader"` // who this node believes leads, 0 if unknown
	Commit    int     `json:"commit"`
	Applied   int     `json:"applied"`
	Scheduled int     `json:"scheduled"` // highest index handed to the host for applying
	Machine   Machine `json:"machine"`
	Votes     []bool  `json:"votes"` // by member, for the current candidacy
	Next      []int   `json:"next"`
	Match     []int   `json:"match"`
	Timer     int     `json:"timer"` // generation of the only live timer
	Rand      uint64  `json:"rand"`
}

type Message struct {
	Type      string    `json:"type"` // vote | vote-reply | append | append-reply | snapshot
	From      int       `json:"from"`
	To        int       `json:"to"`
	Term      int       `json:"term"`
	LastIndex int       `json:"lastIndex,omitempty"`
	LastTerm  int       `json:"lastTerm,omitempty"`
	OK        bool      `json:"ok,omitempty"`
	PrevIndex int       `json:"prevIndex,omitempty"` // echoed in append replies
	PrevTerm  int       `json:"prevTerm,omitempty"`
	Entries   []Entry   `json:"entries,omitempty"`
	Commit    int       `json:"commit,omitempty"`
	Match     int       `json:"match,omitempty"`
	Hint      int       `json:"hint,omitempty"` // where a rejected leader should retry
	Snap      *Snapshot `json:"snap,omitempty"`
}

// Input kinds: boot, timer, message, propose, apply, compact, campaign.
type Input struct {
	Kind  string
	Timer int
	Index int
	Msg   *Message
	Cmd   *Command
}

// Persist is one atomic durable write. Entries from Truncate on are replaced by
// Append. A snapshot replaces everything up to its index.
type Persist struct {
	Term     int       `json:"term"`
	Vote     int       `json:"vote"`
	Truncate int       `json:"truncate,omitempty"`
	Append   []Entry   `json:"append,omitempty"`
	Snap     *Snapshot `json:"snap,omitempty"`
}

// Effect kinds: persist, send, timer, proposed, not-leader, commit, apply,
// applied, restored, role, ignored.
type Effect struct {
	Kind    string
	Persist *Persist
	Msg     *Message
	Timer   int
	Delay   int
	Index   int
	Leader  int
	Quorum  []int
	Entry   *Entry
	Outcome *Outcome
	Reason  string
}
