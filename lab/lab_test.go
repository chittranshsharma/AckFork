package lab_test

import (
	"encoding/json"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"ackfork/history"
	"ackfork/lab"
	"ackfork/teaching"
)

func scenario(t testing.TB, name string) lab.Recipe {
	t.Helper()
	r, ok := lab.Scenario(name)
	if !ok {
		t.Fatalf("no scenario %q", name)
	}
	return r
}

func run(t testing.TB, r lab.Recipe, policy string) *lab.Trace {
	t.Helper()
	tr, err := lab.Run(r, teaching.All[policy])
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.Violations) > 0 {
		t.Fatalf("%s/%s broke protocol invariants: %+v", r.Name, policy, tr.Violations)
	}
	return tr
}

func events(tr *lab.Trace, kind string, node int) (out []lab.Event) {
	for _, e := range tr.Events {
		if e.Kind == kind && (node == 0 || e.Node == node) {
			out = append(out, e)
		}
	}
	return
}

func results(tr *lab.Trace, attemptPrefix string) (out []string) {
	for _, r := range tr.History.Rows {
		if r.Type == "observe" && strings.HasPrefix(r.Attempt, attemptPrefix) {
			out = append(out, r.Result)
		}
	}
	return
}

func confirmed(tr *lab.Trace) (out []lab.Reply) {
	for _, r := range tr.Replies() {
		if r.Result == "confirmed" {
			out = append(out, r)
		}
	}
	return
}

func TestLastSeatDoubleConfirmation(t *testing.T) {
	r := scenario(t, "last-seat")
	early, safe := run(t, r, "early"), run(t, r, "safe")

	a := history.Audit(&early.History)
	if a.Status != "violation" || a.Findings[0].Rule != "double-confirmation" {
		t.Fatalf("early: %s %+v", a.Status, a.Findings)
	}
	rc := confirmed(early)
	if len(rc) != 2 || rc[0].Owner != "asha" || rc[0].Supported || rc[0].Committed != 0 || !reflect.DeepEqual(rc[0].Stored, []int{1}) {
		t.Fatalf("first receipt evidence: %+v", rc)
	}
	if !early.Converged {
		t.Fatal("replicas must agree in the end. That is the point of the example.")
	}

	if s := history.Audit(&safe.History); s.Status != "legal" {
		t.Fatalf("safe: %s %+v", s.Status, s.Findings)
	}
	if rc = confirmed(safe); len(rc) != 1 || !rc[0].Supported || rc[0].Applied == 0 || !safe.Converged {
		t.Fatalf("safe receipts: %+v", rc)
	}
	// Both runs got the same external inputs.
	in := func(tr *lab.Trace) (s []string) {
		for _, e := range tr.Events {
			if e.Action != "" {
				s = append(s, e.Kind+e.Action)
			}
		}
		return
	}
	if !reflect.DeepEqual(in(early), in(safe)) {
		t.Fatal("policies saw different inputs")
	}
}

func TestStaleReadKeepsConsensusGreen(t *testing.T) {
	r := scenario(t, "stale-read")
	a := history.Audit(&run(t, r, "stale").History) // run fails on any protocol violation
	if a.Status != "violation" || a.Findings[0].Rule != "stale-read" {
		t.Fatalf("%s %+v", a.Status, a.Findings)
	}
	if s := history.Audit(&run(t, r, "safe").History); s.Status != "legal" {
		t.Fatalf("safe: %s %+v", s.Status, s.Findings)
	}
}

func TestDeterminism(t *testing.T) {
	for _, r := range append(lab.Scenarios(), lab.Generate("mixed", 1), lab.Generate("reorder", 2)) {
		first := run(t, r, "early").Digest
		old := runtime.GOMAXPROCS(1)
		again := run(t, r, "early").Digest
		runtime.GOMAXPROCS(old)
		if first != again {
			t.Errorf("%s: %s then %s", r.Name, first, again)
		}
	}
}

func TestCheckpointRestoreEqualsFullReplay(t *testing.T) {
	for _, r := range append(lab.Scenarios(), lab.Generate("mixed", 4), lab.Generate("compaction", 3)) {
		want := run(t, r, "early").Digest
		s, err := lab.NewSim(r, teaching.Early{}, lab.Options{})
		if err != nil {
			t.Fatal(err)
		}
		for n := 0; s.Step(); n++ {
			if n%25 != 0 {
				continue
			}
			c, err := s.Clone().Finish()
			if err != nil || c.Digest != want {
				t.Fatalf("%s: restore at step %d gave %v %v", r.Name, n, c.Digest, err)
			}
		}
		if got, _ := s.Finish(); got.Digest != want {
			t.Fatalf("%s: taking checkpoints changed the run", r.Name)
		}
	}
}

func TestForkChangesOnlyTheFuture(t *testing.T) {
	parent := run(t, scenario(t, "last-seat"), "early")
	before, _ := json.Marshal(parent)
	// Heal before the second claim and send it to the old leader's side.
	child, err := lab.Fork(parent, 300, []lab.Action{
		{ID: "heal-early", At: 310, Kind: "heal"},
		{ID: "claim-kabir", At: 700, Kind: "request", Node: 1, Client: "kabir", Op: "reserve", Buyer: "kabir", Request: "req-kabir"},
	})
	if err != nil {
		t.Fatal(err)
	}
	tr := run(t, child, "early")
	i := 0
	for ; i < len(parent.Events) && parent.Events[i].At <= 300; i++ {
		if !reflect.DeepEqual(parent.Events[i], tr.Events[i]) {
			t.Fatalf("event %d differs before the fork", i+1)
		}
	}
	if i < 50 {
		t.Fatalf("prefix of only %d events", i)
	}
	if after, _ := json.Marshal(parent); string(after) != string(before) {
		t.Fatal("fork changed its parent")
	}
	if child.Parent.Digest != parent.Digest || tr.Digest == parent.Digest {
		t.Fatal("child must point at its parent and be a new run")
	}
	if a := history.Audit(&tr.History); a.Status != "legal" {
		t.Fatalf("healing early should have saved Asha's claim: %s %+v", a.Status, a.Findings)
	}
	if _, err := lab.Fork(parent, 300, []lab.Action{{ID: "x", At: 300, Kind: "heal"}}); err == nil {
		t.Fatal("edited the past")
	}
}

func TestPartitionSemantics(t *testing.T) {
	tr := run(t, scenario(t, "last-seat"), "safe")
	dropped, delivered := map[string]bool{}, map[string]bool{}
	for _, e := range tr.Events {
		if e.Msg == nil {
			continue
		}
		if e.Kind == "drop" {
			dropped[e.Msg.ID] = true
			cross := (e.Msg.From == 1) != (e.Msg.To == 1)
			if !cross || e.At < 200 || e.At >= 1100 {
				t.Fatalf("unexpected drop %+v", e)
			}
		}
		if e.Kind == "deliver" {
			delivered[e.Msg.ID] = true
			if cross := (e.Msg.From == 1) != (e.Msg.To == 1); cross && e.At > 200 && e.At < 1100 {
				t.Fatalf("message crossed the partition: %+v", e)
			}
		}
	}
	for id := range dropped {
		if delivered[id] {
			t.Fatalf("healing resurrected %s", id)
		}
	}
	if len(dropped) == 0 {
		t.Fatal("nothing was dropped")
	}
}

func TestCrashBoundaries(t *testing.T) {
	r := scenario(t, "crash-before-reply")
	index := func(tr *lab.Trace) int { // where the crash landed relative to Asha's entry
		return events(tr, "crash", 1)[0].Seq
	}
	for _, point := range []string{"before-flush", "after-flush", "after-apply"} {
		r.Actions = append([]lab.Action(nil), r.Actions...)
		r.Actions[1].Point = point
		tr := run(t, r, "safe")
		crash := index(tr)
		stored, applied := false, false
		for _, e := range tr.Events[:crash] {
			stored = stored || e.Kind == "persist" && e.Node == 1 && e.Index == 2
			applied = applied || e.Kind == "apply" && e.Node == 1 && e.Index == 2
		}
		if stored != (point != "before-flush") || applied != (point == "after-apply") {
			t.Errorf("%s: stored %v applied %v", point, stored, applied)
		}
		if v := tr.Events[crash-1].View; v.Up || (v.Durable >= 2) != stored {
			t.Errorf("%s: durable index %d after the crash", point, v.Durable)
		}
		if a := history.Audit(&tr.History); a.Status != "legal" || !tr.Converged {
			t.Errorf("%s: %s converged %v %+v", point, a.Status, tr.Converged, a)
		}
		if got := results(tr, "claim-asha"); got[0] != "timeout" || got[len(got)-1] != "confirmed" {
			t.Errorf("%s: asha saw %v", point, got)
		}
	}
}

func TestCrashDropsOldCallbacks(t *testing.T) {
	tr := run(t, scenario(t, "crash-before-reply"), "safe")
	down := false
	for _, e := range tr.Events {
		if e.Node != 1 {
			continue
		}
		switch e.Kind {
		case "crash":
			down = true
		case "start":
			down = false
			if e.View.Commit != 0 || e.View.Role != "follower" {
				t.Fatalf("restart kept volatile state: %+v", e.View)
			}
		default:
			if down {
				t.Fatalf("a dead node acted: %+v", e)
			}
		}
	}
}

func TestSnapshotCatchUp(t *testing.T) {
	tr := run(t, scenario(t, "snapshot-catch-up"), "safe")
	if len(events(tr, "compact", 0)) == 0 || len(events(tr, "restore", 3)) == 0 {
		t.Fatal("node C did not need a snapshot")
	}
	if !tr.Converged || history.Audit(&tr.History).Status != "legal" {
		t.Fatal("cluster did not recover")
	}
}

func TestCrashDuringSnapshotInstall(t *testing.T) {
	for _, point := range []string{"before-snapshot-flush", "after-snapshot-flush"} {
		r := scenario(t, "snapshot-catch-up")
		r.Actions = append(append([]lab.Action(nil), r.Actions...),
			lab.Action{ID: "crash-c2", At: 901, Kind: "crash", Node: 3, Point: point},
			lab.Action{ID: "restart-c2", At: 1200, Kind: "restart", Node: 3})
		tr := run(t, r, "safe")
		if n := len(events(tr, "crash", 3)); n != 2 {
			t.Fatalf("%s: %d crashes", point, n)
		}
		if again := len(events(tr, "restore", 3)); (point == "before-snapshot-flush") != (again == 1) {
			t.Errorf("%s: installed %d times", point, again)
		}
		if !tr.Converged {
			t.Errorf("%s: did not converge", point)
		}
	}
}

func TestNoQuorumStallsThenRecovers(t *testing.T) {
	r := scenario(t, "needs-heal")
	tr := run(t, r, "safe")
	for _, e := range events(tr, "commit", 0) {
		if e.At >= 620 && e.At < 1100 {
			t.Fatalf("committed without a majority at %d", e.At)
		}
	}
	if history.Audit(&tr.History).Status != "legal" {
		t.Fatal("no recovery after healing")
	}
	var cut []lab.Action
	for _, a := range r.Actions {
		if a.Kind != "heal" {
			cut = append(cut, a)
		}
	}
	r.Actions = cut
	a := history.Audit(&run(t, r, "safe").History)
	if a.Contract != history.Legal || a.Completion != "unresolved" {
		t.Fatalf("without healing: %s %s", a.Contract, a.Completion)
	}
}

func TestLostReplyAndConflictingReuse(t *testing.T) {
	r := scenario(t, "no-fault")
	r.Actions = append([]lab.Action{{ID: "quiet", At: 220, Kind: "drop-replies", Node: 1, Duration: 100},
		{ID: "imposter", At: 1000, Kind: "request", Node: 1, Client: "mira", Op: "reserve", Buyer: "mira", Request: "req-asha"}}, r.Actions...)
	tr := run(t, r, "safe")
	if len(events(tr, "reply-lost", 0)) == 0 {
		t.Fatal("no reply was lost")
	}
	if got := results(tr, "claim-asha"); !reflect.DeepEqual(got, []string{"timeout", "retry", "confirmed"}) && got[len(got)-1] != "confirmed" {
		t.Fatalf("asha saw %v", got)
	}
	if got := results(tr, "imposter"); got[len(got)-1] != "conflict" {
		t.Fatalf("reused ID got %v", got)
	}
	if n := len(confirmed(tr)); n != 1 {
		t.Fatalf("%d receipts", n)
	}
	if a := history.Audit(&tr.History); a.Contract != history.Legal {
		t.Fatalf("%+v", a.Findings)
	}
}

func TestFiveNodes(t *testing.T) {
	r := scenario(t, "last-seat")
	r.Nodes = 5
	r.Actions = append([]lab.Action(nil), r.Actions...)
	r.Actions[1].Groups = [][]int{{1, 5}, {2, 3, 4}}
	if a := history.Audit(&run(t, r, "safe").History); a.Status != "legal" {
		t.Fatalf("safe %s", a.Status)
	}
	if a := history.Audit(&run(t, r, "early").History); a.Status != "violation" {
		t.Fatalf("early %s", a.Status)
	}
}

func TestSafeSeeds(t *testing.T) {
	n := int64(60)
	if testing.Short() {
		n = 8
	}
	for _, p := range lab.Profiles {
		unresolved := 0
		for seed := int64(1); seed <= n; seed++ {
			r := lab.Generate(p, seed)
			tr := run(t, r, "safe")
			a := history.Audit(&tr.History)
			if a.Contract == history.Violated || a.Error != "" {
				t.Errorf("%s: %s %+v", r.Name, a.Status, a.Findings)
			}
			if a.Completion != "resolved" || !tr.Converged || len(tr.Skipped) > 0 {
				unresolved++
				t.Logf("%s: %s converged %v skipped %v", r.Name, a.Unresolved, tr.Converged, tr.Skipped)
			}
		}
		if unresolved > 0 {
			t.Errorf("%s: %d of %d did not finish", p, unresolved, n)
		}
	}
}

func TestRecipeValidation(t *testing.T) {
	good, _ := json.Marshal(scenario(t, "last-seat"))
	if _, err := lab.DecodeRecipe(good); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string][2]string{
		"unknown action": {`"kind":"heal"`, `"kind":"exec"`},
		"unknown field":  {`"kind":"heal"`, `"kind":"heal","command":"rm"`},
		"schema":         {`recipe/v1`, `recipe/v3`},
		"node range":     {`"node":2`, `"node":9`},
		"partition gap":  {`[2,3]`, `[2]`},
		"huge horizon":   {`"horizon":2000`, `"horizon":2000000`},
		"path as name":   {`"name":"last-seat"`, `"name":"../../etc"`},
		"markup":         {`"buyer":"asha"`, `"buyer":"<script>"`},
		"duplicate id":   {`"id":"heal"`, `"id":"split"`},
		"negative tick":  {`"at":230`, `"at":-1`},
		"trailing":       {`"converge":true}}`, `"converge":true}} {}`},
	} {
		bad := strings.Replace(string(good), edit[0], edit[1], 1)
		if bad == string(good) {
			t.Fatalf("%s: edit did not apply", name)
		}
		if _, err := lab.DecodeRecipe([]byte(bad)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func BenchmarkLastSeat(b *testing.B) {
	r := scenario(b, "last-seat")
	for i := 0; i < b.N; i++ {
		run(b, r, "safe")
	}
}

func TestLoseOneMessage(t *testing.T) {
	r := scenario(t, "no-fault")
	r.Actions = append([]lab.Action{{ID: "lose-1", At: 5, Kind: "lose", From: 1, To: 2, Nth: 1}}, r.Actions...)
	n := 0
	for _, e := range events(run(t, r, "safe"), "drop", 0) {
		if e.Msg.ID != "1>2#1" || e.Note != "lost by request" {
			t.Fatalf("%+v", e)
		}
		n++
	}
	if n != 1 {
		t.Fatalf("%d drops", n)
	}
}

// Found by the sweep: a late answer to an earlier attempt settled the claim, and
// the attempt still in flight was never accounted for.
func TestEveryAttemptGetsAnOutcome(t *testing.T) {
	for _, seed := range []int64{142, 143, 144} {
		a := history.Audit(&run(t, lab.Generate("mixed", seed), "safe").History)
		if len(a.Gaps) > 0 {
			t.Errorf("seed %d: %+v", seed, a.Gaps)
		}
	}
}

// A node may win an old term after a newer one has committed. That is legal, and
// leader completeness says nothing about it.
func TestLateOldTermLeaderIsNotAViolation(t *testing.T) {
	r := scenario(t, "no-fault")
	r.Actions = []lab.Action{
		{ID: "lose-ac", At: 0, Kind: "lose", From: 1, To: 3, Nth: 1},
		{ID: "slow-ba", At: 1, Kind: "degrade", From: 2, To: 1, Duration: 24, Extra: 2000},
		{ID: "elect-a", At: 5, Kind: "campaign", Node: 1},
		{ID: "mute-ba", At: 25, Kind: "degrade", From: 2, To: 1, Duration: 1900, Loss: 1000},
		{ID: "mute-ca", At: 25, Kind: "degrade", From: 3, To: 1, Duration: 1900, Loss: 1000},
		{ID: "elect-b", At: 26, Kind: "campaign", Node: 2},
	}
	r.Expect = lab.Expect{Deadline: 1900, Resolve: []string{}}
	hit := false
	for seed := int64(1); seed < 400 && !hit; seed++ {
		r.Seed = seed
		tr := run(t, r, "safe") // fails on any reported violation
		committed := false
		for _, e := range tr.Events {
			committed = committed || e.Kind == "commit" && e.Node == 2
			hit = hit || committed && e.Kind == "role" && e.Node == 1 && e.Note == "leader" && e.Term == 1
		}
	}
	if !hit {
		t.Fatal("no seed produced the schedule")
	}
}

// Timer generations restart with the node, so only the incarnation check keeps a
// timer set before the crash from firing after it.
func TestOldTimerDoesNotSurviveACrash(t *testing.T) {
	r := scenario(t, "no-fault")
	r.Expect = lab.Expect{Deadline: 1900, Resolve: []string{}}
	r.Actions = []lab.Action{
		{ID: "c2", At: 1, Kind: "crash", Node: 2}, {ID: "c3", At: 1, Kind: "crash", Node: 3},
		{ID: "c1", At: 100, Kind: "crash", Node: 1}, {ID: "r1", At: 101, Kind: "restart", Node: 1},
	}
	for r.Seed = 1; r.Seed <= 40; r.Seed++ {
		for _, e := range events(run(t, r, "safe"), "role", 1) {
			if e.At < 101+150 {
				t.Fatalf("seed %d: election at %d, the new timer cannot fire before 251", r.Seed, e.At)
			}
		}
	}
}

func TestGeneratedFaultsEndInTime(t *testing.T) {
	for _, p := range lab.Profiles {
		for seed := int64(1); seed <= 300; seed++ {
			for _, a := range lab.Generate(p, seed).Actions {
				if a.Kind != "request" && a.At+a.Duration > 1600 {
					t.Fatalf("%s %d: %s ends at %d", p, seed, a.ID, a.At+a.Duration)
				}
			}
		}
	}
}
