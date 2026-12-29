package raft

import (
	"fmt"
	"sort"
)

// New rebuilds a node from durable state. Nothing after the snapshot counts as
// committed until a leader says so. seed must differ per node and incarnation.
func New(id, size int, seed uint64, d Durable) State {
	return State{Durable: d, ID: id, Size: size, Role: Follower, Rand: seed,
		Commit: d.Snap.Index, Applied: d.Snap.Index, Scheduled: d.Snap.Index, Machine: d.Snap.Machine.clone(),
		Votes: make([]bool, size+1), Next: make([]int, size+1), Match: make([]int, size+1)}
}

// Step applies one input. It leaves s untouched. Slices and maps reachable from
// a State are never modified in place, only replaced.
func Step(s State, in Input) (State, []Effect) {
	old := s.Durable
	s.Votes = append([]bool(nil), s.Votes...)
	s.Next = append([]int(nil), s.Next...)
	s.Match = append([]int(nil), s.Match...)
	n := &stepper{State: s}
	n.run(in)
	if p := diff(old, n.Durable); p != nil {
		n.out = append([]Effect{{Kind: "persist", Persist: p}}, n.out...)
	}
	return n.State, n.out
}

type stepper struct {
	State
	out []Effect
}

func (n *stepper) emit(e Effect) { n.out = append(n.out, e) }

func (n *stepper) run(in Input) {
	switch in.Kind {
	case "boot":
		n.setTimer()
	case "timer":
		switch {
		case in.Timer != n.Timer:
			n.emit(Effect{Kind: "ignored", Reason: "stale timer"})
		case n.Role == Leader:
			n.broadcast()
			n.setTimer()
		default:
			n.campaign()
		}
	case "campaign":
		if n.Role != Leader {
			n.campaign()
		}
	case "propose":
		if n.Role != Leader {
			n.emit(Effect{Kind: "not-leader", Leader: n.Leader})
			return
		}
		n.propose(*in.Cmd)
	case "apply":
		n.apply(in.Index)
	case "compact":
		if n.Applied > n.Snap.Index {
			t, _ := n.termAt(n.Applied)
			rest := n.after(n.Applied)
			n.Snap = Snapshot{Index: n.Applied, Term: t, Machine: n.Machine}
			n.Log = rest
		}
	case "message":
		n.receive(*in.Msg)
	default:
		panic("raft: unknown input " + in.Kind)
	}
}

func (n *stepper) receive(m Message) {
	if m.Term > n.Term {
		n.follow(m.Term, 0)
	}
	switch m.Type {
	case "vote":
		lastTerm, _ := n.termAt(n.last())
		fresh := m.LastTerm > lastTerm || m.LastTerm == lastTerm && m.LastIndex >= n.last()
		ok := m.Term == n.Term && (n.Vote == 0 || n.Vote == m.From) && fresh
		if ok {
			n.Vote = m.From
			n.setTimer()
		}
		n.send(Message{Type: "vote-reply", To: m.From, OK: ok})
	case "vote-reply":
		if n.Role != Candidate || m.Term != n.Term || !m.OK {
			return
		}
		n.Votes[m.From] = true
		if len(n.voters()) > n.Size/2 {
			n.lead()
		}
	case "append":
		if m.Term < n.Term {
			n.send(Message{Type: "append-reply", To: m.From, PrevIndex: m.PrevIndex})
			return
		}
		n.follow(m.Term, m.From)
		n.receiveAppend(m)
	case "append-reply":
		if n.Role != Leader || m.Term != n.Term {
			return
		}
		if !m.OK {
			if m.PrevIndex > n.Match[m.From] { // otherwise a delayed rejection, already overtaken
				n.Next[m.From] = max(n.Match[m.From]+1, min(m.PrevIndex, m.Hint))
				n.sendAppend(m.From)
			}
			return
		}
		n.Match[m.From] = max(n.Match[m.From], m.Match)
		n.Next[m.From] = max(n.Next[m.From], n.Match[m.From]+1)
		n.advance()
		if n.Match[m.From] < n.last() {
			n.sendAppend(m.From)
		}
	case "snapshot":
		if m.Term < n.Term {
			n.send(Message{Type: "append-reply", To: m.From, PrevIndex: m.Snap.Index})
			return
		}
		n.follow(m.Term, m.From)
		if m.Snap.Index > n.Commit {
			n.install(*m.Snap)
		}
		// Everything up to the snapshot is committed here either way.
		n.send(Message{Type: "append-reply", To: m.From, OK: true, Match: m.Snap.Index})
	default:
		panic("raft: unknown message " + m.Type)
	}
}

func (n *stepper) receiveAppend(m Message) {
	prev, prevTerm, entries := m.PrevIndex, m.PrevTerm, m.Entries
	match := prev + len(entries)
	if prev < n.Snap.Index {
		// The overlap is inside the snapshot, so it is committed and equal.
		skip := min(n.Snap.Index-prev, len(entries))
		prev, prevTerm, entries = n.Snap.Index, n.Snap.Term, entries[skip:]
	}
	if t, ok := n.termAt(prev); !ok || t != prevTerm {
		hint := n.last() + 1
		if ok {
			for hint = prev; hint-1 > n.Snap.Index; hint-- {
				if u, _ := n.termAt(hint - 1); u != t {
					break
				}
			}
		}
		n.send(Message{Type: "append-reply", To: m.From, PrevIndex: m.PrevIndex, Hint: hint})
		return
	}
	for i, e := range entries {
		if t, ok := n.termAt(e.Index); ok && t == e.Term {
			continue
		}
		if e.Index <= n.Commit {
			panic(fmt.Sprintf("raft: node %d asked to replace committed entry %d", n.ID, e.Index))
		}
		keep := e.Index - n.Snap.Index - 1
		n.Log = append(n.Log[:keep:keep], entries[i:]...)
		break
	}
	n.commitTo(min(m.Commit, match), nil)
	n.send(Message{Type: "append-reply", To: m.From, OK: true, PrevIndex: m.PrevIndex, Match: match})
}

func (n *stepper) install(sn Snapshot) {
	rest := []Entry(nil)
	if t, ok := n.termAt(sn.Index); ok && t == sn.Term {
		rest = n.after(sn.Index)
	}
	n.Snap, n.Log, n.Machine = sn, rest, sn.Machine
	n.Commit, n.Applied, n.Scheduled = sn.Index, sn.Index, sn.Index
	n.emit(Effect{Kind: "restored", Index: sn.Index})
}

func (n *stepper) follow(term, leader int) {
	if term > n.Term {
		n.Term, n.Vote, n.Leader = term, 0, 0
	}
	if n.Role != Follower {
		n.Role = Follower
		n.emit(Effect{Kind: "role"})
		n.setTimer()
	}
	if leader != 0 {
		n.Leader = leader
		n.setTimer()
	}
}

func (n *stepper) campaign() {
	n.Term++
	n.Vote, n.Role, n.Leader = n.ID, Candidate, 0
	n.Votes = make([]bool, n.Size+1)
	n.Votes[n.ID] = true
	n.emit(Effect{Kind: "role"})
	n.setTimer()
	t, _ := n.termAt(n.last())
	for p := 1; p <= n.Size; p++ {
		if p != n.ID {
			n.send(Message{Type: "vote", To: p, LastIndex: n.last(), LastTerm: t})
		}
	}
}

func (n *stepper) lead() {
	n.Role, n.Leader = Leader, n.ID
	for p := range n.Next {
		n.Next[p], n.Match[p] = n.last()+1, 0
	}
	n.emit(Effect{Kind: "role", Quorum: n.voters()})
	n.setTimer()
	n.propose(Command{Kind: "noop"}) // paper section 8: a new leader learns what is committed
}

func (n *stepper) voters() []int {
	var v []int
	for p, ok := range n.Votes {
		if ok {
			v = append(v, p)
		}
	}
	return v
}

func (n *stepper) propose(c Command) {
	e := Entry{Index: n.last() + 1, Term: n.Term, Cmd: c}
	n.Log = append(n.Log[:len(n.Log):len(n.Log)], e)
	n.Match[n.ID] = e.Index
	n.emit(Effect{Kind: "proposed", Index: e.Index, Entry: &e})
	n.broadcast()
}

func (n *stepper) broadcast() {
	for p := 1; p <= n.Size; p++ {
		if p != n.ID {
			n.sendAppend(p)
		}
	}
}

func (n *stepper) sendAppend(to int) {
	prev := n.Next[to] - 1
	t, ok := n.termAt(prev)
	if !ok { // already compacted
		sn := n.Snap
		n.send(Message{Type: "snapshot", To: to, Snap: &sn})
		return
	}
	n.send(Message{Type: "append", To: to, PrevIndex: prev, PrevTerm: t, Entries: n.after(prev), Commit: n.Commit})
}

// advance commits an index stored by a majority, only when its entry is from
// the current term (paper section 5.4.2).
func (n *stepper) advance() {
	stored := append([]int(nil), n.Match[1:]...)
	sort.Sort(sort.Reverse(sort.IntSlice(stored)))
	i := stored[n.Size/2]
	if t, _ := n.termAt(i); i <= n.Commit || t != n.Term {
		return
	}
	var quorum []int
	for p := 1; p <= n.Size; p++ {
		if n.Match[p] >= i {
			quorum = append(quorum, p)
		}
	}
	n.commitTo(i, quorum)
}

func (n *stepper) commitTo(i int, quorum []int) {
	if i <= n.Commit {
		return
	}
	n.Commit = i
	n.emit(Effect{Kind: "commit", Index: i, Quorum: quorum})
	for n.Scheduled < i {
		n.Scheduled++
		n.emit(Effect{Kind: "apply", Index: n.Scheduled})
	}
}

func (n *stepper) apply(i int) {
	if i != n.Applied+1 || i > n.Commit {
		n.emit(Effect{Kind: "ignored", Index: i, Reason: "stale apply"})
		return
	}
	e := n.Log[i-n.Snap.Index-1]
	n.Machine = n.Machine.clone()
	out := n.Machine.apply(e.Cmd)
	n.Applied = i
	n.emit(Effect{Kind: "applied", Index: i, Entry: &e, Outcome: &out})
}

func (n *stepper) send(m Message) {
	m.From, m.Term = n.ID, n.Term
	n.emit(Effect{Kind: "send", Msg: &m})
}

// setTimer replaces the single live timer. Older generations are ignored.
func (n *stepper) setTimer() {
	n.Timer++
	delay := Heartbeat
	if n.Role != Leader {
		var r uint64
		n.Rand, r = Draw(n.Rand)
		delay = ElectionMin + int(r%(ElectionMax-ElectionMin))
	}
	n.emit(Effect{Kind: "timer", Timer: n.Timer, Delay: delay})
}

// Draw is splitmix64: the next state and one value.
func Draw(s uint64) (uint64, uint64) {
	s += 0x9e3779b97f4a7c15
	z := s
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return s, z ^ (z >> 31)
}

func (s *State) last() int { return s.Snap.Index + len(s.Log) }

// Last returns the index and term of the newest log entry.
func (s *State) Last() (int, int) {
	t, _ := s.termAt(s.last())
	return s.last(), t
}

// termAt reports false for an index this node does not hold.
func (s *State) termAt(i int) (int, bool) {
	switch {
	case i == s.Snap.Index:
		return s.Snap.Term, true
	case i < s.Snap.Index || i > s.last():
		return 0, false
	}
	return s.Log[i-s.Snap.Index-1].Term, true
}

func (s *State) after(i int) []Entry {
	if i >= s.last() {
		return nil
	}
	rest := s.Log[i-s.Snap.Index:]
	return rest[:len(rest):len(rest)]
}

// diff returns the write that turns a into b, or nil.
func diff(a, b Durable) *Persist {
	p := &Persist{Term: b.Term, Vote: b.Vote}
	if a.Snap.Index != b.Snap.Index {
		sn := b.Snap
		p.Snap, p.Truncate, p.Append = &sn, sn.Index+1, b.Log
		return p
	}
	same := 0
	for same < len(a.Log) && same < len(b.Log) && a.Log[same].Term == b.Log[same].Term {
		same++
	}
	if same < len(a.Log) {
		p.Truncate = b.Snap.Index + same + 1
	}
	p.Append = b.Log[same:]
	if a.Term == b.Term && a.Vote == b.Vote && p.Truncate == 0 && len(p.Append) == 0 {
		return nil
	}
	return p
}

// With replays one write. The file log and the simulated disk both recover
// through it, so recovery has a single definition.
func (d Durable) With(p Persist) Durable {
	d.Term, d.Vote = p.Term, p.Vote
	if p.Snap != nil {
		d.Snap, d.Log = *p.Snap, nil
	} else if p.Truncate > 0 {
		keep := p.Truncate - d.Snap.Index - 1
		d.Log = d.Log[:keep:keep]
	}
	if len(p.Append) > 0 {
		d.Log = append(d.Log[:len(d.Log):len(d.Log)], p.Append...)
	}
	return d
}
