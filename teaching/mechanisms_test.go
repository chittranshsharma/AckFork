package teaching_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"testing"

	"ackfork/history"
	"ackfork/lab"
	"ackfork/review"
	"ackfork/teaching"
)

var update = flag.Bool("update", false, "write the raw observations and checker output again")

const evidence = "../docs/evidence/v2/mechanisms/"

func judged(t testing.TB, r lab.Recipe, policy string) (review.Side, *lab.Trace) {
	t.Helper()
	x, err := lab.Run(r, teaching.All[policy])
	if err != nil {
		t.Fatal(err)
	}
	return review.Judge(review.Build{}, x), x
}

// witness is written by hand from the scenario, not from checker output.
var witness = map[string]struct {
	requests []string // whose requests show the failure
	told     []string // what those clients were told, in order, without "ask another node"
}{
	"retry-after-restart": {[]string{"req-asha", "final-read"}, []string{"timeout", "occupied asha", "owned asha"}},
	"late-answer":         {[]string{"req-asha"}, []string{"timeout", "occupied asha", "confirmed asha"}},
	"second-buyer":        {[]string{"req-kabir"}, []string{"confirmed asha"}},
	"lagging-replica":     {[]string{"req-asha", "req-kabir"}, []string{"confirmed asha", "confirmed kabir"}},
	"disk-failure":        {[]string{"req-asha", "req-kabir"}, []string{"confirmed asha", "confirmed kabir"}},
	"leader-change":       {[]string{"req-asha", "final-read"}, nil},
}

func without(r lab.Recipe, m teaching.Mechanism) lab.Recipe {
	r.Actions = slices.DeleteFunc(slices.Clone(r.Actions), func(a lab.Action) bool { return slices.Contains(m.Without, a.ID) })
	if slices.Contains(m.Without, teaching.Snapshots) {
		r.SnapshotEvery = 0
	}
	r.Expect.Resolve = slices.DeleteFunc(slices.Clone(r.Expect.Resolve), func(q string) bool {
		return !slices.ContainsFunc(r.Actions, func(a lab.Action) bool { return a.Request == q })
	})
	return r
}

func TestMechanisms(t *testing.T) {
	for _, m := range teaching.Mechanisms {
		t.Run(m.Scenario, func(t *testing.T) {
			r, ok := lab.Scenario(m.Scenario)
			if !ok {
				t.Fatal("no such scenario")
			}
			bad, trace := judged(t, r, m.Policy)
			f := bad.Failure()
			if f == nil || f.Rule != m.Rule {
				t.Fatalf("want %s, got %q", m.Rule, bad.Problem())
			}
			w := witness[m.Scenario]
			for _, q := range f.Requests {
				if !slices.Contains(w.requests, q) {
					t.Errorf("the finding names %s, which is not part of the failure", q)
				}
			}
			if !slices.Contains(f.Requests, w.requests[0]) {
				t.Errorf("the finding %v leaves out %s", f.Requests, w.requests[0])
			}
			var told []string
			for _, x := range trace.History.Rows {
				if x.Type == "observe" && x.Result != "retry" && slices.Contains(w.requests, x.Request) {
					s := x.Result
					if x.Owner != "" {
						s += " " + x.Owner
					}
					told = append(told, s)
				}
			}
			if w.told != nil && !reflect.DeepEqual(told, w.told) {
				t.Errorf("clients were told %q, expected %q", told, w.told)
			}
			if good, _ := judged(t, r, "safe"); good.Problem() != "" {
				t.Errorf("the correct version: %s", good.Problem())
			}
			if calm, _ := judged(t, without(r, m), m.Policy); calm.Problem() != "" {
				t.Errorf("without %v it still fails: %s", m.Without, calm.Problem())
			}
			if v := review.Compare(r, review.InProcess{Who: teaching.All[m.Policy]}, review.InProcess{Who: lab.Safe{}}); v.Decision != review.Fixed {
				t.Errorf("review says %s: %v", v.Decision, v.Reasons)
			}

			// The recording alone decides everything except the deadline, which is
			// not in it. There the audit has to say that it does not know.
			var raw bytes.Buffer
			if err := history.Encode(&raw, &trace.History); err != nil {
				t.Fatal(err)
			}
			audit := history.AuditBytes(raw.Bytes())
			want := "violation"
			if m.Rule == review.Stranded {
				want = "inconclusive"
			}
			if audit.Status != want {
				t.Errorf("the recording alone is %s, expected %s", audit.Status, want)
			}
			if want == "inconclusive" && len(audit.Unresolved) == 0 {
				t.Error("an inconclusive audit has to name the open request")
			}

			keep(t, m.Scenario+".jsonl", raw.Bytes())
			out, err := json.MarshalIndent(map[string]any{"mechanism": m, "recipe": r, "finding": f, "problem": bad.Problem(), "auditOfTheRecordingAlone": audit, "correctVersion": "no problem found"}, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			keep(t, m.Scenario+".json", append(out, '\n'))
		})
	}
}

func keep(t *testing.T, name string, b []byte) {
	t.Helper()
	if *update {
		if err := os.WriteFile(evidence+name, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old, err := os.ReadFile(evidence + name)
	if err != nil || !bytes.Equal(bytes.ReplaceAll(old, []byte("\r\n"), []byte("\n")), b) {
		t.Errorf("%s is not what this build produces (%v). If that is intended: go test ./teaching -update", name, err)
	}
}

// Generated schedules reach every fault often, and never accuse the correct
// version, whatever is done to its recording.
func TestGeneratedFamilies(t *testing.T) {
	seeds := int64(150)
	if testing.Short() {
		seeds = 30
	}
	for _, m := range teaching.Mechanisms {
		if m.Scenario == "late-answer" {
			continue // same fault and family as the one before
		}
		t.Run(m.Family, func(t *testing.T) {
			t.Parallel()
			hit, variants := 0, 0
			for seed := int64(1); seed <= seeds; seed++ {
				r := lab.Generate(m.Family, seed)
				if err := r.Validate(); err != nil {
					t.Fatal(err)
				}
				if bad, _ := judged(t, r, m.Policy); bad.Failure() != nil {
					hit++
				}
				good, trace := judged(t, r, "safe")
				if good.Failure() != nil || good.Invariants.Status != "passed" {
					t.Fatalf("seed %d: the correct version is accused: %s", seed, good.Problem())
				}
				variants += alarms(t, seed, trace)
			}
			if hit < int(seeds)/10 || hit == int(seeds) {
				t.Errorf("%d of %d schedules fail. A useful family fails sometimes.", hit, seeds)
			}
			t.Logf("%s: %d of %d schedules fail, 0 of %d altered legal recordings were accused", m.Policy, hit, seeds, variants)
		})
	}
}

// alarms damages a legal recording in ways that happen in practice. Nothing
// here may turn into a violation.
func alarms(t *testing.T, seed int64, trace *lab.Trace) int {
	rng := rand.New(rand.NewPCG(uint64(seed), 7))
	n := 0
	never := func(what string, f history.File) {
		n++
		var b bytes.Buffer
		if err := history.Encode(&b, &f); err != nil {
			t.Fatal(err)
		}
		if x := history.AuditBytes(b.Bytes()); x.Status == "violation" || x.Status == "tool-error" {
			t.Fatalf("seed %d, %s: %s %s %+v\n%s", seed, what, x.Status, x.Error, x.Findings, b.String())
		}
	}
	rows := trace.History.Rows
	for i, r := range rows { // a missing answer, with and without a matching end record
		if r.Type != "observe" {
			continue
		}
		f := trace.History
		f.Rows = slices.Delete(slices.Clone(rows), i, i+1)
		never(fmt.Sprintf("without %s", r.ID), f)
		f.EndCount = len(f.Rows)
		never(fmt.Sprintf("without %s, unnoticed", r.ID), f)
	}
	f := trace.History // lines in any order, numbers intact
	f.Rows = slices.Clone(rows)
	rng.Shuffle(len(f.Rows), func(i, j int) { f.Rows[i], f.Rows[j] = f.Rows[j], f.Rows[i] })
	never("shuffled lines", f)
	f = trace.History // numbers from clocks that disagree, declared as no order
	f.Envelope.Ordering.Source = history.OrderNone
	f.Rows = slices.Clone(rows)
	for i := range f.Rows {
		f.Rows[i].Ord = 1 + rng.Int64N(1_000_000)
	}
	never("untrusted clocks", f)
	return n
}

// No checker may learn which version it looks at.
func TestVerdictsDoNotReadTheFault(t *testing.T) {
	for _, m := range teaching.Mechanisms {
		r, _ := lab.Scenario(m.Scenario)
		a, trace := judged(t, r, m.Policy)
		trace.Policy = "safe"
		b := review.Judge(review.Build{}, trace)
		if a.Problem() != b.Problem() {
			t.Errorf("%s: the verdict changed with the label", m.Scenario)
		}
	}
}
