package lab

import (
	"strconv"
	"strings"
	"testing"

	"ackfork/history"
	"ackfork/raft"
)

// disks runs a recipe until stop and returns what reached each disk.
func disks(t *testing.T, r Recipe, stop int) []raft.Durable {
	t.Helper()
	d := make([]raft.Durable, r.Nodes)
	if _, err := RunWith(r, Safe{}, Options{StopAt: stop, Save: func(n int, p raft.Persist) error { d[n-1] = d[n-1].With(p); return nil }}); err != nil {
		t.Fatal(err)
	}
	return d
}

// A correct engine restarted from its own disks must not be accused.
func TestRestartFromDisksRaisesNoFalseViolation(t *testing.T) {
	bad := map[string]int{}
	runs := 0
	for _, p := range Profiles {
		for seed := int64(1); seed <= 12; seed++ {
			r := Generate(p, seed)
			for _, stop := range []int{400, 700, 1000, 1500} {
				d := disks(t, r, stop)
				next := Generate("normal", seed+1)
				tr, err := RunWith(next, Safe{}, Options{Boot: d})
				runs++
				if err != nil {
					t.Fatalf("%s stop %d: %v", r.Name, stop, err)
				}
				for _, v := range tr.Violations {
					if bad[v.Invariant]++; bad[v.Invariant] == 1 {
						t.Errorf("%s stop %d, then %s: %s: %s", r.Name, stop, next.Name, v.Invariant, v.Text)
					}
				}
			}
		}
	}
	t.Logf("%d restarts, false violations %v", runs, bad)
}

// The view of a machine holding two resources must not depend on map order.
func TestViewOwnerIsDeterministic(t *testing.T) {
	r, _ := Scenario("no-fault")
	d := disks(t, r, 0)
	r.Resource = "show-02/B1"
	r.Actions = []Action{r.Actions[0], claim(700, "mira", 1)}
	r.Expect = Expect{Deadline: 1900, Resolve: []string{"req-mira"}, Confirmed: 1}
	seen := map[string]int{}
	for i := 0; i < 20; i++ {
		tr, err := RunWith(r, Safe{}, Options{Boot: d})
		if err != nil {
			t.Fatal(err)
		}
		seen[tr.Digest]++
	}
	if len(seen) != 1 {
		t.Errorf("%d digests for one input", len(seen))
	}
}

// The run starts from disks compacted to entry 10. Entry 12 commits in term 1.
// A leader of term 2 without it must be reported.
func TestLeaderCompletenessAfterCompactedBoot(t *testing.T) {
	r, _ := Scenario("no-fault")
	d := raft.Durable{Term: 1, Snap: raft.Snapshot{Index: 10, Term: 1}}
	s, err := NewSim(r, Safe{}, Options{Boot: []raft.Durable{d, d, d}})
	if err != nil {
		t.Fatal(err)
	}
	a, b := &s.hosts[1], &s.hosts[2]
	for i := 11; i <= 12; i++ {
		a.raft.Log = append(a.raft.Log, raft.Entry{Index: i, Term: 1, Cmd: raft.Command{Kind: "noop"}})
	}
	a.disk.Log, s.hosts[3].disk.Log = a.raft.Log, a.raft.Log
	s.watch.committed(s, 1, 12, 1)
	b.raft.Term = 2
	s.watch.elected(s, 2, 2)
	for _, v := range s.t.Violations {
		if strings.Contains(v.Invariant, "leader completeness") {
			return
		}
	}
	t.Fatalf("no report for a leader without entries 11 and 12: %+v", s.t.Violations)
}

// A replica whose store differs from the others must be reported, even though
// every log entry matches.
func TestDivergedMachineIsReported(t *testing.T) {
	r, _ := Scenario("no-fault")
	s, err := NewSim(r, Safe{}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for s.Step() && s.now < 600 { // Asha's claim is applied everywhere, Kabir's is still to come
	}
	s.hosts[2].raft.Machine = raft.Machine{Seats: map[string]string{Seat: "mira"}, Done: map[string]raft.Saved{}}
	tr, err := s.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.Violations) == 0 {
		t.Fatalf("B sold the seat to someone else, converged %v, and no invariant was reported", tr.Converged)
	}
}

// A correct build started on disks that already hold a sale must not be reported
// as breaking its contract: the recording does not contain the earlier run.
func TestSecondRunOnTheSameDisksIsNotAViolation(t *testing.T) {
	d := make([]raft.Durable, 3)
	save := func(n int, p raft.Persist) error { d[n-1] = d[n-1].With(p); return nil }
	for i, name := range []string{"last-seat", "no-fault"} {
		r, _ := Scenario(name)
		tr, err := RunWith(r, Safe{}, Options{Boot: append([]raft.Durable(nil), d...), Save: save})
		if err != nil {
			t.Fatal(err)
		}
		a := history.Audit(&tr.History)
		if a.Status == "violation" || i == 0 && a.Status != "legal" {
			t.Fatalf("run %d, %s: %s %+v", i+1, name, a.Status, a.Findings)
		}
	}
}

// A small recipe must not fill memory with copies of long logs.
func TestRecordedLogsAreBounded(t *testing.T) {
	r, _ := Scenario("no-fault")
	r.Horizon, r.Nodes = MaxHorizon, 5
	r.Retry = Retry{Timeout: 100, Backoff: 0, MaxAttempts: 50}
	r.Actions = []Action{{ID: "e", At: 1, Kind: "campaign", Node: 1}, {ID: "c4", At: 100, Kind: "crash", Node: 4}, {ID: "c5", At: 100, Kind: "crash", Node: 5}}
	for i := 0; i < 196; i++ {
		b := "b" + strconv.Itoa(i)
		r.Actions = append(r.Actions, Action{ID: b, At: 200 + i, Kind: "request", Node: 1, Client: b, Op: "reserve", Buyer: b, Request: b})
	}
	r.Expect = Expect{Deadline: MaxHorizon - 1, Resolve: []string{}}
	tr, err := Run(r, Safe{})
	if err != nil {
		t.Fatal(err)
	}
	cells := 0
	for _, e := range tr.Events {
		if e.View != nil && e.View.Log != nil {
			cells += len(*e.View.Log)
		}
	}
	if cells > MaxCells+1000 || !tr.Truncated {
		t.Fatalf("%d log cells recorded, truncated %v", cells, tr.Truncated)
	}
}
