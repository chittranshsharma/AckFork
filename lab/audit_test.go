package lab_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"ackfork/lab"
	"ackfork/teaching"
)

// Defects that an independent review of version 2 found. Each test failed first.

func open(t *testing.T, r lab.Recipe, who lab.Responder) *lab.Timeline {
	t.Helper()
	l, err := lab.NewTimeline(context.Background(), r, who, 8)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func branch(t *testing.T, l *lab.Timeline, seq int, ch lab.Change) *lab.Trace {
	t.Helper()
	b, _, err := l.Branch(context.Background(), l.Cursor(seq, "after"), ch)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func find(t *testing.T, tr *lab.Trace, ok func(lab.Event) bool) int {
	t.Helper()
	i := slices.IndexFunc(tr.Events, ok)
	if i < 0 {
		t.Fatal("no such event")
	}
	return i + 1
}

// A reader of the JSON gets a list, also when it is empty.
func TestNoInputsIsAnEmptyList(t *testing.T) {
	l := open(t, scenario(t, "last-seat"), lab.Safe{})
	if b := branch(t, l, 3, lab.Change{Future: &[]lab.Action{}}); b.Recipe.Actions == nil {
		t.Error("a branch has no list of inputs")
	}
	if r, err := lab.Fork(l.Trace, 0, nil); err != nil || r.Actions == nil {
		t.Errorf("a fork has no list of inputs: %v", err)
	}
	if r, err := lab.DecodeRecipe([]byte(`{"schema":"ackfork.recipe/v1","name":"x","seed":1,"nodes":3,"resource":"s","horizon":100,"minDelay":1,"maxDelay":2,"flush":1,"apply":1,"retry":{"timeout":10,"backoff":1,"maxAttempts":1},"actions":null,"expect":{"deadline":0,"resolve":[]}}`)); err == nil && r.Actions == nil {
		t.Error("a decoded recipe has no list of inputs")
	}
}

func TestForkMayUseNewInputs(t *testing.T) {
	r, err := lab.Fork(open(t, scenario(t, "last-seat"), lab.Safe{}).Trace, 900, []lab.Action{{ID: "again", At: 1000, Kind: "reboot", Node: 2}})
	if err != nil || r.Schema != lab.RecipeSchema2 {
		t.Errorf("%s %v", r.Schema, err)
	}
}

// The next write is refused, whatever it holds.
func TestARefusedSnapshotIsNotStored(t *testing.T) {
	r := scenario(t, "no-fault")
	r.Schema = lab.RecipeSchema2
	r.Actions = append(slices.Clone(r.Actions), lab.Action{ID: "bad", At: 1000, Kind: "fail-disk", Node: 3}, lab.Action{ID: "pack", At: 1001, Kind: "compact", Node: 3})
	tr, err := lab.Run(r, teaching.LostWrite{})
	if err != nil {
		t.Fatal(err)
	}
	next := slices.IndexFunc(tr.Events, func(e lab.Event) bool {
		return e.At > 1000 && e.Node == 3 && (e.Kind == "persist" || e.Kind == "write-lost")
	})
	if next < 0 || tr.Events[next].Kind != "write-lost" {
		t.Error("the write after the failure went through")
	}
}

// After a refused write the file has a hole. Nothing that is added behind it counts.
func TestWritesAfterARefusedOneAreLostToo(t *testing.T) {
	r := scenario(t, "no-fault")
	r.Schema = lab.RecipeSchema2
	r.Actions = append(slices.Clone(r.Actions), lab.Action{ID: "bad", At: 1, Kind: "fail-disk", Node: 3})
	tr, err := lab.Run(r, teaching.LostWrite{})
	if err != nil {
		t.Fatal(err)
	}
	torn, lost := map[int]bool{}, 0
	for _, e := range tr.Events {
		switch {
		case e.Kind == "write-lost":
			torn[e.Node] = true
			lost++
		case e.Kind == "crash", e.Kind == "restart":
			torn[e.Node] = false
		case e.Kind == "persist" && torn[e.Node]:
			t.Errorf("event %d stores a write behind the hole on node %d", e.Seq, e.Node)
		}
	}
	if lost < 2 {
		t.Errorf("only %d writes were lost, so this shows nothing", lost)
	}
}

// A harmless change has no consequence, however many came before and wherever it stands.
func TestHarmlessChangesHaveNoConsequence(t *testing.T) {
	r := scenario(t, "no-fault")
	l := open(t, r, lab.Safe{})
	quiet := func(id string) lab.Change {
		return lab.Change{Do: []lab.Action{{ID: id, Kind: "drop-replies", Node: 3, Duration: 1}}}
	}
	one, two := branch(t, l, 40, quiet("one")), branch(t, l, 200, quiet("two"))
	both := branch(t, open(t, one.Recipe, lab.Safe{}), 200, quiet("two"))
	later := r
	later.Actions = append(slices.Clone(r.Actions), lab.Action{ID: "late", At: 700, Kind: "drop-replies", Node: 3, Duration: 1})
	forked, err := lab.Run(later, lab.Safe{})
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		a, b  *lab.Trace
		edits []string // inputs that only b has
		gone  []string // inputs that only a has
	}{
		"one":          {l.Trace, one, []string{"one"}, nil},
		"siblings":     {one, two, []string{"two"}, []string{"one"}},
		"nested":       {l.Trace, both, []string{"one", "two"}, nil},
		"later input":  {l.Trace, forked, []string{"late"}, nil},
		"input undone": {forked, l.Trace, nil, []string{"late"}},
	} {
		d := lab.Diverge(c.a, c.b)
		ids := func(tr *lab.Trace, seqs []int) (out []string) {
			for _, s := range seqs {
				out = append(out, tr.Events[s-1].Action)
			}
			return slices.Compact(out)
		}
		if d.A != 0 || d.B != 0 || len(d.Answers) > 0 || !slices.Equal(ids(c.b, d.Edits), c.edits) || !slices.Equal(ids(c.a, d.Gone), c.gone) {
			t.Errorf("%s: %+v, by hand %v and %v", name, d, ids(c.b, d.Edits), ids(c.a, d.Gone))
		}
	}
	// A change that matters still shows, and not as itself.
	hurt := branch(t, l, 40, lab.Change{Do: []lab.Action{{ID: "down", Kind: "crash", Node: 1}}})
	if d := lab.Diverge(l.Trace, hurt); d.A == 0 || d.B == 0 || hurt.Events[d.B-1].Action == "down" {
		t.Errorf("%+v", d)
	}
}

func TestAnswersBelongToOneBuyer(t *testing.T) {
	r := scenario(t, "no-fault")
	r.Expect = lab.Expect{Deadline: 1900, Resolve: []string{}}
	r.Retry.MaxAttempts = 1
	r.Actions = []lab.Action{{ID: "el", At: 10, Kind: "campaign", Node: 1},
		{ID: "a", At: 300, Kind: "request", Node: 1, Client: "asha", Op: "reserve", Buyer: "asha", Request: "req-1"},
		{ID: "b", At: 1400, Kind: "request", Node: 1, Client: "kabir", Op: "reserve", Buyer: "kabir", Request: "req-1"}}
	l := open(t, r, lab.Safe{})
	s := find(t, l.Trace, func(e lab.Event) bool { return e.Kind == "reply-sent" && e.Client == "asha" })
	d := lab.Diverge(l.Trace, branch(t, l, s, lab.Change{Edits: []lab.Edit{{Op: "lose", Item: "answer a#1 from A"}}}))
	if len(d.Answers) != 1 || d.Answers[0].Client != "asha" || d.Answers[0].A[0] != "confirmed" || d.Answers[0].B[0] == "confirmed" {
		t.Errorf("%+v", d.Answers)
	}
}

// Whoever holds a receipt keeps it, also if a later attempt times out.
func TestATimeoutDoesNotHideAReceipt(t *testing.T) {
	r := scenario(t, "no-fault")
	r.Schema = lab.RecipeSchema2
	r.Expect = lab.Expect{Deadline: 1900, Resolve: []string{"req-asha"}, Confirmed: 1}
	r.Retry = lab.Retry{Timeout: 100, Backoff: 5, MaxAttempts: 2}
	r.Actions = []lab.Action{{ID: "el", At: 10, Kind: "campaign", Node: 1},
		{ID: "a", At: 300, Kind: "request", Node: 1, Client: "asha", Op: "reserve", Buyer: "asha", Request: "req-asha"}}
	l := open(t, r, lab.Safe{})
	s := find(t, l.Trace, func(e lab.Event) bool { return e.Kind == "reply-sent" })
	b := branch(t, l, s, lab.Change{Edits: []lab.Edit{{Op: "hold", Item: "answer a#1 from A", Until: 410}}, Do: []lab.Action{{ID: "down-b", Kind: "crash", Node: 2}}})
	if d := lab.Diverge(l.Trace, b); len(d.Answers) != 0 {
		t.Errorf("%+v", d.Answers)
	}
}

// The commit can be recorded after the leader saw a later term. The rule is
// about the term it was committed in.
func TestLeaderCompletenessSurvivesALateCommit(t *testing.T) {
	broken := 0
	for seed := int64(1); seed <= 60; seed++ {
		r := lab.Recipe{Schema: lab.RecipeSchema2, Name: "late commit", Seed: seed, Nodes: 3, Resource: "s", Horizon: 1500, MinDelay: 1, MaxDelay: 1, Flush: 100, Apply: 1, Retry: lab.Retry{Timeout: 600, Backoff: 5, MaxAttempts: 1},
			Actions: []lab.Action{{ID: "el", At: 0, Kind: "campaign", Node: 1},
				{ID: "sp", At: 1000, Kind: "partition", Groups: [][]int{{1, 2}, {3}}}, {ID: "bad", At: 1000, Kind: "fail-disk", Node: 2},
				{ID: "c1", At: 1000, Kind: "request", Node: 1, Client: "x", Op: "reserve", Buyer: "x", Request: "x"},
				{ID: "c2", At: 1200, Kind: "request", Node: 1, Client: "y", Op: "reserve", Buyer: "y", Request: "y"},
				{ID: "ec", At: 1150, Kind: "campaign", Node: 3},
				{ID: "rb", At: 1210, Kind: "reboot", Node: 2},
				{ID: "he", At: 1220, Kind: "heal"}}}
		tr, err := lab.Run(r, teaching.LostWrite{})
		if err != nil {
			t.Fatal(err)
		}
		// From the events alone: a leader of a later term whose log lacks a committed entry.
		logs, snap, committed, lacks := map[int][]lab.Cell{}, map[int]int{}, map[int]int{}, false
		for _, e := range tr.Events {
			if e.View != nil {
				snap[e.Node] = e.View.Snap
				if e.View.Log != nil {
					logs[e.Node] = *e.View.Log
				}
			}
			if e.Kind == "commit" && len(e.Quorum) > 0 {
				committed[e.Index] = e.Term
			}
			if e.Kind == "role" && e.Note == "leader" {
				for i, term := range committed {
					lacks = lacks || term < e.Term && i > snap[e.Node] && !slices.ContainsFunc(logs[e.Node], func(c lab.Cell) bool { return c.Index == i && c.Term == term })
				}
			}
		}
		if !lacks {
			continue
		}
		broken++
		if !slices.ContainsFunc(tr.Violations, func(v lab.Violation) bool { return v.Invariant == "leader completeness" }) {
			t.Errorf("seed %d: a leader without a committed entry was not reported: %+v", seed, tr.Violations)
		}
	}
	if broken == 0 {
		t.Error("the schedule does not break the rule")
	}
}

// What a small recipe can make the store hold is bounded.
func TestStoreBoundsPendingWork(t *testing.T) {
	var st lab.Store
	for k := range 3 {
		r := lab.Recipe{Schema: lab.RecipeSchema2, Name: "m", Seed: int64(k), Nodes: 3, Resource: "s", Horizon: 20000, MinDelay: 1, MaxDelay: 1, Retry: lab.Retry{Timeout: 20000, Backoff: 0, MaxAttempts: 50},
			Actions: []lab.Action{{ID: "sp", Kind: "partition", Groups: [][]int{{1}, {2}, {3}}}}}
		for i := range 199 {
			x := fmt.Sprint("i", i)
			r.Actions = append(r.Actions, lab.Action{ID: x, At: 30, Kind: "request", Node: 1, Client: x, Op: "reserve", Buyer: x, Request: x})
		}
		l, _, err := st.Open(context.Background(), r, lab.Safe{})
		if err != nil {
			t.Fatal(err)
		}
		if l.Held() > lab.TimelineItems {
			t.Errorf("one run holds %d pending items", l.Held())
		}
		if st.Held() > lab.StoreItems {
			t.Errorf("the store holds %d pending items", st.Held())
		}
	}
}
