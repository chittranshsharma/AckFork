package review

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"ackfork/lab"
	"ackfork/target"
)

// A failed control must survive the removal of the stored review.
func TestCaseWithoutItsReviewIsNoFix(t *testing.T) {
	v := Compare(lab.Generate("isolated-leader", 409), policy("early"), fails(policy("safe")))
	if v.Decision != ControlFailed {
		t.Fatal(v.Decision, v.Reasons)
	}
	for _, c := range []struct {
		v    *Review
		re   bool
		want string
	}{{v, false, Inconclusive}, {Compare(recipe(t, "last-seat"), policy("early"), policy("safe")), false, Inconclusive}, {Compare(recipe(t, "last-seat"), policy("early"), policy("safe")), true, Fixed}} {
		k := NewCase(c.v, nil, nil)
		k.Review = nil
		b, _ := json.Marshal(k)
		if x := VerifyCase(b, c.re); x.Decision != c.want {
			t.Errorf("replay %v: %s, want %s", c.re, x.Decision, c.want)
		}
	}
}

// fails makes a runner go wrong on the control with another seed.
func fails(r Runner) Runner {
	first := int64(-1)
	return fake{Runner: r, post: func(t *lab.Trace) {
		if first < 0 {
			first = t.Recipe.Seed
		}
		if t.Recipe.Seed != first {
			t.Converged = false
		}
	}}
}

// The candidate removes the stale read and still answers before anything is
// committed. The trace shows it, so the review must not call it a fix.
func TestUnsupportedAnswerIsNoFix(t *testing.T) {
	v := Compare(recipe(t, "stale-read"), policy("stale"), policy("early"))
	if v.Decision == Fixed {
		t.Fatalf("%+v", v.Candidate.Landmarks)
	}
	if !strings.Contains(strings.Join(v.Reasons, " "), "no commit") {
		t.Fatal(v.Reasons)
	}
}

// JavaScript reads only the exact key. Go takes any case, and the last one wins.
func TestCaseWithTwoSpellingsOfAKey(t *testing.T) {
	v := Compare(recipe(t, "last-seat"), policy("early"), policy("silent"))
	b, _ := json.Marshal(NewCase(v, nil, nil))
	f := *v
	f.Decision = Fixed
	j, _ := json.Marshal(f)
	bad := strings.Replace(string(b), `"review":`, `"review":`+string(j)+`,"Review":`, 1)
	if x := VerifyCase([]byte(bad), true); x.Status == "verified" {
		t.Fatal("verified")
	}
}

func skippedNeighbor() lab.Recipe {
	r := lab.Generate("mixed", 6)
	r.Actions = append(r.Actions, lab.Action{ID: "arm", At: 1700, Kind: "crash", Node: 2, Point: "after-flush"},
		lab.Action{ID: "poke", At: 1705, Kind: "campaign", Node: 1}, lab.Action{ID: "stop", At: 1730, Kind: "campaign", Node: 2},
		lab.Action{ID: "back", At: 1760, Kind: "restart", Node: 2})
	return r
}

// The exported test refuses a control whose inputs were skipped. So must the review.
func TestControlNeedsItsInputs(t *testing.T) {
	if v := Compare(skippedNeighbor(), policy("early"), policy("safe")); v.Decision != ControlFailed {
		t.Fatal(v.Decision, v.Controls)
	}
}

func TestExportRefusesWhatItsTestWouldFail(t *testing.T) {
	r, b, c := recipe(t, "needs-heal"), policy("early"), policy("safe")
	full := Compare(r, b, c)
	d := Reduce(r, b, c, BaselineOnly, Limits{Calls: 600})
	if _, err := Export("lost-heal", full, Compare(d.Reduced, b, c)); err == nil {
		t.Error("exported a reduced case on which the fix stalls")
	}
	for _, name := range []string{"con", "nul", "com1"} { // Windows and the go command reserve these
		if _, err := Export(name, full, nil); err == nil {
			t.Errorf("exported as %q", name)
		}
	}
	mine := *full
	side := *full.Candidate
	side.Build.ID = "my-fix"
	mine.Candidate = &side
	x, err := Export("mine", &mine, nil)
	if err != nil {
		t.Fatal(err)
	}
	root, _ := ModuleRoot()
	if _, err := x.Verify(root); err == nil || !strings.Contains(err.Error(), "builds/my-fix") {
		t.Errorf("a build without source here: %v", err)
	}
}

// Two buyers may use one request ID. Both must be answered in time.
func TestDeadlineCoversEveryClaim(t *testing.T) {
	r := recipe(t, "last-seat")
	ask := func(id, who string, at int) lab.Action {
		return lab.Action{ID: id, At: at, Kind: "request", Node: 1, Client: who, Op: "reserve", Buyer: who, Request: "r"}
	}
	r.Actions = []lab.Action{{ID: "e", At: 10, Kind: "campaign", Node: 1}, ask("one", "asha", 200),
		{ID: "cut", At: 300, Kind: "partition", Groups: [][]int{{1}, {2}, {3}}}, ask("two", "kabir", 310), {ID: "heal", At: 1000, Kind: "heal"}}
	r.Expect = lab.Expect{Deadline: 400, Resolve: []string{"r"}, Confirmed: 1}
	tr, err := lab.Run(r, lab.Safe{})
	if err != nil {
		t.Fatal(err)
	}
	if s := Judge(Build{}, tr); s.Progress.Status != "failed" {
		t.Fatalf("%+v", s.Progress)
	}
}

// script stands in for a broken build.
func script(t *testing.T, body string) *Process {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell script")
	}
	info, _ := json.Marshal(target.Info{Protocol: target.Protocol, Recipe: lab.RecipeSchema, Trace: lab.TraceSchema, Label: "fake"})
	path := filepath.Join(t.TempDir(), "b.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nif [ \"$1\" = describe ]; then echo '"+string(info)+"'; exit 0; fi\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := OpenProcess("fake", path)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBuildOutputIsLimited(t *testing.T) {
	p := script(t, "head -c 80000000 /dev/zero")
	if _, err := p.Run(recipe(t, "last-seat")); err == nil || !strings.Contains(err.Error(), "too much output") {
		t.Fatalf("%.200v", err)
	}
	// A chatty build is not a broken one.
	good, _ := lab.Run(recipe(t, "last-seat"), lab.Safe{})
	b, _ := json.Marshal(good)
	path := filepath.Join(t.TempDir(), "trace.json")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := script(t, "head -c 9000 /dev/zero >&2; cat "+path).Run(recipe(t, "last-seat")); err != nil {
		t.Fatalf("%.200v", err)
	}
}

func TestTimeLimitHoldsWhenAChildKeepsThePipe(t *testing.T) {
	p := script(t, "sleep 20\necho x")
	p.wait = 200 * time.Millisecond
	start := time.Now()
	if _, err := p.Run(recipe(t, "last-seat")); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("a 200 ms limit took %v", took)
	}
}

// The local server answers two requests at once. Run with -race.
func TestRegistryServesTwoRequestsAtOnce(t *testing.T) {
	g := builds(t)
	fresh := &Registry{Paths: g.Paths, open: map[string]*Process{}} // as read from disk, nothing opened yet
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); fresh.List() }()
	}
	wg.Wait()
}
