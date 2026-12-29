package raft

import (
	"encoding/json"
	"reflect"
	"testing"
)

const seat = "show-01/A17"

func reserve(buyer, req string) *Command {
	return &Command{Kind: "reserve", Resource: seat, Buyer: buyer, Request: req}
}

func log(terms ...int) []Entry {
	var l []Entry
	for i, t := range terms {
		l = append(l, Entry{Index: i + 1, Term: t, Cmd: Command{Kind: "noop"}})
	}
	return l
}

func node(id int, d Durable) State { return New(id, 3, 1, d) }

func kinds(es []Effect) (out []string) {
	for _, e := range es {
		out = append(out, e.Kind)
	}
	return
}

func find(t *testing.T, es []Effect, kind string) Effect {
	t.Helper()
	for _, e := range es {
		if e.Kind == kind {
			return e
		}
	}
	t.Fatalf("no %s effect in %v", kind, kinds(es))
	return Effect{}
}

func has(es []Effect, kind string) bool {
	for _, e := range es {
		if e.Kind == kind {
			return true
		}
	}
	return false
}

func recv(s State, m Message) (State, []Effect) {
	m.To = s.ID
	return Step(s, Input{Kind: "message", Msg: &m})
}

// elect makes node 1 leader of its next term with a vote from node 2.
func elect(t *testing.T, d Durable) State {
	t.Helper()
	s, _ := Step(node(1, d), Input{Kind: "campaign"})
	s, _ = recv(s, Message{Type: "vote-reply", From: 2, Term: s.Term, OK: true})
	if s.Role != Leader {
		t.Fatalf("role %s after majority", s.Role)
	}
	return s
}

func TestVoteOncePerTerm(t *testing.T) {
	s, es := recv(node(3, Durable{}), Message{Type: "vote", From: 1, Term: 1})
	if !find(t, es, "send").Msg.OK {
		t.Fatal("first vote refused")
	}
	if k := kinds(es); k[0] != "persist" {
		t.Fatalf("vote sent before it was stored: %v", k)
	}
	_, es = recv(s, Message{Type: "vote", From: 2, Term: 1})
	if find(t, es, "send").Msg.OK {
		t.Fatal("second candidate got a vote in the same term")
	}
	_, es = recv(s, Message{Type: "vote", From: 1, Term: 1})
	if !find(t, es, "send").Msg.OK {
		t.Fatal("repeat request from the chosen candidate refused")
	}
	// The vote survives a restart.
	_, es = recv(node(3, s.Durable), Message{Type: "vote", From: 2, Term: 1})
	if find(t, es, "send").Msg.OK {
		t.Fatal("restart forgot the vote")
	}
}

func TestVoteFreshness(t *testing.T) {
	voter := node(3, Durable{Term: 3, Log: log(1, 1, 3)})
	for _, c := range []struct {
		index, term int
		ok          bool
	}{{9, 2, false}, {2, 3, false}, {3, 3, true}, {1, 4, true}} {
		_, es := recv(voter, Message{Type: "vote", From: 1, Term: 5, LastIndex: c.index, LastTerm: c.term})
		if got := find(t, es, "send").Msg.OK; got != c.ok {
			t.Errorf("last (%d,%d): granted %v", c.index, c.term, got)
		}
	}
}

func TestDuplicateVotesAreNotAMajority(t *testing.T) {
	s, _ := Step(New(1, 5, 1, Durable{}), Input{Kind: "campaign"})
	for i := 0; i < 5; i++ {
		s, _ = recv(s, Message{Type: "vote-reply", From: 2, Term: 1, OK: true})
	}
	if s.Role == Leader {
		t.Fatal("one voter counted five times")
	}
	s, _ = recv(s, Message{Type: "vote-reply", From: 3, Term: 1, OK: true})
	if s.Role != Leader {
		t.Fatal("three of five did not elect")
	}
}

func TestOldTermRepliesIgnored(t *testing.T) {
	s, _ := Step(node(1, Durable{Term: 4}), Input{Kind: "campaign"})
	s, _ = recv(s, Message{Type: "vote-reply", From: 2, Term: 4, OK: true})
	if s.Role == Leader {
		t.Fatal("vote from an older term counted")
	}
	l := elect(t, Durable{})
	after, _ := recv(l, Message{Type: "append-reply", From: 2, Term: l.Term - 1, OK: true, Match: 1})
	if after.Commit != 0 {
		t.Fatal("old-term acknowledgment committed an entry")
	}
}

func TestHigherTermStepsDown(t *testing.T) {
	l := elect(t, Durable{})
	s, es := recv(l, Message{Type: "append-reply", From: 2, Term: 9})
	if s.Role != Follower || s.Term != 9 || s.Vote != 0 || !has(es, "persist") {
		t.Fatalf("%s term %d vote %d", s.Role, s.Term, s.Vote)
	}
}

func TestLeaderWritesNoopAndCommitsWithMajority(t *testing.T) {
	l := elect(t, Durable{})
	if len(l.Log) != 1 || l.Log[0].Cmd.Kind != "noop" {
		t.Fatalf("log %+v", l.Log)
	}
	l, es := recv(l, Message{Type: "append-reply", From: 3, Term: 1, OK: true, Match: 1})
	if q := find(t, es, "commit").Quorum; l.Commit != 1 || !reflect.DeepEqual(q, []int{1, 3}) {
		t.Fatalf("commit %d quorum %v", l.Commit, q)
	}
}

// Raft paper, figure 8: a majority holding an old-term entry does not commit it.
func TestOldTermEntryCommitsOnlyThroughCurrentTerm(t *testing.T) {
	l := elect(t, Durable{Term: 2, Log: log(1, 2)}) // term 3, noop at index 3
	l, _ = recv(l, Message{Type: "append-reply", From: 2, Term: 3, OK: true, Match: 2})
	if l.Commit != 0 {
		t.Fatalf("committed index %d by counting old-term copies", l.Commit)
	}
	l, _ = recv(l, Message{Type: "append-reply", From: 2, Term: 3, OK: true, Match: 3})
	if l.Commit != 3 {
		t.Fatalf("commit %d", l.Commit)
	}
}

func TestAppendConsistencyCheck(t *testing.T) {
	f := node(2, Durable{Term: 2, Log: log(1, 1, 2)})
	// A heartbeat also checks the previous position.
	_, es := recv(f, Message{Type: "append", From: 1, Term: 3, PrevIndex: 3, PrevTerm: 3, Commit: 3})
	if m := find(t, es, "send").Msg; m.OK || m.Hint != 3 {
		t.Fatalf("mismatched heartbeat: ok %v hint %d", m.OK, m.Hint)
	}
	_, es = recv(f, Message{Type: "append", From: 1, Term: 3, PrevIndex: 7, PrevTerm: 3})
	if m := find(t, es, "send").Msg; m.OK || m.Hint != 4 {
		t.Fatalf("gap: ok %v hint %d", m.OK, m.Hint)
	}
	// A stale leader is told the current term.
	_, es = recv(f, Message{Type: "append", From: 1, Term: 1})
	if m := find(t, es, "send").Msg; m.OK || m.Term != 2 {
		t.Fatalf("stale leader: %+v", m)
	}
}

func TestConflictingSuffixIsReplaced(t *testing.T) {
	f := node(1, Durable{Term: 1, Log: append(log(1), Entry{2, 1, *reserve("asha", "ra")})})
	good := []Entry{{2, 2, Command{Kind: "noop"}}, {3, 2, *reserve("kabir", "rk")}}
	f, es := recv(f, Message{Type: "append", From: 2, Term: 2, PrevIndex: 1, PrevTerm: 1, Entries: good, Commit: 2})
	p := find(t, es, "persist").Persist
	if p.Truncate != 2 || len(p.Append) != 2 || f.Log[1].Term != 2 || f.Commit != 2 {
		t.Fatalf("persist %+v commit %d", p, f.Commit)
	}
	// A delayed shorter append must not cut the log.
	g, es := recv(f, Message{Type: "append", From: 2, Term: 2, PrevIndex: 1, PrevTerm: 1, Entries: good[:1]})
	if len(g.Log) != 3 || has(es, "persist") {
		t.Fatalf("late append truncated to %d", len(g.Log))
	}
	if f.Commit > g.Commit {
		t.Fatal("commit moved backwards")
	}
}

func TestFollowerCommitIsBoundedByTheVerifiedPrefix(t *testing.T) {
	// Entries 2 and 3 are leftovers the leader has not checked yet.
	f := node(2, Durable{Term: 1, Log: log(1, 1, 1)})
	f, _ = recv(f, Message{Type: "append", From: 1, Term: 2, PrevIndex: 1, PrevTerm: 1, Commit: 3})
	if f.Commit != 1 {
		t.Fatalf("commit %d covers unverified entries", f.Commit)
	}
}

func TestDelayedRejectionKeepsMatch(t *testing.T) {
	l := elect(t, Durable{Term: 1, Log: log(1, 1, 1)})
	l, _ = recv(l, Message{Type: "append-reply", From: 2, Term: 2, OK: true, Match: 4})
	after, es := recv(l, Message{Type: "append-reply", From: 2, Term: 2, PrevIndex: 3, Hint: 1})
	if after.Match[2] != 4 || after.Next[2] != 5 || has(es, "send") {
		t.Fatalf("match %d next %d", after.Match[2], after.Next[2])
	}
	// A fresh rejection does back up, and never below the match.
	l, es = recv(l, Message{Type: "append-reply", From: 3, Term: 2, PrevIndex: 3, Hint: 2})
	if l.Next[3] != 2 || find(t, es, "send").Msg.PrevIndex != 1 {
		t.Fatalf("next %d", l.Next[3])
	}
}

func commitAll(t *testing.T, l State) (State, []Outcome) {
	t.Helper()
	l, es := recv(l, Message{Type: "append-reply", From: 2, Term: l.Term, OK: true, Match: l.last()})
	var out []Outcome
	for _, e := range es {
		if e.Kind == "apply" {
			var done []Effect
			l, done = Step(l, Input{Kind: "apply", Index: e.Index})
			out = append(out, *find(t, done, "applied").Outcome)
		}
	}
	return l, out
}

func TestReservationOutcomes(t *testing.T) {
	l := elect(t, Durable{})
	cmds := []*Command{{Kind: "read", Resource: seat, Request: "q1"}, reserve("asha", "ra"), reserve("kabir", "rk"),
		reserve("asha", "ra"), reserve("kabir", "ra"), {Kind: "read", Resource: seat, Request: "q2"}}
	for _, c := range cmds {
		var es []Effect
		l, es = Step(l, Input{Kind: "propose", Cmd: c})
		if has(es, "applied") {
			t.Fatal("applied before commit")
		}
		find(t, es, "proposed")
	}
	_, out := commitAll(t, l)
	var got []string
	for _, o := range out {
		got = append(got, o.Result)
	}
	want := []string{"", "free", "confirmed", "occupied", "confirmed", "conflict", "owned"}
	if !reflect.DeepEqual(got, want) || out[2] != out[4] {
		t.Fatalf("got %q", got)
	}
}

func TestRetrySurvivesLeaderReplacement(t *testing.T) {
	l, _ := Step(elect(t, Durable{}), Input{Kind: "propose", Cmd: reserve("asha", "ra")})
	l, first := commitAll(t, l)
	l2 := elect(t, l.Durable) // same log, new leader, empty memory
	l2, _ = Step(l2, Input{Kind: "propose", Cmd: reserve("asha", "ra")})
	_, again := commitAll(t, l2)
	if first[1] != again[len(again)-1] {
		t.Fatalf("%+v then %+v", first, again)
	}
}

func TestProposeOnFollowerRedirects(t *testing.T) {
	f, _ := recv(node(2, Durable{}), Message{Type: "append", From: 3, Term: 1})
	s, es := Step(f, Input{Kind: "propose", Cmd: reserve("asha", "ra")})
	if find(t, es, "not-leader").Leader != 3 || len(s.Log) != 0 {
		t.Fatal("follower accepted a proposal")
	}
}

func TestStaleTimerIsIgnored(t *testing.T) {
	s, es := Step(node(1, Durable{}), Input{Kind: "boot"})
	old := find(t, es, "timer").Timer
	s, _ = recv(s, Message{Type: "append", From: 2, Term: 1})
	s, _ = Step(s, Input{Kind: "timer", Timer: old})
	if s.Role != Follower || s.Term != 1 {
		t.Fatal("a superseded timer started an election")
	}
	s, _ = Step(s, Input{Kind: "timer", Timer: s.Timer})
	if s.Role != Candidate || s.Term != 2 {
		t.Fatal("the live timer did not start an election")
	}
}

func snapAt(index, term int, owner string) *Snapshot {
	return &Snapshot{Index: index, Term: term, Machine: Machine{Seats: map[string]string{seat: owner}, Done: map[string]Saved{"rk": {seat, "kabir", Outcome{Result: "confirmed", Owner: owner}}}}}
}

func TestSnapshotInstall(t *testing.T) {
	f := node(1, Durable{Term: 1, Log: log(1, 1, 1)})
	f, es := recv(f, Message{Type: "append", From: 2, Term: 2, PrevIndex: 2, PrevTerm: 1, Commit: 2})
	queued := find(t, es, "apply").Index
	f, es = recv(f, Message{Type: "snapshot", From: 2, Term: 2, Snap: snapAt(5, 2, "kabir")})
	if f.Applied != 5 || f.Commit != 5 || len(f.Log) != 0 || f.Machine.Seats[seat] != "kabir" {
		t.Fatalf("applied %d log %v", f.Applied, f.Log)
	}
	if find(t, es, "persist").Persist.Snap.Index != 5 {
		t.Fatal("snapshot not persisted")
	}
	// The callback queued before the install arrives late.
	g, es := Step(f, Input{Kind: "apply", Index: queued})
	if g.Applied != 5 || !has(es, "ignored") {
		t.Fatal("a stale apply ran after the snapshot")
	}
	// An older snapshot changes nothing.
	g, _ = recv(f, Message{Type: "snapshot", From: 2, Term: 2, Snap: snapAt(3, 1, "asha")})
	if g.Snap.Index != 5 || g.Machine.Seats[seat] != "kabir" {
		t.Fatal("older snapshot installed")
	}
	// Dedup state travels with the snapshot.
	if g.Machine.apply(*reserve("kabir", "rk")).Result != "confirmed" {
		t.Fatal("snapshot lost the saved reply")
	}
}

func TestSnapshotKeepsOnlyAMatchingSuffix(t *testing.T) {
	f := node(1, Durable{Term: 2, Log: log(1, 1, 2)})
	keep, _ := recv(f, Message{Type: "snapshot", From: 2, Term: 2, Snap: snapAt(2, 1, "kabir")})
	if len(keep.Log) != 1 || keep.Log[0].Index != 3 {
		t.Fatalf("matching suffix dropped: %+v", keep.Log)
	}
	drop, _ := recv(f, Message{Type: "snapshot", From: 2, Term: 3, Snap: snapAt(2, 2, "kabir")})
	if len(drop.Log) != 0 {
		t.Fatalf("conflicting suffix kept: %+v", drop.Log)
	}
}

func TestCompactionAndCatchUp(t *testing.T) {
	l, _ := Step(elect(t, Durable{}), Input{Kind: "propose", Cmd: reserve("asha", "ra")})
	l, _ = commitAll(t, l)
	l, es := Step(l, Input{Kind: "compact"})
	if l.Snap.Index != 2 || len(l.Log) != 0 || find(t, es, "persist").Persist.Snap == nil {
		t.Fatalf("snap %d log %d", l.Snap.Index, len(l.Log))
	}
	// Node 3 is empty. The entries it needs are gone, so it must get the snapshot.
	l, es = recv(l, Message{Type: "append-reply", From: 3, Term: 1, PrevIndex: 1, Hint: 1})
	m := find(t, es, "send").Msg
	if m.Type != "snapshot" {
		t.Fatalf("sent %s", m.Type)
	}
	f, es := recv(node(3, Durable{}), *m)
	l, _ = recv(l, *find(t, es, "send").Msg)
	if f.Machine.Seats[seat] != "asha" || l.Match[3] != 2 {
		t.Fatalf("owner %q match %d", f.Machine.Seats[seat], l.Match[3])
	}
	// Overlapping appends below the snapshot are tolerated.
	f, _ = recv(f, Message{Type: "append", From: 1, Term: 1, PrevIndex: 0, Entries: append(log(1), Entry{2, 1, *reserve("asha", "ra")}, Entry{3, 1, Command{Kind: "noop"}}), Commit: 3})
	if f.last() != 3 || f.Commit != 3 || len(f.Log) != 1 {
		t.Fatalf("last %d commit %d log %d", f.last(), f.Commit, len(f.Log))
	}
}

func TestStepIsPure(t *testing.T) {
	l, _ := Step(elect(t, Durable{}), Input{Kind: "propose", Cmd: reserve("asha", "ra")})
	dump := func(s State) string { b, _ := json.Marshal(s); return string(b) }
	before := dump(l)
	m := Message{Type: "append-reply", From: 2, Term: 1, OK: true, Match: 2}
	a, _ := recv(l, m)
	b, _ := recv(l, m)
	Step(a, Input{Kind: "apply", Index: 1})
	Step(l, Input{Kind: "propose", Cmd: reserve("kabir", "rk")})
	Step(l, Input{Kind: "propose", Cmd: reserve("mira", "rm")})
	recv(l, Message{Type: "append", From: 2, Term: 5, Entries: log(5)})
	if dump(l) != before {
		t.Fatal("Step changed its argument")
	}
	if dump(a) != dump(b) {
		t.Fatal("same state and input, different result")
	}
}

func TestDurableReplayMatchesPersistEffects(t *testing.T) {
	// Rebuilding from persist effects alone must give the node's durable state.
	var d Durable
	s := node(2, Durable{})
	msgs := []Message{
		{Type: "append", From: 1, Term: 1, Entries: log(1, 1, 1), Commit: 1},
		{Type: "append", From: 3, Term: 2, PrevIndex: 1, PrevTerm: 1, Entries: []Entry{{2, 2, Command{Kind: "noop"}}}, Commit: 2},
		{Type: "vote", From: 1, Term: 4, LastIndex: 9, LastTerm: 3},
		{Type: "snapshot", From: 1, Term: 4, Snap: snapAt(6, 4, "kabir")},
		{Type: "append", From: 1, Term: 4, PrevIndex: 6, PrevTerm: 4, Entries: []Entry{{7, 4, *reserve("a", "b")}}},
	}
	for _, m := range msgs {
		var es []Effect
		s, es = recv(s, m)
		for _, e := range es {
			if e.Kind == "persist" {
				d = d.With(*e.Persist)
			}
		}
	}
	a, _ := json.Marshal(d)
	b, _ := json.Marshal(s.Durable)
	if string(a) != string(b) {
		t.Fatalf("rebuilt %s\nwant    %s", a, b)
	}
}
