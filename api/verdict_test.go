package api

import (
	"context"
	"encoding/json"
	"testing"

	"ackfork/lab"
	"ackfork/review"
)

func ask(t *testing.T, path string, q map[string]any) any {
	t.Helper()
	b, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	v, err := (&Engine{}).Handle(context.Background(), path, b)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return v
}

// twoBugs double-books under "early" and gives a stale read under "stale". A
// reduction that only watches the double booking drops the read, and with it
// the evidence that the candidate is broken too.
func twoBugs(t *testing.T) lab.Recipe {
	t.Helper()
	r, _ := lab.Scenario("last-seat")
	r.Actions = append([]lab.Action{}, r.Actions...)
	r.Actions = append(r.Actions, lab.Action{ID: "peek", At: 1050, Kind: "request", Node: 1, Client: "mira", Op: "read", Request: "peek"})
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestReducedPassNeverHidesAFullFailure(t *testing.T) {
	r := twoBugs(t)
	for _, strategy := range []string{review.BaselineOnly, review.RecoveryAware} {
		full := ask(t, "review", map[string]any{"recipe": r, "baseline": "early", "candidate": "stale"}).(Pairing)
		if full.Review.Decision == review.Fixed {
			t.Fatal("the fixture is wrong: the full case must fail")
		}
		p := ask(t, "review", map[string]any{"recipe": r, "baseline": "early", "candidate": "stale", "reduce": true, "strategy": strategy}).(Pairing)
		if p.Review.Decision != full.Review.Decision || len(p.Review.Recipe.Actions) != len(r.Actions) {
			t.Errorf("%s: the headline is %q on %d inputs. The full case is %q on %d inputs", strategy, p.Review.Decision, len(p.Review.Recipe.Actions), full.Review.Decision, len(r.Actions))
		}
		if p.Signoff.OK || p.Reduced == nil || p.Signoff.Reduced != p.Reduced.Review.Decision {
			t.Errorf("%s: both verdicts must be shown and neither may sign off: %+v", strategy, p.Signoff)
		}
	}
}

// The same through a generated schedule and a second real bug, for every strategy.
func TestAnotherBugBehindTheReduction(t *testing.T) {
	r := lab.Generate("disk-failure", 56)
	seen := false
	for _, strategy := range review.Strategies {
		p := ask(t, "review", map[string]any{"recipe": r, "baseline": "early", "candidate": "lost-write", "reduce": true, "strategy": strategy}).(Pairing)
		if p.Review.Decision != review.StillFailing || p.Signoff.OK {
			t.Errorf("%s: %s, sign off %v", strategy, p.Review.Decision, p.Signoff.OK)
		}
		seen = seen || p.Reduced != nil && p.Reduced.Review.Decision == review.Fixed
	}
	if !seen {
		t.Error("no strategy lost the evidence, so this test shows nothing")
	}
}

func TestSignOffNeedsBothCases(t *testing.T) {
	is := func(d string) *review.Review { return &review.Review{Decision: d} }
	for _, c := range []struct {
		full, small *review.Review
		ok          bool
	}{
		{is(review.Fixed), nil, true},
		{is(review.Fixed), is(review.Fixed), true},
		{is(review.Fixed), is(review.Stalled), false},
		{is(review.Different), is(review.Fixed), false},
		{is(review.Different), nil, false},
		{is(review.Infrastructure), is(review.Fixed), false},
	} {
		if s := review.SignOff(c.full, c.small); s.OK != c.ok || s.Text == "" {
			t.Errorf("%+v", s)
		}
	}
}
