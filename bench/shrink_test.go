package bench

import (
	"testing"

	"ackfork/history"
	"ackfork/lab"
	"ackfork/review"
	"ackfork/teaching"
)

func trace(t *testing.T, r lab.Recipe, who string) *lab.Trace {
	t.Helper()
	tr, err := lab.Run(r, teaching.All[who])
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func edited(name string, edit func(*lab.Action)) lab.Recipe {
	r, _ := lab.Scenario(name)
	r.Actions = append([]lab.Action(nil), r.Actions...)
	for i := range r.Actions {
		edit(&r.Actions[i])
	}
	return r
}

func TestSameRuleForOtherCustomersIsNotTheSameFailure(t *testing.T) {
	same := func(*lab.Action) {}
	for name, c := range map[string]struct {
		scenario, policy string
		edit             func(*lab.Action)
	}{
		"other request": {"last-seat", "early", func(a *lab.Action) {
			if a.Request == "req-asha" {
				a.Request = "req-asha-2"
			}
		}},
		"other buyer, same request ID": {"last-seat", "early", func(a *lab.Action) {
			if a.Buyer == "asha" {
				a.Buyer = "mira"
			}
		}},
		"other reader": {"stale-read", "stale", func(a *lab.Action) {
			if a.ID == "asha-looks" {
				a.Client = "mira"
			}
		}},
	} {
		a, b := trace(t, edited(c.scenario, same), c.policy), trace(t, edited(c.scenario, c.edit), c.policy)
		if broke(a) == "" || broke(a) != broke(b) {
			t.Fatalf("%s: rules %q and %q must match for this test", name, broke(a), broke(b))
		}
		if !sameHarm(a, a) {
			t.Errorf("%s: a failure is not the same as itself", name)
		}
		if sameHarm(a, b) {
			t.Errorf("%s: treated as the same failure", name)
		}
	}
	// A run where more people were harmed still contains the original harm.
	a := trace(t, edited("last-seat", same), "early")
	more := a.History
	more.Rows = append([]history.Row(nil), more.Rows...)
	n := int64(len(a.Events))
	more.Rows = append(more.Rows,
		history.Row{Type: "invoke", ID: "x1", Ord: n + 1, Client: "mira", Op: "reserve", Resource: lab.Seat, Buyer: "mira", Request: "req-mira", Attempt: "m#1"},
		history.Row{Type: "observe", ID: "x2", Ord: n + 2, Request: "req-mira", Attempt: "m#1", Result: "confirmed", Owner: "mira", Receipt: "R"})
	more.EndCount = len(more.Rows)
	b := *a
	b.History = more
	if !sameHarm(a, &b) {
		t.Error("extra harm hid the original")
	}
}

// Every new kind of failure is recognized by the reader that does not share the
// auditor's code, and never on the correct version.
func TestHarmOfTheNewMechanisms(t *testing.T) {
	for _, m := range teaching.Mechanisms {
		r, _ := lab.Scenario(m.Scenario)
		bad, good := trace(t, r, m.Policy), trace(t, r, "safe")
		if !sameHarm(bad, bad) || broke(bad) != m.Rule {
			t.Errorf("%s: harm not recognized, rule %q", m.Scenario, broke(bad))
		}
		if sameHarm(bad, good) || len(harms(good.History))+len(leftBehind(good)) > 0 {
			t.Errorf("%s: harm seen on the correct version", m.Scenario)
		}
	}
}

func TestShrinkRowsAddUp(t *testing.T) {
	cases, supply := Failures("exploratory", 1, 12, 2)
	if len(cases) < 4 || len(supply) != 2*len(lab.Profiles) {
		t.Fatalf("%d cases, %d supply rows", len(cases), len(supply))
	}
	for _, f := range cases {
		for _, s := range Strategies {
			r := Shrink(f, s, review.Limits{Calls: 400})
			if r.Error != "" {
				t.Fatalf("%s %s: %s", r.Case, s, r.Error)
			}
			if !r.SameHarm || r.ValidPair != (r.Decision == review.Fixed) {
				t.Errorf("%s %s: %+v", r.Case, s, r)
			}
			if (s == KeepSeed) != (r.Search == 0) || r.Verify == 0 {
				t.Errorf("%s %s: %d search runs, %d verify runs", r.Case, s, r.Search, r.Verify)
			}
			if s == review.Paired && !r.ValidPair {
				t.Errorf("%s: paired reduction returned an invalid pair", r.Case)
			}
		}
	}
}
