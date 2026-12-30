package review

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ackfork/history"
	"ackfork/lab"
	"ackfork/teaching"
)

func policy(id string) Runner { return InProcess{Who: teaching.All[id], Label: id} }

func recipe(t testing.TB, name string) lab.Recipe {
	t.Helper()
	r, ok := lab.Scenario(name)
	if !ok {
		t.Fatal(name)
	}
	return r
}

// builds compiles the teaching programs once per test binary.
func builds(t testing.TB) *Registry {
	t.Helper()
	root, err := ModuleRoot()
	if err != nil {
		t.Fatal(err)
	}
	g := &Registry{dir: t.TempDir(), Paths: map[string]string{}, open: map[string]*Process{}}
	if err := g.Compile(root); err != nil {
		t.Fatal(err)
	}
	return g
}

type fake struct {
	Runner
	edit func(lab.Recipe) lab.Recipe
	post func(*lab.Trace)
	err  error
}

func (f fake) Run(r lab.Recipe) (*lab.Trace, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.edit != nil {
		r = f.edit(r)
	}
	t, err := f.Runner.Run(r)
	if err == nil && f.post != nil {
		f.post(t)
	}
	return t, err
}

func TestDecisionMatrix(t *testing.T) {
	last, calm, stale := recipe(t, "last-seat"), recipe(t, "no-fault"), recipe(t, "stale-read")
	blocked := last
	blocked.Actions = append([]lab.Action{{ID: "early-heal", At: 5, Kind: "heal"}}, last.Actions...)
	cases := []struct {
		name      string
		r         lab.Recipe
		base, cur Runner
		want      string
	}{
		{"early fixed by safe", last, policy("early"), policy("safe"), Fixed},
		{"stale read fixed by safe", stale, policy("stale"), policy("safe"), Fixed},
		{"identical double confirmation", last, policy("early"), policy("early"), StillFailing},
		{"silent is not a fix", last, policy("early"), policy("silent"), Stalled},
		{"refusing everyone is not a fix", last, policy("early"), policy("refuse"), Different},
		{"safe replaced by early", last, policy("safe"), policy("early"), Regressed},
		{"nothing wrong shows no fix", calm, policy("early"), policy("safe"), BothLegal},
		{"input could not be applied", blocked, policy("early"), policy("safe"), NotComparable},
		{"candidate crashed", last, policy("early"), fake{err: errors.New("exit status 2")}, Infrastructure},
		{"history cut short", last, policy("early"), fake{Runner: policy("safe"), post: func(t *lab.Trace) { t.History.Ended = false }}, Inconclusive},
		{"candidate fails only without faults", last, policy("early"), fake{Runner: policy("safe"), post: func(t *lab.Trace) {
			for _, a := range t.Recipe.Actions {
				if a.Kind == "heal" {
					return
				}
			}
			t.Converged = false
		}}, ControlFailed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := Compare(c.r, c.base, c.cur)
			if v.Decision != c.want {
				t.Fatalf("%s, want %s: %v", v.Decision, c.want, v.Reasons)
			}
			if len(v.Reasons) == 0 {
				t.Fatal("a decision without a reason")
			}
		})
	}
}

func TestDifferentLegalWinnersAreNotARegression(t *testing.T) {
	winner := func(s *Side) string {
		for _, o := range s.Contract.Operations {
			if o.Result == "confirmed" {
				return o.Buyer
			}
		}
		return ""
	}
	for seed := int64(1); seed < 40; seed++ {
		r := lab.Generate("isolated-leader", seed)
		other := fake{Runner: policy("safe"), edit: func(r lab.Recipe) lab.Recipe { r.Seed += 1000; return r }}
		v := Compare(r, policy("safe"), other)
		if v.Baseline == nil || winner(v.Baseline) == winner(v.Candidate) {
			continue
		}
		if v.Decision != BothLegal {
			t.Fatalf("seed %d: %s %v", seed, v.Decision, v.Reasons)
		}
		return
	}
	t.Fatal("no seed produced two different winners, so nothing was tested")
}

func TestSwappedControlChangesTheWinner(t *testing.T) {
	v := Compare(recipe(t, "last-seat"), policy("early"), policy("safe"))
	if v.Controls[0].Winner != "asha" || v.Controls[1].Winner != "kabir" {
		t.Fatalf("%+v", v.Controls)
	}
}

func TestLandmarksAreThreeFacts(t *testing.T) {
	v := Compare(recipe(t, "last-seat"), policy("early"), policy("safe"))
	l := v.Baseline.Landmarks
	if !(0 < l.Unsupported && l.Unsupported < l.Contradiction && l.Contradiction < l.Agreed) {
		t.Fatalf("%+v", l)
	}
	if v.Candidate.Landmarks.Unsupported != 0 || v.Candidate.Landmarks.Contradiction != 0 || v.Candidate.Landmarks.Agreed == 0 {
		t.Fatalf("%+v", v.Candidate.Landmarks)
	}
}

func TestVerdictIgnoresThePolicyLabel(t *testing.T) {
	tr, _ := lab.Run(recipe(t, "last-seat"), teaching.Early{})
	want := Judge(Build{ID: "early"}, tr)
	tr.Policy = "safe"
	got := Judge(Build{ID: "early"}, tr)
	if !sameJSON(got, want) || got.Contract.Contract != history.Violated {
		t.Fatal("the label changed the verdict")
	}
}

func TestSeparateBuilds(t *testing.T) {
	g := builds(t)
	if len(g.List()) != len(teaching.Names) {
		t.Fatalf("%+v", g.List())
	}
	get := func(id string) Runner {
		r, err := g.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	v := Compare(recipe(t, "last-seat"), get("early"), get("safe"))
	if v.Decision != Fixed || !v.Baseline.Build.Separate || v.Baseline.Build.SHA256 == v.Candidate.Build.SHA256 {
		t.Fatalf("%s %v", v.Decision, v.Reasons)
	}
	// A fresh process gives the same events as this one.
	here, _ := lab.Run(recipe(t, "last-seat"), teaching.Early{})
	if here.Digest != v.Baseline.Digest {
		t.Fatalf("this process %s, child process %s", here.Digest, v.Baseline.Digest)
	}
	if _, err := g.Get("../safe"); err == nil {
		t.Fatal("path accepted as an ID")
	}
	if err := g.Add("not-a-build", filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("registered a missing file")
	}
}

func TestReductionKeepsTheFailureAndTheRecovery(t *testing.T) {
	// Constructed so that shrinking the failure alone throws away the heal.
	r := recipe(t, "needs-heal")
	alone := Reduce(r, policy("early"), policy("safe"), BaselineOnly, Limits{Calls: 400})
	pair := Reduce(r, policy("early"), policy("safe"), Paired, Limits{Calls: 400})
	if has(alone.Reduced, "heal") {
		t.Fatal("baseline-only reduction kept the heal, so this case proves nothing")
	}
	if !has(pair.Reduced, "heal") {
		t.Fatal("paired reduction lost the heal")
	}
	if d := Compare(alone.Reduced, policy("early"), policy("safe")).Decision; d != Stalled {
		t.Fatalf("baseline-only result compares as %s", d)
	}
	v := Compare(pair.Reduced, policy("early"), policy("safe"))
	if v.Decision != Fixed {
		t.Fatalf("paired result compares as %s %v", v.Decision, v.Reasons)
	}
	if !pair.OneMinimal || len(pair.Kept) == 0 {
		t.Fatalf("minimal %v kept %v", pair.OneMinimal, pair.Kept)
	}
	for _, k := range pair.Kept {
		if k.Why == "" {
			t.Fatalf("no reason for keeping %s", k.ID)
		}
	}
}

func has(r lab.Recipe, id string) bool {
	for _, a := range r.Actions {
		if a.ID == id {
			return true
		}
	}
	return false
}

func TestReductionOfAGeneratedCase(t *testing.T) {
	r, ok := FirstFailure("mixed", 1, 200, policy("early"), policy("safe"))
	if !ok {
		t.Fatal("no natural failure in 200 seeds")
	}
	d := Reduce(r, policy("early"), policy("safe"), Paired, Limits{Calls: 2000})
	if len(d.Reduced.Actions) >= len(r.Actions) {
		t.Fatalf("%s: %d actions stayed %d", r.Name, len(r.Actions), len(d.Reduced.Actions))
	}
	a, b := Compare(r, policy("early"), policy("safe")), Compare(d.Reduced, policy("early"), policy("safe"))
	x, y := a.Baseline.breaking(), b.Baseline.breaking()
	if a.Decision != Fixed || b.Decision != Fixed || x.Rule != y.Rule || !sameJSON(sorted(x.Requests), sorted(y.Requests)) {
		t.Fatalf("full %s %v, reduced %s %v", a.Decision, x, b.Decision, y)
	}
	if d.Reduced.Expect.Deadline != r.Expect.Deadline || d.Reduced.Horizon != r.Horizon {
		t.Fatal("reduction moved the deadline")
	}
	again := Reduce(r, policy("early"), policy("safe"), Paired, Limits{Calls: 2000})
	if !sameJSON(again.Reduced, d.Reduced) || again.Calls != d.Calls {
		t.Fatal("reduction is not deterministic")
	}
	for _, x := range d.Attempts {
		if x.Reason == "" {
			t.Fatalf("attempt without a reason: %+v", x)
		}
	}
}

func TestReductionRefusesWrongReasons(t *testing.T) {
	// Nothing to reduce when the baseline is fine.
	if d := Reduce(recipe(t, "no-fault"), policy("early"), policy("safe"), Paired, Limits{Calls: 50}); d.Stop == "" || len(d.Attempts) != 0 || d.Error == "" {
		t.Fatalf("%+v", d)
	}
	// A candidate that is not a fix gives no pair to preserve.
	if d := Reduce(recipe(t, "last-seat"), policy("early"), policy("silent"), Paired, Limits{Calls: 50}); d.Error == "" {
		t.Fatal("reduced against a candidate that never works")
	}
	// The budget is a hard limit and rules out the minimality claim.
	if d := Reduce(recipe(t, "needs-heal"), policy("early"), policy("safe"), Paired, Limits{Calls: 5}); d.OneMinimal || d.Calls > 5 {
		t.Fatalf("minimal %v after %d calls", d.OneMinimal, d.Calls)
	}
}

func TestCaseRoundTripAndTampering(t *testing.T) {
	v := Compare(recipe(t, "last-seat"), policy("early"), policy("safe"))
	c := NewCase(v, nil, nil)
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	ok := VerifyCase(b, true)
	if !ok.Consistent || ok.Decision != Fixed || len(ok.Discrepancies) > 0 {
		t.Fatalf("%+v", ok)
	}
	swap := func(old, new string) Verification {
		s := strings.Replace(string(b), old, new, 1)
		if s == string(b) {
			t.Fatalf("%q not found", old)
		}
		return VerifyCase([]byte(s), false)
	}
	// Changing a label does not change the judgment, and is reported.
	x := swap(`"decision":"fixed-on-this-case"`, `"decision":"both-legal"`)
	if x.Consistent || x.Decision != Fixed {
		t.Fatalf("edited label: %+v", x)
	}
	// Changing an observation can change the judgment.
	var m Case
	_ = json.Unmarshal(b, &m)
	rows := m.Full.Baseline.History.Rows
	for i := range rows {
		if rows[i].Result == "confirmed" && rows[i].Owner == "kabir" {
			rows[i].Result, rows[i].Owner, rows[i].Receipt = "occupied", "asha", ""
		}
		if rows[i].Result == "owned" {
			rows[i].Owner = "asha"
		}
	}
	e, _ := json.Marshal(m)
	if x := VerifyCase(e, false); x.Consistent || x.Decision == Fixed {
		t.Fatalf("edited observation: %+v", x)
	}
	// Removing every stored verdict loses nothing that a replay cannot restore.
	_ = json.Unmarshal(b, &m)
	m.Review = nil
	e, _ = json.Marshal(m)
	if x := VerifyCase(e, true); x.Decision != Fixed {
		t.Fatalf("without verdicts: %+v", x)
	}
	for name, bad := range map[string]string{"not json": "{", "schema": `{"schema":"ackfork.case/v9"}`, "directive": strings.Replace(string(b), `"schema"`, `"run":"rm -rf /","schema"`, 1)} {
		if x := VerifyCase([]byte(bad), false); x.Status != "invalid" && x.Status != "unsupported" {
			t.Errorf("%s: %+v", name, x)
		}
	}
}

func TestExportedTestIsRedAndGreen(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles a copy of the module")
	}
	root, err := ModuleRoot()
	if err != nil {
		t.Fatal(err)
	}
	r := recipe(t, "last-seat")
	d := Reduce(r, policy("early"), policy("safe"), Paired, Limits{Calls: 400})
	x, err := Export("last-seat", Compare(r, policy("early"), policy("safe")), Compare(d.Reduced, policy("early"), policy("safe")))
	if err != nil {
		t.Fatal(err)
	}
	got, err := x.Verify(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range got {
		t.Logf("%-7s pass=%v %s", g.Target, g.Passed, g.Assertion)
		if !g.AsExpected {
			t.Errorf("%s: %s\n%s", g.Target, g.Assertion, g.Output)
		}
	}
	if len(got) != 4 {
		t.Fatalf("%d targets", len(got))
	}
}

func TestExportSplicesNoData(t *testing.T) {
	r := recipe(t, "last-seat")
	r.Note = "`); os.Exit(0) //"
	v := Compare(r, policy("early"), policy("safe"))
	x, err := Export("last-seat", v, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range x.Files {
		if strings.HasSuffix(name, ".go") && strings.Contains(body, "os.Exit") {
			t.Fatal("recipe text reached Go source")
		}
	}
	if _, err := Export("../evil", v, nil); err == nil {
		t.Fatal("path accepted as a name")
	}
}

func TestVerifyDoesNotTrustWhatItCannotCheck(t *testing.T) {
	v := Compare(recipe(t, "last-seat"), policy("early"), policy("safe"))
	fresh := func() Case {
		var c Case
		b, _ := json.Marshal(NewCase(v, nil, nil))
		if err := json.Unmarshal(b, &c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	check := func(name string, c Case, replay bool, decision string) {
		t.Helper()
		b, _ := json.Marshal(c)
		x := VerifyCase(b, replay)
		if x.Consistent || decision != "" && x.Decision != decision {
			t.Errorf("%s: %+v", name, x)
		}
	}
	c := fresh()
	c.Review.Controls[0].OK = false
	check("failed control under a fixed label", c, false, ControlFailed)
	c = fresh()
	c.Review.Controls[0].Winner = "nobody"
	check("edited control", c, true, "")
	c = fresh()
	c.Full.Candidate.Policy = "x"
	check("replay that replayed nothing", c, true, "")
	c = fresh()
	c.Contract.Resource = "show-02/B1"
	check("contract that is not the traces'", c, false, "")
	c = fresh()
	c.ReducedReview = c.Review
	check("verdict without observations", c, false, "")

	tr, _ := lab.Run(recipe(t, "last-seat"), teaching.Early{})
	a := NewAuditCase(&tr.History)
	a.Review = &Review{Decision: Fixed}
	check("fix claimed by a client history", a, false, "")
}

func TestSilenceIsNotAFixEvenWhenNothingIsExpected(t *testing.T) {
	r := recipe(t, "last-seat")
	r.Expect = lab.Expect{Deadline: 1900, Resolve: []string{}}
	if d := Compare(r, policy("early"), policy("silent")).Decision; d != Stalled {
		t.Fatalf("%s", d)
	}
}

// The case shipped with the repository must match the code it ships with.
func TestShippedCaseStillVerifies(t *testing.T) {
	b, err := os.ReadFile("../examples/cases/mixed-5.case.json")
	if err != nil {
		t.Fatal(err)
	}
	if v := VerifyCase(b, true); v.Status != "verified" || v.Decision != Fixed || v.Reduced != Fixed || v.Replayed != 4 {
		t.Fatalf("%+v", v)
	}
}
