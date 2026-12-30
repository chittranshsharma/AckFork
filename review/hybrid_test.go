package review

import (
	"fmt"
	"strings"
	"testing"

	"ackfork/lab"
)

// A schedule where guessing with the baseline alone goes wrong and has to be
// taken back. See TestRecoveryAwareCanKeepTheWrongHeal.
func misleading(t *testing.T) lab.Recipe {
	r := recipe(t, "last-seat")
	a := r.Actions
	r.Seed = 79
	r.Actions = []lab.Action{a[0], {ID: "split", At: 202, Kind: "partition", Groups: [][]int{{1}, {2, 3}}}, a[2],
		{ID: "lost", At: 304, Kind: "drop-replies", Node: 1, Duration: 367}, a[3], {ID: "heal", At: 1054, Kind: "heal"},
		{ID: "split-again", At: 1477, Kind: "partition", Groups: [][]int{{1}, {2, 3}}}, {ID: "heal-again", At: 1867, Kind: "heal"},
		{ID: "stop-c", At: 1900, Kind: "crash", Node: 3}, {ID: "start-c", At: 1910, Kind: "restart", Node: 3}} // no part in anything
	r.Expect = lab.Expect{Deadline: 1850, Resolve: []string{"req-asha", "req-kabir"}, Confirmed: 1}
	return r
}

// Whatever the limit, the result is a recipe that a separate comparison calls
// fixed, and the report says whether the search was cut short.
func TestHybridKeepsAVerifiedPairAtEveryLimit(t *testing.T) {
	b, c := policy("early"), policy("safe")
	r := misleading(t)
	last, rolled := len(r.Actions)+1, false
	for limit := 0; limit <= 70; limit++ {
		n := 0
		d := Reduce(r, counted{b, &n, 0}, counted{c, &n, 0}, Hybrid, Limits{Calls: limit})
		a := d.Account
		if n != d.Calls || a.Baseline+a.Candidate+a.Control+a.Verify != n || n > limit {
			t.Fatalf("limit %d: %d runs, reported %d, %+v", limit, n, d.Calls, *a)
		}
		if limit < 5 {
			if d.Error == "" || a.Verified || a.Complete || n != 0 {
				t.Errorf("limit %d is too small to check anything: %+v %+v", limit, d.Error, *a)
			}
			continue
		}
		if d.Error != "" || !a.Verified {
			t.Fatalf("limit %d: %s %+v", limit, d.Error, *a)
		}
		if v := Compare(d.Reduced, b, c); v.Decision != Fixed {
			t.Errorf("limit %d: the result is %s: %v", limit, v.Decision, v.Reasons)
		}
		if d.OneMinimal && !a.Complete {
			t.Errorf("limit %d: minimal without having finished", limit)
		}
		if limit == 5 && (len(d.Reduced.Actions) != len(r.Actions) || a.Complete) {
			t.Error("five runs only check the full case")
		}
		last, rolled = len(d.Reduced.Actions), rolled || a.Rollbacks > 0
	}
	if !rolled || last >= len(r.Actions)-2 {
		t.Errorf("the schedule no longer misleads the cheap search (rolled back: %v, %d actions left)", rolled, last)
	}
}

func TestHybridIsOneMinimal(t *testing.T) {
	b, c := policy("early"), policy("safe")
	for _, r := range []lab.Recipe{misleading(t), recipe(t, "last-seat"), lab.Generate("crash-replay", 15)} {
		d := Reduce(r, b, c, Hybrid, Limits{Calls: 1000})
		if !d.OneMinimal || !d.Account.Complete {
			t.Fatalf("%s: %s", r.Name, d.Stop)
		}
		pinned := map[string]bool{}
		for _, k := range d.Kept {
			pinned[k.ID] = k.Pinned
		}
		for _, a := range d.Reduced.Actions {
			if pinned[a.ID] {
				continue
			}
			x := Compare(drop(d.Reduced, a.ID), b, c)
			if x.Decision == Fixed && sameJSON(Sign(*x.Baseline.Failure(), x.Traces[0].History), d.Signature) {
				t.Errorf("%s: %s can still go", r.Name, a.ID)
			}
		}
	}
}

func TestHybridNeedsARealPair(t *testing.T) {
	last := recipe(t, "last-seat")
	for name, c := range map[string]struct {
		r         lab.Recipe
		base, new string
		stop      string
	}{
		"candidate is silent":         {last, "early", "silent", "no pair to preserve"},
		"candidate has another bug":   {lab.Generate("disk-failure", 56), "early", "lost-write", "no pair to preserve"},
		"nothing fails":               {last, "safe", "safe", "nothing to reduce"},
		"a full input does not apply": {skippedNeighbor(), "early", "safe", "no pair to preserve"},
	} {
		d := Reduce(c.r, policy(c.base), policy(c.new), Hybrid, Limits{Calls: 400})
		if d.Stop != c.stop || d.Account.Verified || len(d.Reduced.Actions) != len(d.Original.Actions) {
			t.Errorf("%s: %q %q %+v", name, d.Stop, d.Error, *d.Account)
		}
	}
}

// unsteady gives another run from the nth call on, as a real process might.
type unsteady struct {
	Runner
	n, from  *int
	volatile bool
}

func (u unsteady) Volatile() bool { return u.volatile }
func (u unsteady) Run(r lab.Recipe) (*lab.Trace, error) {
	if *u.n++; *u.n >= *u.from {
		r.Seed++
	}
	return u.Runner.Run(r)
}

func TestHybridNoticesRunsThatDoNotRepeat(t *testing.T) {
	caught := 0
	for from := 2; from < 24; from++ {
		n := 0
		d := Reduce(misleading(t), unsteady{policy("early"), &n, &from, false}, policy("safe"), Hybrid, Limits{Calls: 400})
		if strings.Contains(d.Stop, "did not repeat") {
			caught++
			if d.Account.Verified || d.OneMinimal || len(d.Reduced.Actions) != len(d.Original.Actions) {
				t.Errorf("from run %d: still claims something: %+v", from, *d.Account)
			}
		}
	}
	if caught == 0 {
		t.Error("no change of behavior was ever noticed")
	}
}

// drifting reaches the same verdicts through other events from the nth call on.
type drifting struct {
	Runner
	n    *int
	from int
}

func (x drifting) Run(r lab.Recipe) (*lab.Trace, error) {
	t, err := x.Runner.Run(r)
	if *x.n++; err == nil && *x.n >= x.from {
		c := *t
		c.Digest = strings.Repeat("0", 32)
		t = &c
	}
	return t, err
}

func TestHybridNoticesOtherEventsBehindTheSameVerdict(t *testing.T) {
	n := 0
	d := Reduce(misleading(t), drifting{policy("early"), &n, 1 << 30}, policy("safe"), Hybrid, Limits{Calls: 400})
	all, caught := n, 0
	if d.Error != "" {
		t.Fatal(d.Error)
	}
	for from := 2; from <= all; from++ {
		n = 0
		d := Reduce(misleading(t), drifting{policy("early"), &n, from}, policy("safe"), Hybrid, Limits{Calls: 400})
		if d.Error != "" {
			caught++
		}
	}
	if caught == 0 {
		t.Error("never noticed")
	}
}

func TestHybridReusesNothingFromAVolatileRunner(t *testing.T) {
	n, never := 0, 1<<30
	d := Reduce(recipe(t, "last-seat"), unsteady{policy("early"), &n, &never, true}, policy("safe"), Hybrid, Limits{Calls: 2000})
	if d.Error != "" || d.Account.CacheHits != 0 || d.OneMinimal {
		t.Errorf("%s %+v minimal %v", d.Error, *d.Account, d.OneMinimal)
	}
}

type named struct {
	Runner
	b Build
}

func (n named) Build() Build { return n.b }

// Two results may only share a key if everything behind them is the same.
func TestResultKeys(t *testing.T) {
	r := recipe(t, "last-seat")
	d := &reducer{Reduction: &Reduction{}}
	seen := map[string]string{}
	add := func(what, key string) {
		if old, ok := seen[key]; ok {
			t.Errorf("%s and %s share a key", what, old)
		}
		seen[key] = what
	}
	base := named{policy("safe"), Build{ID: "x", SHA256: "1"}}
	add("base", d.key("candidate", base, r))
	add("other role", d.key("control next seed", base, r))
	add("same name, other binary", d.key("candidate", named{base, Build{ID: "x", SHA256: "2"}}, r))
	add("other compiler", d.key("candidate", named{base, Build{ID: "x", SHA256: "1", Go: "go2"}}, r))
	q := r
	q.Seed++
	add("other seed", d.key("candidate", base, q))
	q = r
	q.Expect.Deadline++
	add("other deadline", d.key("candidate", base, q))
	d.Signature.Rule = "stale-read"
	add("other failure", d.key("candidate", base, r))
}

// The cheap filter may skip a run only where the run would have been useless.
func TestOrphansNeverApply(t *testing.T) {
	checked := 0
	for _, family := range append([]string{"crash-replay", "mixed"}, lab.Families...) {
		for seed := int64(1); seed <= 12; seed++ {
			full := lab.Generate(family, seed)
			if t0, err := lab.Run(full, lab.Safe{}); err != nil || len(t0.Skipped) > 0 {
				continue
			}
			for _, a := range full.Actions {
				r := drop(full, a.ID)
				id, _ := orphan(r)
				if id == "" {
					continue
				}
				checked++
				x, err := lab.Run(r, lab.Safe{})
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(fmt.Sprint(x.Skipped), id) {
					t.Errorf("%s without %s: %s was expected to be skipped, got %q", full.Name, a.ID, id, x.Skipped)
				}
			}
		}
	}
	if checked < 50 {
		t.Errorf("only %d predictions checked", checked)
	}
}
