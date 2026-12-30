package review

import (
	"errors"
	"strings"
	"testing"
	"time"

	"ackfork/lab"
)

// counted records every engine run that really happens.
type counted struct {
	Runner
	runs  *int
	delay time.Duration
}

func (c counted) Run(r lab.Recipe) (*lab.Trace, error) {
	*c.runs++
	time.Sleep(c.delay)
	return c.Runner.Run(r)
}

func TestReductionReportsElapsedTime(t *testing.T) {
	n := 0
	slow := counted{policy("early"), &n, 5 * time.Millisecond}
	for name, d := range map[string]Reduction{
		"finished": Reduce(recipe(t, "last-seat"), slow, policy("safe"), BaselineOnly, Limits{Calls: 100}),
		"refused":  Reduce(recipe(t, "stale-read"), slow, policy("safe"), Paired, Limits{Calls: 100}),
	} {
		if d.Millis < 5 {
			t.Errorf("%s: %d ms for at least one 5 ms run", name, d.Millis)
		}
	}
}

func TestEveryEngineRunIsCounted(t *testing.T) {
	generated, _ := FirstFailure("mixed", 1, 50, policy("early"), policy("safe"))
	for _, r := range []lab.Recipe{recipe(t, "last-seat"), recipe(t, "needs-heal"), recipe(t, "no-fault"), generated} {
		for _, strategy := range Strategies {
			for _, budget := range []int{0, 1, 2, 3, 4, 5, 6, 7, 10, 11, 12, 1000} {
				n := 0
				d := Reduce(r, counted{policy("early"), &n, 0}, counted{policy("safe"), &n, 0}, strategy, Limits{Calls: budget})
				if d.Calls != n {
					t.Errorf("%s %s budget %d: reported %d runs, made %d", r.Name, strategy, budget, d.Calls, n)
				}
				if n > budget {
					t.Errorf("%s %s: %d runs on a budget of %d", r.Name, strategy, n, budget)
				}
				sum := 0
				for _, a := range d.Attempts {
					sum += a.Calls
				}
				if start := d.Calls - sum; start < 0 || start > 5 {
					t.Errorf("%s %s budget %d: attempts add up to %d of %d runs", r.Name, strategy, budget, sum, d.Calls)
				}
			}
		}
	}
}

func TestSignatureNamesTheAffectedCustomers(t *testing.T) {
	// The same request IDs in other hands are a different failure.
	r := recipe(t, "last-seat")
	swap := r
	swap.Actions = append([]lab.Action(nil), r.Actions...)
	for i, a := range swap.Actions {
		if a.Buyer == "asha" {
			swap.Actions[i].Buyer = "mira"
		}
	}
	sign := func(r lab.Recipe) Signature {
		tr, err := policy("early").Run(r)
		if err != nil {
			t.Fatal(err)
		}
		s := Judge(Build{}, tr)
		return Sign(*s.breaking(), tr.History)
	}
	a, b := sign(r), sign(swap)
	if a.Rule != b.Rule || !sameJSON(a.Requests, b.Requests) {
		t.Fatal("the two cases must differ only in the buyer")
	}
	if sameJSON(a, b) {
		t.Fatalf("Mira's failure has the same signature as Asha's: %+v", a)
	}
	if len(a.Saw) != 2 {
		t.Fatalf("%+v", a)
	}
}

func TestRecoveryAwareKeepsTheHealWithoutTheCandidate(t *testing.T) {
	r := recipe(t, "needs-heal")
	n, c := 0, 0
	d := Reduce(r, counted{policy("early"), &n, 0}, counted{policy("safe"), &c, 0}, RecoveryAware, Limits{Calls: 400})
	if d.Error != "" || c != 0 {
		t.Fatalf("error %q, %d candidate runs", d.Error, c)
	}
	if !has(d.Reduced, "heal") {
		t.Fatal("lost the heal")
	}
	if v := Compare(d.Reduced, policy("early"), policy("safe")); v.Decision != Fixed {
		t.Fatalf("%s %v", v.Decision, v.Reasons)
	}
	pair := Reduce(r, policy("early"), policy("safe"), Paired, Limits{Calls: 400})
	if d.Calls >= pair.Calls {
		t.Fatalf("%d runs, paired needs %d", d.Calls, pair.Calls)
	}
}

func TestRecoveryAwareKeepsRestarts(t *testing.T) {
	r := recipe(t, "last-seat")
	r.Actions = append(append([]lab.Action(nil), r.Actions...),
		lab.Action{ID: "crash-c", At: 1200, Kind: "crash", Node: 3}, lab.Action{ID: "restart-c", At: 1300, Kind: "restart", Node: 3})
	d := Reduce(r, policy("early"), policy("safe"), RecoveryAware, Limits{Calls: 400})
	if has(d.Reduced, "crash-c") != has(d.Reduced, "restart-c") {
		t.Fatalf("kept half of a crash: %+v", d.Kept)
	}
	if has(d.Reduced, "crash-c") {
		t.Fatal("a crash after the contradiction should go together with its restart")
	}
}

// Without the crash Kabir gets the second receipt instead of Mira. The rule is
// the same, the failure is not.
func TestReductionKeepsTheSameCustomers(t *testing.T) {
	r := recipe(t, "last-seat")
	ask := func(who string, at, node int) lab.Action {
		return lab.Action{ID: "claim-" + who, At: at, Kind: "request", Node: node, Client: who, Op: "reserve", Buyer: who, Request: "req-" + who}
	}
	r.Actions = []lab.Action{r.Actions[0], r.Actions[1], r.Actions[2],
		{ID: "stop-c", At: 640, Kind: "crash", Node: 3}, ask("kabir", 660, 3), ask("mira", 700, 2), {ID: "start-c", At: 720, Kind: "restart", Node: 3},
		{ID: "heal", At: 1100, Kind: "heal"}}
	r.Expect = lab.Expect{Deadline: 1900, Resolve: []string{"req-asha", "req-kabir", "req-mira"}, Confirmed: 1, Converge: true}
	sign := func(r lab.Recipe) Signature {
		tr, err := policy("early").Run(r)
		if err != nil {
			t.Fatal(err)
		}
		s := Judge(Build{}, tr)
		if s.breaking() == nil {
			t.Fatal("no failure")
		}
		return Sign(*s.breaking(), tr.History)
	}
	want, other := sign(r), sign(drop(r, "stop-c", "start-c"))
	if want.Rule != other.Rule || sameJSON(want, other) {
		t.Fatalf("the case is badly built: %+v %+v", want, other)
	}
	for _, s := range []string{BaselineOnly, RecoveryAware, Paired} {
		d := Reduce(r, policy("early"), policy("safe"), s, Limits{Calls: 400})
		if d.Error != "" {
			t.Fatal(s, d.Error)
		}
		if got := sign(d.Reduced); !sameJSON(got, want) {
			t.Errorf("%s: %+v became %+v", s, want, got)
		}
	}
}

// Paired reduction once dropped a restart here. The candidate still finished,
// but only on this seed, so the reduced case was no longer a verified fix.
func TestPairedReductionKeepsTheControls(t *testing.T) {
	r := lab.Generate("crash-replay", 15)
	d := Reduce(r, policy("early"), policy("safe"), Paired, Limits{Calls: 400})
	if v := Compare(d.Reduced, policy("early"), policy("safe")); d.Error != "" || v.Decision != Fixed {
		t.Fatalf("%s %s %v", d.Error, v.Decision, v.Reasons)
	}
}

// The limit of the cheap rule. A second heal is present, so losing the first
// one looks harmless, and the fix then waits past the deadline. Only running
// the candidate shows it.
func TestRecoveryAwareCanKeepTheWrongHeal(t *testing.T) {
	r := recipe(t, "last-seat")
	a := r.Actions
	r.Seed = 79
	r.Actions = []lab.Action{a[0], {ID: "split", At: 202, Kind: "partition", Groups: [][]int{{1}, {2, 3}}}, a[2],
		{ID: "lost", At: 304, Kind: "drop-replies", Node: 1, Duration: 367}, a[3], {ID: "heal", At: 1054, Kind: "heal"},
		{ID: "split-again", At: 1477, Kind: "partition", Groups: [][]int{{1}, {2, 3}}}, {ID: "heal-again", At: 1867, Kind: "heal"}}
	r.Expect = lab.Expect{Deadline: 1850, Resolve: []string{"req-asha", "req-kabir"}, Confirmed: 1}
	b, c := policy("early"), policy("safe")
	if v := Compare(r, b, c); v.Decision != Fixed {
		t.Fatal("the full case must be a fix", v.Reasons)
	}
	cheap, pair := Reduce(r, b, c, RecoveryAware, Limits{Calls: 400}), Reduce(r, b, c, Paired, Limits{Calls: 400})
	if d := Compare(cheap.Reduced, b, c).Decision; d == Fixed {
		t.Fatal("recovery-aware reduction kept the fix, so the documented limit is out of date")
	}
	if d := Compare(pair.Reduced, b, c).Decision; d != Fixed {
		t.Fatalf("paired reduction gives %s", d)
	}
}

// crashing stops working after a number of runs, like a build that dies.
type crashing struct {
	Runner
	left *int
}

func (c crashing) Run(r lab.Recipe) (*lab.Trace, error) {
	if *c.left--; *c.left < 0 {
		return nil, errors.New("the build crashed")
	}
	return c.Runner.Run(r)
}

// An input that seems needed because a build crashed is not shown to be needed.
func TestACrashIsNotAReasonToKeepAnInput(t *testing.T) {
	r, _ := lab.Scenario("last-seat")
	for _, strategy := range Strategies {
		left := 3
		early, safe := policy("early"), policy("safe")
		d := Reduce(r, crashing{early, &left}, crashing{safe, &left}, strategy, Limits{Calls: 600})
		if left >= 0 {
			t.Fatalf("%s: nothing crashed, %d left", strategy, left)
		}
		if d.OneMinimal || d.Error == "" && !strings.Contains(d.Stop, "the build crashed") {
			t.Errorf("%s: one-minimal %v, %q %q", strategy, d.OneMinimal, d.Stop, d.Error)
		}
	}
}
