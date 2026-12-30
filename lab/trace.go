package lab

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"ackfork/history"
	"ackfork/raft"
)

const (
	TraceSchema  = "ackfork.trace/v2"
	TraceSchema1 = "ackfork.trace/v1"
	Engine       = "ackfork-engine/1"
)

// Event is one thing that happened. Cause is the sequence number of the event
// that led to it, or 0 for an external input or a timer.
type Event struct {
	Seq     int           `json:"seq"`
	At      int           `json:"at"`
	Kind    string        `json:"kind"`
	Node    int           `json:"node,omitempty"`
	Cause   int           `json:"cause,omitempty"`
	Action  string        `json:"action,omitempty"`
	Term    int           `json:"term,omitempty"`
	Index   int           `json:"index,omitempty"`
	Msg     *Msg          `json:"msg,omitempty"`
	Client  string        `json:"client,omitempty"`
	Request string        `json:"request,omitempty"`
	Attempt string        `json:"attempt,omitempty"`
	Cmd     *raft.Command `json:"cmd,omitempty"`
	Out     *raft.Outcome `json:"out,omitempty"`
	Quorum  []int         `json:"quorum,omitempty"` // who voted, or who holds a committed entry
	Stored  []int         `json:"stored,omitempty"` // on reply-sent: which disks hold the entry behind it
	Note    string        `json:"note,omitempty"`
	View    *View         `json:"view,omitempty"` // the node after this event, when it changed
}

type Msg struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	From    int    `json:"from"`
	To      int    `json:"to"`
	Term    int    `json:"term"`
	OK      bool   `json:"ok,omitempty"`
	Entries int    `json:"entries,omitempty"`
	Prev    int    `json:"prev,omitempty"`
	Match   int    `json:"match,omitempty"`
	Commit  int    `json:"commit,omitempty"`
}

// View is what one node knows. Log is present only when it changed.
type View struct {
	Up      bool    `json:"up"`
	Role    string  `json:"role"`
	Term    int     `json:"term"`
	Vote    int     `json:"vote"`
	Leader  int     `json:"leader"`
	Commit  int     `json:"commit"`
	Applied int     `json:"applied"`
	Snap    int     `json:"snap"`
	Durable int     `json:"durable"` // last index safely on disk
	Owner   string  `json:"owner"`
	Log     *[]Cell `json:"log,omitempty"`
}

type Cell struct {
	Index   int    `json:"i"`
	Term    int    `json:"t"`
	Kind    string `json:"k"`
	Request string `json:"r,omitempty"`
	Buyer   string `json:"b,omitempty"`
}

type Violation struct {
	Invariant string `json:"invariant"`
	Seq       int    `json:"seq"`
	Text      string `json:"text"`
}

type Trace struct {
	Schema     string       `json:"schema"`
	Engine     string       `json:"engine"`
	Policy     string       `json:"policy"` // the responder's own label. No checker reads it.
	Recipe     Recipe       `json:"recipe"`
	Events     []Event      `json:"events"`
	History    history.File `json:"history"`
	Violations []Violation  `json:"violations"`
	Skipped    []string     `json:"skipped"` // actions whose precondition did not hold
	Converged  bool         `json:"converged"`
	Truncated  bool         `json:"truncated,omitempty"` // stopped at a bound before the horizon
	Digest     string       `json:"digest"`              // stable event fingerprint, also used by v1 cursors
	Identity   string       `json:"identity,omitempty"`  // versioned, policy-bound fingerprint
}

// digest covers the recipe, every event and the client history.
func (t *Trace) digest() string {
	h := sha256.New()
	enc := json.NewEncoder(h)
	for _, v := range []any{t.Recipe, t.Events, t.History, t.Violations, t.Skipped, t.Converged, t.Truncated} {
		if err := enc.Encode(v); err != nil {
			panic(err)
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// Reply is the evidence behind one definitive answer a client saw.
type Reply struct {
	Row       string `json:"row"` // history record, "e<seq>"
	Seen      int    `json:"seen"`
	Sent      int    `json:"sent"`
	Proposed  int    `json:"proposed"`
	Committed int    `json:"committed"` // 0 if this entry never committed, may be later than Sent
	Applied   int    `json:"applied"`   // on the replying node, before the reply. 0 if not.
	Node      int    `json:"node"`
	Index     int    `json:"index"` // 0 when the node answered without a log entry
	Term      int    `json:"term"`
	Stored    []int  `json:"stored"`
	Need      int    `json:"need"`
	Supported bool   `json:"supported"` // committed before the reply left
	Client    string `json:"client"`
	Request   string `json:"request"`
	Result    string `json:"result"`
	Owner     string `json:"owner"`
	Receipt   string `json:"receipt,omitempty"`
}

// Replies explains every definitive answer from the recorded events.
func (t *Trace) Replies() []Reply {
	out := []Reply{}
	type slot struct{ index, term int }
	committed, proposed := map[slot]int{}, map[slot]int{}
	applied := map[[3]int]int{}
	sent := map[int]Event{}
	logs := map[int][]Cell{}
	for _, e := range t.Events {
		if e.View != nil && e.View.Log != nil {
			logs[e.Node] = *e.View.Log
		}
		switch e.Kind {
		case "propose":
			proposed[slot{e.Index, e.Term}] = e.Seq
		case "commit":
			if len(e.Quorum) == 0 {
				continue // a follower learning of a commit
			}
			for _, c := range logs[e.Node] {
				if k := (slot{c.Index, c.Term}); c.Index <= e.Index && committed[k] == 0 {
					committed[k] = e.Seq
				}
			}
		case "apply":
			applied[[3]int{e.Node, e.Index, e.Term}] = e.Seq
		case "reply-sent":
			sent[e.Seq] = e
		case "reply-received":
			if e.Out == nil || e.Out.Result == "retry" || e.Out.Result == "queued" { // neither settles anything
				continue
			}
			s := sent[e.Cause]
			r := Reply{Row: rowID(e.Seq), Seen: e.Seq, Sent: s.Seq, Node: s.Node, Index: s.Index, Term: s.Term, Stored: s.Stored,
				Need: t.Recipe.Nodes/2 + 1, Client: e.Client, Request: e.Request, Result: e.Out.Result, Owner: e.Out.Owner, Receipt: e.Out.Receipt}
			if r.Stored == nil {
				r.Stored = []int{}
			}
			if a := applied[[3]int{s.Node, s.Index, s.Term}]; a > 0 && a < s.Seq {
				r.Applied = a
			}
			out = append(out, r)
		}
	}
	for i := range out {
		if r := &out[i]; r.Index > 0 {
			k := slot{r.Index, r.Term}
			r.Proposed, r.Committed = proposed[k], committed[k]
			r.Supported = r.Committed > 0 && r.Committed < r.Sent
		}
	}
	return out
}

// AgreedAt returns the event after which every node is up and names the same
// owner through the end of the run, or 0.
func (t *Trace) AgreedAt() int {
	up, owner := make([]bool, t.Recipe.Nodes+1), make([]string, t.Recipe.Nodes+1)
	since := 0
	for _, e := range t.Events {
		if e.View == nil || e.Node < 1 || e.Node >= len(up) {
			continue
		}
		up[e.Node], owner[e.Node] = e.View.Up, e.View.Owner
		same := true
		for n := 1; n < len(up); n++ {
			same = same && up[n] && owner[n] != "" && owner[n] == owner[1]
		}
		if !same {
			since = 0
		} else if since == 0 {
			since = e.Seq
		}
	}
	return since
}

// Sound reports whether the stored digest matches the content.
func (t *Trace) Sound() bool {
	if t.Schema == TraceSchema1 {
		return t.Identity == "" && t.Digest == t.digest()
	}
	return t.Schema == TraceSchema && t.Identity == t.identity() && t.Digest == t.digest()
}

// identity binds the event digest to the execution context without changing
// historical replay fingerprints. It is a consistency check, not a signature.
func (t *Trace) identity() string {
	b, _ := json.Marshal([]string{t.Schema, t.Engine, t.Policy, t.Digest})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
