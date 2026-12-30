package lab

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
)

// state writes down every field a simulation can reach, unexported ones
// included. A field added later is covered without anyone remembering it.
func state(s *Sim) string {
	x := *s
	x.ran, x.t.Recipe, x.r = 0, Recipe{}, Recipe{} // how a copy got here, and which file asked for it
	x.acts = nil
	x.q = append(queue(nil), s.q...)
	sort.Sort(x.q) // a heap may hold one content in several layouts
	var b strings.Builder
	dump(&b, reflect.ValueOf(x))
	return b.String()
}

func dump(b *strings.Builder, v reflect.Value) {
	switch v.Kind() {
	case reflect.Struct:
		for i := range v.NumField() {
			b.WriteString(v.Type().Field(i).Name + ":")
			dump(b, v.Field(i))
		}
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			b.WriteString("nil;")
			return
		}
		dump(b, v.Elem())
	case reflect.Slice, reflect.Array:
		fmt.Fprintf(b, "[%d ", v.Len())
		for i := range v.Len() {
			dump(b, v.Index(i))
		}
		b.WriteString("]")
	case reflect.Map:
		var rows []string
		for _, k := range v.MapKeys() {
			var r strings.Builder
			dump(&r, k)
			dump(&r, v.MapIndex(k))
			rows = append(rows, r.String())
		}
		sort.Strings(rows)
		fmt.Fprintf(b, "{%s}", strings.Join(rows, ","))
	case reflect.Func:
		fmt.Fprintf(b, "func %v;", v.IsNil())
	case reflect.String:
		fmt.Fprintf(b, "%q;", v.String())
	default:
		fmt.Fprintf(b, "%v;", v)
	}
}

func timeline(t testing.TB, r Recipe, max int) *Timeline {
	t.Helper()
	l, err := NewTimeline(context.Background(), r, Safe{}, max)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func locate(t testing.TB, l *Timeline, seq int, side string) Position {
	t.Helper()
	p, err := l.Locate(l.Cursor(seq, side))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// exact lists every cursor of a run that can be entered.
func exact(t testing.TB, l *Timeline) (out []Position) {
	for seq := 1; seq <= len(l.Trace.Events); seq++ {
		for _, side := range []string{"before", "after"} {
			if p := locate(t, l, seq, side); p.Exact {
				out = append(out, p)
			}
		}
	}
	return
}

// Every event is reachable from both sides, either itself or as part of the
// atomic step whose bounds the position names. No event is left out.
func TestEveryEventHasABoundary(t *testing.T) {
	for _, r := range Scenarios() {
		l := timeline(t, r, StorePoints)
		split := 0
		for seq := 1; seq <= len(l.Trace.Events); seq++ {
			b, a := locate(t, l, seq, "before"), locate(t, l, seq, "after")
			if b.First != a.First || b.Last != a.Last || seq < b.First || seq > b.Last || b.Reason == "" {
				t.Fatalf("%s event %d: %+v and %+v", r.Name, seq, b, a)
			}
			if b.Exact != (seq == b.First && b.Kind != "boot" && b.Kind != "close") && b.Kind != "close" || a.Exact != (seq == a.Last && a.Kind != "close") {
				t.Errorf("%s event %d of %d to %d: before %v after %v", r.Name, seq, a.First, a.Last, b.Exact, a.Exact)
			}
			if l.Trace.Events[a.First-1].At != l.Trace.Events[a.Last-1].At {
				t.Errorf("%s: one step spans two ticks", r.Name)
			}
			if a.Exact && a.Last < len(l.Trace.Events) && l.Trace.Events[a.Last].At == a.Cursor.At {
				split++
			}
		}
		if split < 50 {
			t.Errorf("%s: only %d exact points have more of the same tick after them", r.Name, split)
		}
	}
}

// Restoring any point and going on must equal a run from tick zero, in the full
// state at the point and in every event after it.
func TestRestoreEqualsReplayAtEveryBoundary(t *testing.T) {
	names := []string{"last-seat", "crash-before-reply", "snapshot-catch-up"}
	var wg sync.WaitGroup
	for _, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, _ := Scenario(name)
			l := timeline(t, r, 16)
			fresh, _ := NewSim(r, Safe{}, Options{}) // walks forward once, never restored
			n := 0
			for _, p := range exact(t, l) {
				for fresh.units < p.unit {
					fresh.Step()
				}
				s, _, err := l.enter(p)
				if err != nil {
					t.Error(err)
					return
				}
				if n++; state(s) != state(fresh) {
					t.Errorf("%s event %d %s: restored state differs", name, p.Cursor.Seq, p.Cursor.Side)
					return
				}
				if n%5 == 0 || testing.Short() && n%50 == 0 {
					if got, err := s.Finish(); err != nil || got.Digest != l.Trace.Digest {
						t.Errorf("%s event %d %s: the rest of the run differs", name, p.Cursor.Seq, p.Cursor.Side)
						return
					}
				}
			}
			t.Logf("%s: %d points", name, n)
		}()
	}
	wg.Wait()
}

// anyChange draws legal edits and immediate inputs for a point.
func anyChange(r *rand.Rand, l *Timeline, p Position, id string) Change {
	items, _, err := l.PendingAt(p)
	if err != nil {
		panic(err)
	}
	var c Change
	seen := map[string]bool{}
	for _, x := range items { // calls and answers are rare, so take them first
		if x.Kind == "call" || x.Kind == "answer" {
			items = append(items, x, x, x, x)
		}
	}
	for range r.Intn(4) {
		x := items[r.Intn(max(1, len(items)))]
		if len(x.Allowed) == 0 || seen[x.ID] {
			continue
		}
		seen[x.ID] = true
		e := Edit{Op: x.Allowed[r.Intn(len(x.Allowed))], Item: x.ID}
		if e.Op == "hold" {
			if e.Until = p.Cursor.At + 1 + r.Intn(300); e.Until > l.Trace.Recipe.Horizon {
				continue
			}
		}
		c.Edits = append(c.Edits, e)
	}
	for i := range r.Intn(3) {
		c.Do = append(c.Do, anyAction(r, fmt.Sprintf("%s-do%d", id, i), allKinds[r.Intn(len(allKinds))], p.Cursor.At, l.Trace.Recipe.Nodes))
	}
	return c
}

func same(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// Random runs with compaction, retries, crashes and packets racing in one tick.
// Each branch is compared with its own recipe run from tick zero, and branched
// again, twice.
func TestBranchEqualsReplayFromZero(t *testing.T) {
	seeds := 240
	if testing.Short() {
		seeds = 40
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	kinds, branches := map[string]int{}, 0
	for w := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := rand.New(rand.NewSource(int64(100 + w)))
			for seed := w; seed < seeds; seed += 8 {
				rec := anyRecipe(r, int64(seed+1))
				for depth := range 3 {
					l := timeline(t, rec, 12)
					ps := exact(t, l)
					p := ps[r.Intn(len(ps))]
					before := make([]string, len(l.points))
					for i, s := range l.points {
						before[i] = state(s)
					}
					c := anyChange(r, l, p, fmt.Sprintf("d%d", depth))
					got, how, err := l.Branch(context.Background(), p.Cursor, c)
					if err != nil {
						t.Errorf("seed %d depth %d: %v", seed, depth, err)
						return
					}
					for i, s := range l.points {
						if state(s) != before[i] {
							t.Errorf("seed %d: the branch changed checkpoint %d of its parent", seed, i)
							return
						}
					}
					b, _ := json.Marshal(got.Recipe)
					cold, err := DecodeRecipe(b)
					if err != nil {
						t.Errorf("seed %d: %v", seed, err)
						return
					}
					want, err := Run(cold, Safe{})
					if err != nil || want.Digest != got.Digest {
						t.Errorf("seed %d depth %d at event %d %s: replay from zero differs (%v)\n%v\n%v\n%s", seed, depth, p.Cursor.Seq, p.Cursor.Side, err, want.Skipped, got.Skipped, b)
						return
					}
					if !same(l.Trace.Events[:p.events], got.Events[:p.events]) {
						t.Errorf("seed %d: the branch changed its own past", seed)
					}
					if how.Checkpoint+how.Advanced != p.unit {
						t.Errorf("seed %d: %+v does not add up to unit %d", seed, how, p.unit)
					}
					if len(got.Violations) > 0 {
						t.Errorf("seed %d: false violation %+v", seed, got.Violations)
					}
					mu.Lock()
					branches++
					for _, e := range c.Edits {
						kinds[e.Op+" "+strings.Fields(e.Item)[0]]++
					}
					mu.Unlock()
					rec = got.Recipe
				}
			}
		}()
	}
	wg.Wait()
	t.Logf("%d branches, edits %v", branches, kinds)
}

// A branch without changes is the parent again, whatever point it starts from.
func TestEmptyBranchIsTheParent(t *testing.T) {
	r, _ := Scenario("snapshot-catch-up")
	l := timeline(t, r, StorePoints)
	ps := exact(t, l)
	for i := 0; i < len(ps); i += 7 {
		got, _, err := l.Branch(context.Background(), ps[i].Cursor, Change{})
		if err != nil {
			t.Fatal(err)
		}
		if !same(got.Events, l.Trace.Events) || !same(got.History, l.Trace.History) {
			t.Fatalf("an empty branch at event %d %s changed the run", ps[i].Cursor.Seq, ps[i].Cursor.Side)
		}
	}
}

// Two neighboring points of one tick: the leader has sent the claim to B but not
// yet to C. Stopping it at the first point leaves one copy on the way, at the
// second one two. A tick cannot tell these points apart.
func sameTick(t testing.TB) (l *Timeline, first, second Position) {
	b, err := os.ReadFile("testdata/same-tick.recipe.json") // the browser test opens the same file
	if err != nil {
		t.Fatal(err)
	}
	r, err := DecodeRecipe(b)
	if err != nil {
		t.Fatal(err)
	}
	l = timeline(t, r, StorePoints)
	proposed := false
	for _, e := range l.Trace.Events {
		if e.Kind == "propose" && e.Request == "req-asha" {
			proposed = true
		}
		if proposed && e.Kind == "send" && e.Msg.Entries == 1 {
			return l, locate(t, l, e.Seq, "after"), locate(t, l, e.Seq+1, "after")
		}
	}
	t.Fatal("the leader never sent the claim")
	return
}

func TestTwoFuturesInsideOneTick(t *testing.T) {
	l, first, second := sameTick(t)
	if !first.Exact || !second.Exact || first.Cursor.At != second.Cursor.At || second.Cursor.Seq != first.Cursor.Seq+1 {
		t.Fatalf("%+v and %+v are not neighbors in one tick", first, second)
	}
	crash := []Action{{ID: "stop-a", Kind: "crash", Node: 1}}
	got := [2]int{}
	for i, p := range []Position{first, second} {
		b, _, err := l.Branch(context.Background(), p.Cursor, Change{Do: crash})
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range b.Events {
			if e.Kind == "deliver" && e.Seq > p.Cursor.Seq && e.Msg.From == 1 && e.Msg.Entries == 1 {
				got[i]++
			}
		}
	}
	if got != [2]int{1, 2} {
		t.Errorf("claim delivered to %v followers, want 1 and then 2", got)
	}

	// The same point, one packet: held in one branch, delivered at once in the other.
	id := "message " + l.Trace.Events[second.Cursor.Seq-1].Msg.ID
	at := [2]int{}
	for i, e := range []Edit{{Op: "now", Item: id}, {Op: "hold", Item: id, Until: second.Cursor.At + 40}} {
		b, _, err := l.Branch(context.Background(), second.Cursor, Change{Edits: []Edit{e}})
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range b.Events {
			if e.Kind == "deliver" && "message "+e.Msg.ID == id {
				at[i] = e.At
			}
		}
	}
	if at != [2]int{second.Cursor.At, second.Cursor.At + 40} {
		t.Errorf("packet arrived at %v, cursor at %d", at, second.Cursor.At)
	}
}

// A lost call and a lost answer end differently: only the second one leaves the
// claim stored. The client retries both under the same request ID.
func TestLosingACallOrItsAnswer(t *testing.T) {
	l, _, _ := sameTick(t)
	for _, x := range []struct{ after, item, gone string }{{"request-sent", "call claim-asha#1", "drop"}, {"reply-sent", "answer claim-asha#1 from A", "reply-lost"}} {
		seq := 0
		for _, e := range l.Trace.Events {
			if e.Kind == x.after && e.Request == "req-asha" && seq == 0 {
				seq = e.Seq
			}
		}
		p := locate(t, l, seq, "after")
		b, _, err := l.Branch(context.Background(), p.Cursor, Change{Edits: []Edit{{Op: "lose", Item: x.item}}})
		if err != nil {
			t.Fatalf("%s: %v", x.item, err)
		}
		lost, tries, last := 0, 0, ""
		for _, e := range b.Events {
			if e.Kind == x.gone && strings.Contains(e.Note, "lost by the branch") {
				lost++
			}
			if e.Kind == "request-sent" {
				tries++
			}
			if e.Kind == "reply-received" {
				last = e.Out.Result
			}
		}
		if lost != 1 || tries < 2 || last != "confirmed" {
			t.Errorf("%s: lost %d, %d tries, ended %q", x.item, lost, tries, last)
		}
	}
}

func TestWrongPointsAreRefused(t *testing.T) {
	l, _, p := sameTick(t)
	other := timeline(t, Generate("mixed", 5), 4)
	twin := p.Cursor // the same event in a run that only differs later
	twin.Parent = other.Trace.Digest
	bg := context.Background()
	id := "message " + l.Trace.Events[p.Cursor.Seq-1].Msg.ID
	used := l.Trace.Events[0]
	for _, e := range l.Trace.Events {
		if e.Kind == "deliver" && e.Seq < p.Cursor.Seq {
			used = e
		}
	}
	c := p.Cursor
	edit := func(f func(*Cursor)) Cursor { x := c; f(&x); return x }
	do := func(as ...Action) *[]Action { return &as }
	for name, x := range map[string]struct {
		c  Cursor
		ch Change
	}{
		"another run":              {other.Cursor(40, "after"), Change{}},
		"the same event elsewhere": {twin, Change{}},
		"another event":            {edit(func(c *Cursor) { c.Event = "0000000000000000" }), Change{}},
		"another tick":             {edit(func(c *Cursor) { c.At++ }), Change{}},
		"no such event":            {edit(func(c *Cursor) { c.Seq = 1 << 30 }), Change{}},
		"no side":                  {edit(func(c *Cursor) { c.Side = "near" }), Change{}},
		"before the start":         {l.Cursor(1, "before"), Change{}},
		"a packet already used":    {c, Change{Edits: []Edit{{Op: "lose", Item: "message " + used.Msg.ID}}}},
		"a packet never sent":      {c, Change{Edits: []Edit{{Op: "now", Item: "message 1>2#9999"}}}},
		"one packet twice":         {c, Change{Edits: []Edit{{Op: "now", Item: id}, {Op: "lose", Item: id}}}},
		"hold into the past":       {c, Change{Edits: []Edit{{Op: "hold", Item: id, Until: c.At}}}},
		"losing a timer":           {c, Change{Edits: []Edit{{Op: "lose", Item: "timer A"}}}},
		"unknown edit":             {c, Change{Edits: []Edit{{Op: "explode", Item: id}}}},
		"a future in the past":     {c, Change{Future: do(Action{ID: "late", At: c.At, Kind: "crash", Node: 1})}},
		"an input ID used twice":   {c, Change{Do: []Action{{ID: "elect-a", Kind: "crash", Node: 1}}}},
	} {
		if _, _, err := l.Branch(bg, x.c, x.ch); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// Inside an atomic step: refused, with the real bounds.
	for seq := 1; seq <= len(l.Trace.Events); seq++ {
		if p := locate(t, l, seq, "after"); !p.Exact {
			_, _, err := l.Branch(bg, p.Cursor, Change{})
			if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("events %d to %d", p.First, p.Last)) {
				t.Errorf("event %d inside a step: %v", seq, err)
			}
		}
	}
}

// Another policy may differ before the point. Then the change means nothing, and
// the run must say so instead of applying it somewhere else.
func TestBranchPointThatNoLongerFitsIsReported(t *testing.T) {
	l, _, p := sameTick(t)
	b, _, err := l.Branch(context.Background(), p.Cursor, Change{Do: []Action{{ID: "stop-a", Kind: "crash", Node: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	r := b.Recipe
	r.Seed++
	got, err := Run(r, Safe{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Skipped) != 1 || !strings.Contains(got.Skipped[0], "different before the branch point") {
		t.Errorf("skipped %q", got.Skipped)
	}
	r = b.Recipe
	r.Cuts = append([]Cut(nil), r.Cuts...)
	r.Cuts[0].Prefix = strings.Repeat("0", 32) // same length of past, other content
	if got, _ = Run(r, Safe{}); len(got.Skipped) != 1 || !strings.Contains(got.Skipped[0], "different before the branch point") {
		t.Errorf("another past was accepted: %q", got.Skipped)
	}
	r.Cuts[0].Unit = 1 << 20
	if got, _ = Run(r, Safe{}); len(got.Skipped) != 1 || !strings.Contains(got.Skipped[0], "ended before") {
		t.Errorf("skipped %q", got.Skipped)
	}
}

// Units are counted outside the simulation, so a restore cannot claim less work
// than it did.
func TestWarmBranchDoesNotReplayTheParent(t *testing.T) {
	var c Store
	r := Generate("mixed", 11)
	l, built, err := c.Open(context.Background(), r, Safe{})
	if err != nil || built == 0 {
		t.Fatalf("first open: built %d, %v", built, err)
	}
	at := locate(t, l, len(l.Trace.Events)*3/4, "after")
	for !at.Exact {
		at = locate(t, l, at.Cursor.Seq+1, "after")
	}
	if l, built, err = c.Open(context.Background(), r, Safe{}); err != nil || built != 0 {
		t.Fatalf("second open: built %d, %v", built, err)
	}
	start := Dispatched()
	got, how, err := l.Branch(context.Background(), at.Cursor, Change{})
	if err != nil {
		t.Fatal(err)
	}
	spent := int(Dispatched() - start)
	total := l.Units()
	rest := total - at.unit
	if spent > how.Advanced+rest+rest/10+20 || how.Skipped < total/2 || how.Checkpoint == 0 {
		t.Errorf("branch at unit %d of %d spent %d units, restore says %+v", at.unit, total, spent, how)
	}
	start = Dispatched()
	if _, err := Run(got.Recipe, Safe{}); err != nil {
		t.Fatal(err)
	}
	if full := int(Dispatched() - start); full < spent*2 {
		t.Errorf("a replay from zero spent %d units, the branch %d", full, spent)
	}
}

func TestStoreIsBoundedAndEvictionIsVisible(t *testing.T) {
	var c Store
	bg := context.Background()
	for seed := int64(1); seed <= StoreRuns+3; seed++ {
		l, built, err := c.Open(bg, Generate("mixed", seed), Safe{})
		if err != nil || built == 0 || l.Checkpoints() > StorePoints || l.points[0].units != 0 {
			t.Fatalf("seed %d: built %d, %d checkpoints, %v", seed, built, l.Checkpoints(), err)
		}
	}
	if len(c.runs) != StoreRuns {
		t.Errorf("%d runs kept", len(c.runs))
	}
	if _, built, _ := c.Open(bg, Generate("mixed", 1), Safe{}); built == 0 {
		t.Error("an evicted run came back for free")
	}
	if _, built, _ := c.Open(bg, Generate("mixed", StoreRuns+3), Safe{}); built != 0 {
		t.Error("a recent run was evicted")
	}
	// Every field of the recipe is part of the key.
	r := Generate("mixed", StoreRuns+3)
	r.Apply++
	if _, built, _ := c.Open(bg, r, Safe{}); built == 0 {
		t.Error("another configuration shared a timeline")
	}
}

func TestCanceledWorkLeavesTheParentAlone(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	stop()
	r := Generate("mixed", 3)
	if _, err := NewTimeline(ctx, r, Safe{}, 8); err == nil {
		t.Error("a canceled run finished")
	}
	l := timeline(t, r, 8)
	p := locate(t, l, 1, "after")
	for !p.Exact {
		p = locate(t, l, p.Cursor.Seq+1, "after")
	}
	if _, _, err := l.Branch(ctx, p.Cursor, Change{}); err == nil {
		t.Error("a canceled branch finished")
	}
	got, _, err := l.Branch(context.Background(), p.Cursor, Change{})
	if err != nil || !same(got.Events, l.Trace.Events) {
		t.Errorf("the parent changed: %v", err)
	}
}
