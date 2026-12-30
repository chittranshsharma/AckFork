package lab

import (
	"fmt"
	"reflect"
	"strings"

	"ackfork/raft"
)

// observer checks protocol invariants with a global view no node has. It keeps
// history across crashes.
type observer struct {
	leaders map[int]int // term to leader
	commits map[int]raft.Entry
	since   map[int]int          // the term whose leader committed each index
	done    map[int]raft.Entry   // first entry applied at an index, on any node
	applied []int                // per node, this incarnation
	states  map[int]raft.Machine // the machine after each index, by apply or by snapshot
	floor   int                  // covered by a snapshot this run was started from, so committed before it
}

func newObserver(n int) observer {
	return observer{leaders: map[int]int{}, commits: map[int]raft.Entry{}, since: map[int]int{}, done: map[int]raft.Entry{}, states: map[int]raft.Machine{}, applied: make([]int, n+1)}
}

func (o observer) clone() observer {
	o.leaders, o.commits, o.since, o.done = copyMap(o.leaders), copyMap(o.commits), copyMap(o.since), copyMap(o.done)
	o.states = copyMap(o.states)
	o.applied = append([]int(nil), o.applied...)
	return o
}

func (o *observer) fail(s *Sim, seq int, invariant, format string, a ...any) {
	for _, v := range s.t.Violations {
		if v.Invariant == invariant {
			return // the first instance is enough
		}
	}
	s.t.Violations = append(s.t.Violations, Violation{invariant, seq, fmt.Sprintf(format, a...)})
}

func (o *observer) restart(n, applied int) { o.applied[n] = applied }

func (o *observer) elected(s *Sim, n, seq int) {
	r := &s.hosts[n].raft
	if prev, ok := o.leaders[r.Term]; ok && prev != n {
		o.fail(s, seq, "election safety", "%s and %s both lead term %d", NodeName(prev), NodeName(n), r.Term)
	}
	o.leaders[r.Term] = n
	for i := o.floor + 1; i <= o.floor+len(o.commits); i++ {
		e, ok := o.commits[i]
		if !ok || i <= r.Snap.Index || o.since[i] >= r.Term { // the property is about later terms only
			continue
		}
		if k := i - r.Snap.Index - 1; k >= len(r.Log) || r.Log[k].Term != e.Term {
			o.fail(s, seq, "leader completeness", "%s leads term %d without committed entry %d", NodeName(n), r.Term, i)
			return
		}
	}
}

// logs compares a changed log with every other node's.
func (o *observer) logs(s *Sim, n int) {
	a := &s.hosts[n].raft
	for m := 1; m <= s.r.Nodes; m++ {
		b := &s.hosts[m].raft
		if m == n || !s.hosts[m].up {
			continue
		}
		low := max(a.Snap.Index, b.Snap.Index) + 1
		high := min(a.Snap.Index+len(a.Log), b.Snap.Index+len(b.Log))
		same := false
		for i := high; i >= low; i-- {
			x, y := a.Log[i-a.Snap.Index-1], b.Log[i-b.Snap.Index-1]
			same = same || x.Term == y.Term
			if same && x != y {
				o.fail(s, len(s.t.Events), "log matching", "%s and %s agree at a later entry but differ at %d", NodeName(n), NodeName(m), i)
			}
		}
	}
}

// state compares a replica's machine with the first one seen at the same index.
func (o *observer) state(s *Sim, n int) {
	r := &s.hosts[n].raft
	if old, ok := o.states[r.Applied]; !ok {
		o.states[r.Applied] = r.Machine
	} else if !reflect.DeepEqual(old, r.Machine) {
		o.fail(s, len(s.t.Events), "state machine safety", "%s holds a different state after entry %d", NodeName(n), r.Applied)
	}
}

func (o *observer) committed(s *Sim, n, index, seq int) {
	r := &s.hosts[n].raft
	// A leader counts only entries of its own term, so the newest one names the
	// term of the commit. The node itself may have seen a later term by now.
	term := r.Term
	if i := index - r.Snap.Index - 1; i >= 0 && i < len(r.Log) {
		term = r.Log[i].Term
	}
	for _, e := range r.Log {
		if e.Index > index {
			break
		}
		if old, ok := o.commits[e.Index]; ok && old != e {
			o.fail(s, seq, "commit stability", "entry %d was committed twice with different contents", e.Index)
		}
		if _, ok := o.since[e.Index]; !ok {
			o.since[e.Index] = term
		}
		o.commits[e.Index] = e
	}
	for i := index; i > 0 && i > r.Snap.Index; i-- {
		e := r.Log[i-r.Snap.Index-1]
		var on []string
		for m := 1; m <= s.r.Nodes; m++ {
			if s.stores(m, e.Index, e.Term) {
				on = append(on, NodeName(m))
			}
		}
		if len(on) <= s.r.Nodes/2 {
			o.fail(s, seq, "durable quorum", "entry %d committed while only on disk at %s", e.Index, strings.Join(on, ", "))
		}
	}
}

func (o *observer) apply(s *Sim, n int, e raft.Entry, seq int) {
	if e.Index != o.applied[n]+1 {
		o.fail(s, seq, "apply order", "%s applied %d after %d", NodeName(n), e.Index, o.applied[n])
	}
	o.applied[n] = e.Index
	if old, ok := o.done[e.Index]; ok && old != e {
		o.fail(s, seq, "state machine safety", "%s applied a different entry %d", NodeName(n), e.Index)
	} else if !ok {
		o.done[e.Index] = e
	}
	if c, ok := o.commits[e.Index]; ok && c != e || !ok && e.Index > o.floor {
		o.fail(s, seq, "applied before commit", "%s applied entry %d before any leader committed it", NodeName(n), e.Index)
	}
}
