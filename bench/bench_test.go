package bench

import (
	"os"
	"path/filepath"
	"testing"

	"ackfork/lab"
	"ackfork/teaching"
)

func TestSweepResumesAndAddsUp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	first, err := Sweep(path, 1, 6, []string{"safe", "early"}, lab.Profiles)
	if err != nil {
		t.Fatal(err)
	}
	want := 6 * len(lab.Profiles) * 2
	if first.Ran != want {
		t.Fatalf("ran %d of %d", first.Ran, want)
	}
	n := 0
	for _, x := range first.Totals {
		if x.Attempted != x.Legal+x.Violations+x.Inconclusive+x.Errors {
			t.Fatalf("denominator does not reconcile: %+v", x)
		}
		if x.Policy == "safe" && x.Legal != x.Attempted || x.Invariants > 0 {
			t.Fatalf("%+v", x)
		}
		n += x.Violations
	}
	if n == 0 {
		t.Fatal("the negative control found nothing")
	}
	// Interrupt: drop some rows and leave half a line.
	b, _ := os.ReadFile(path)
	if err := os.WriteFile(path, b[:len(b)*2/3], 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := Sweep(path, 1, 6, []string{"safe", "early"}, lab.Profiles)
	if err != nil {
		t.Fatal(err)
	}
	if again.Resumed == 0 || again.Ran == 0 || again.Ran+again.Resumed != want {
		t.Fatalf("ran %d resumed %d", again.Ran, again.Resumed)
	}
	for i := range first.Totals {
		a, b := first.Totals[i], again.Totals[i]
		if a.Legal != b.Legal || a.Violations != b.Violations || a.Events != b.Events {
			t.Fatalf("resuming changed the result: %+v %+v", a, b)
		}
	}
}

func TestFullProcessMatchesEveryCorpusTruth(t *testing.T) {
	vs, err := Classify()
	if err != nil {
		t.Fatal(err)
	}
	weaker := 0
	for _, v := range vs {
		if v.Full != v.Truth {
			t.Errorf("%s: %s", v.Case, v.Decision)
		}
		if v.Checker != v.Truth {
			weaker++
		}
	}
	if weaker == 0 {
		t.Error("the corpus no longer separates checking from reviewing")
	}
}

func TestExploreFindsAReplayableFailure(t *testing.T) {
	safe, err := Explore("last-seat", "safe", 230, 6)
	if err != nil || safe.Runs != 64 || safe.Status["legal"] != 64 {
		t.Fatalf("%+v %v", safe, err)
	}
	bad, err := Explore("no-fault", "early", 230, 12)
	if err != nil || bad.Example == nil {
		t.Fatalf("%+v %v", bad, err)
	}
	r := one(Row{Profile: "normal", Seed: 1, Policy: "safe"})
	if r.Status != "legal" {
		t.Fatalf("%+v", r)
	}
	tr, err := lab.Run(*bad.Example, teaching.Early{})
	if err != nil {
		t.Fatal(err)
	}
	owners := map[string]bool{}
	for _, x := range tr.Replies() {
		if x.Result == "confirmed" {
			owners[x.Owner] = true
		}
	}
	if len(owners) != 2 {
		t.Fatalf("the replayed recipe confirmed %v", owners)
	}
}
