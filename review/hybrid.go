package review

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"ackfork/lab"
)

// Oracle names the rules behind every verdict. A result kept under one name says
// nothing under another.
const Oracle = "ackfork.oracle/v2"

// Account says where the runs of a hybrid reduction went. The four kinds add up
// to Reduction.Calls.
type Account struct {
	Baseline  int      `json:"baseline"`
	Candidate int      `json:"candidate"`
	Control   int      `json:"control"`
	Verify    int      `json:"verify"` // runs of checks that ignore every earlier result, the final one included
	CacheHits int      `json:"cacheHits"`
	Rollbacks int      `json:"rollbacks"` // guesses that lost the working version and were taken back
	Verified  bool     `json:"verified"`  // Reduced passed a check of its own, with nothing reused
	Complete  bool     `json:"complete"`  // the search ended by itself, not at a limit
	NewHarm   []string `json:"newHarm"`   // breaks the baseline shows on Reduced and not on Original
}

// Volatile marks a runner whose runs may differ for the same recipe. Nothing it
// returns is reused.
type Volatile interface{ Volatile() bool }

// IsVolatile asks a runner. A wrapper must pass the question on.
func IsVolatile(x Runner) bool {
	v, ok := x.(Volatile)
	return ok && v.Volatile()
}

type hybrid struct {
	full   bool     // guesses need the candidate too
	chain  []change // accepted guesses since the last recipe known to be good
	good   lab.Recipe
	size   int // baseline events of good
	fresh  string
	runs   map[string]ran
	reuse  bool
	broken string // a run that did not repeat
	first  map[string]bool
}

// ran is what stays of one execution.
type ran struct {
	why    string
	events int
	digest string
}

// change is what one accepted guess did, by action ID, so that it can be done
// again on another recipe.
type change struct {
	drop  []string
	set   map[string]lab.Action
	snaps *int
}

func delta(from, to lab.Recipe) (c change) {
	for _, a := range from.Actions {
		i := slices.IndexFunc(to.Actions, func(b lab.Action) bool { return b.ID == a.ID })
		if i < 0 {
			c.drop = append(c.drop, a.ID)
		} else if !sameJSON(a, to.Actions[i]) {
			if c.set == nil {
				c.set = map[string]lab.Action{}
			}
			c.set[a.ID] = to.Actions[i]
		}
	}
	if from.SnapshotEvery != to.SnapshotEvery {
		c.snaps = &to.SnapshotEvery
	}
	return
}

func (c change) on(r lab.Recipe) lab.Recipe {
	r = drop(r, c.drop...)
	for i, a := range r.Actions {
		if b, ok := c.set[a.ID]; ok {
			r.Actions[i] = b
		}
	}
	if c.snaps != nil {
		r.SnapshotEvery = *c.snaps
	}
	return r
}

// verifyCost is a check of one recipe with nothing reused: both versions, then
// the three controls.
const verifyCost = 5

// hybridReduce shrinks in three steps. First it guesses with the baseline alone,
// skipping recipes that leave a fault open. Then it checks the guess with both
// versions, and on failure goes back to the last recipe that worked and tries
// the rest again in smaller pieces. Last, it tests every remaining removal with
// both versions. The full case stays in hand until something smaller is proven.
func (d *reducer) hybridReduce() {
	d.Account = &Account{NewHarm: []string{}}
	d.hybrid = &hybrid{runs: map[string]ran{}, reuse: true, first: map[string]bool{}, good: d.Original}
	for _, x := range []Runner{d.baseline, d.candidate} {
		if IsVolatile(x) {
			d.reuse = false
		}
	}
	refuse := func(stop, format string, a ...any) { d.Stop, d.Error = stop, fmt.Sprintf(format, a...) }
	if d.Limits.Calls < verifyCost {
		refuse("budget too small", "Checking the full recipe takes %d engine runs, the limit is %d.", verifyCost, d.Limits.Calls)
		return
	}
	t, err := d.baseline.Run(d.Original)
	d.count(&d.Account.Baseline)
	if err != nil {
		refuse("the baseline did not run", "%v", err)
		return
	}
	d.Events = [2]int{len(t.Events), len(t.Events)}
	s := Judge(d.baseline.Build(), t)
	f := s.Failure()
	if f == nil {
		refuse("nothing to reduce", "The baseline does not fail on this recipe.")
		return
	}
	d.Signature, d.size = Sign(*f, t.History), len(t.Events)
	d.keep("baseline", d.baseline, d.Original, ran{"", len(t.Events), t.Digest})
	for _, h := range harmed(&s) {
		d.first[h] = true
	}
	if why := d.works(d.Original); why != "" {
		refuse("no pair to preserve", "The candidate does not work on the full recipe: %s", why)
		return
	}
	d.fresh, d.Account.Verified = plan(d.Original), true // nothing was there to be reused
	d.pin(d.Original)

	d.search(true)
	d.settle()
	d.full = true
	for changed := true; changed && !d.spent; {
		d.good, d.size, d.chain = d.Reduced, d.Events[1], nil
		changed = d.search(false)
	}
	d.finish()
	if plan(d.Reduced) != d.fresh {
		if why := d.verify(d.Reduced); why != "" { // the same recipe passed a moment ago
			d.broken = why
		}
	}
	d.Account.Complete = !d.spent
	d.OneMinimal = d.OneMinimal && d.reuse // one rejection proves nothing if the next run may differ
	if d.broken != "" {
		d.Reduced, d.Events[1], d.OneMinimal, d.Account.Verified = d.Original, d.Events[0], false, false
		refuse("a run did not repeat", "One recipe gave two results, so nothing smaller can be claimed: %s", d.broken)
	}
}

// search repeats the shared passes until none of them changes anything.
func (d *reducer) search(repeat bool) (changed bool) {
	for more := true; more && !d.spent; more = more && repeat {
		more = d.sweep()
		more = d.linked() || more
		more = d.simplify() || more
		changed = changed || more
	}
	return
}

// sweep removes shrinking groups of actions. Unlike chunks it goes on after a hit
// and does not start over, because the last step tests every single removal anyway.
func (d *reducer) sweep() (changed bool) {
	for size := (len(d.free()) + 1) / 2; size >= 1 && !d.spent; size /= 2 {
		for i := 0; !d.spent; {
			ids := d.free()
			if i >= len(ids) {
				break
			}
			if d.remove(ids[i:min(i+size, len(ids))]) {
				changed = true // the next group moved here
			} else {
				i += size
			}
		}
	}
	return
}

// settle turns the guesses into a recipe that both versions were run on.
func (d *reducer) settle() {
	todo := d.chain
	d.Reduced, d.Events[1], d.chain = d.good, d.size, nil
	upTo := func(n int) lab.Recipe {
		r := d.good
		for _, c := range todo[:n] {
			r = c.on(r)
		}
		return r
	}
	for len(todo) > 0 && d.broken == "" {
		all := upTo(len(todo))
		if d.verify(all) == "" {
			d.accept(all)
			return
		}
		if d.broken != "" {
			return
		}
		d.Account.Rollbacks++
		// good works, all of it does not. Find a step where that changes.
		lo, hi := 0, len(todo)
		for hi-lo > 1 {
			mid := (lo + hi) / 2
			x, ok := d.guessBoth(upTo(mid), fmt.Sprintf("go back to %d of %d changes", mid, len(todo)))
			if !ok {
				d.accept(upTo(lo))
				return
			}
			if x.Accepted {
				lo = mid
			} else {
				hi = mid
			}
		}
		bad := todo[hi-1]
		d.accept(upTo(lo))
		todo = slices.Clone(todo[hi:])
		if len(bad.drop) > 1 { // its parts may still go one by one
			for _, id := range bad.drop {
				todo = append(todo, change{drop: []string{id}})
			}
		}
		if d.spent || !d.room(verifyCost) {
			d.spent = d.spent || len(todo) > 0
			return
		}
	}
}

func (d *reducer) accept(r lab.Recipe) {
	d.good, d.Reduced = r, r
	if x, ok := d.runs[d.key("baseline", d.baseline, r)]; ok {
		d.size = x.events
	}
	d.Events[1] = d.size
}

// room reports whether the limit allows n more runs and a final check.
func (d *reducer) room(n int) bool {
	return d.Calls+n+verifyCost <= d.Limits.Calls && (d.Limits.Wall == 0 || time.Since(d.start) <= d.Limits.Wall)
}

func (d *reducer) count(kind *int) { d.Calls++; *kind++ }

func plan(r lab.Recipe) string { b, _ := json.Marshal(r); return string(b) }

// key names everything a result depends on.
func (d *reducer) key(role string, x Runner, r lab.Recipe) string {
	b, _ := json.Marshal([]any{Oracle, lab.Engine, role, x.Build(), d.Signature, r})
	return string(b)
}

func (d *reducer) keep(role string, x Runner, r lab.Recipe, v ran) {
	if d.reuse {
		d.runs[d.key(role, x, r)] = v
	}
}

// once returns an earlier result or runs now.
func (d *reducer) once(role string, x Runner, r lab.Recipe, kind *int, run func() ran) ran {
	if v, ok := d.runs[d.key(role, x, r)]; ok {
		d.Account.CacheHits++
		return v
	}
	d.count(kind)
	v := run()
	d.keep(role, x, r, v)
	return v
}

func (d *reducer) shows(r lab.Recipe) ran {
	return d.once("baseline", d.baseline, r, &d.Account.Baseline, func() ran { return d.runBaseline(r) })
}

func (d *reducer) runBaseline(r lab.Recipe) ran {
	t, err := d.baseline.Run(r)
	why, n := d.differs(t, err)
	return ran{why, n, digest(t)}
}

func (d *reducer) runCandidate(r lab.Recipe) ran {
	t, err := d.candidate.Run(r)
	return ran{why: d.unfit(t, err), digest: digest(t)}
}

func (d *reducer) runControl(c controlRun) (v ran) {
	if k := control(c.name, c.r, d.candidate); !k.OK {
		v.why = fmt.Sprintf("Candidate fails the control %q: %s", c.name, k.Text)
	}
	return
}

func digest(t *lab.Trace) string {
	if t == nil {
		return ""
	}
	return t.Digest
}

// works explains why the candidate is no fix on r. It may reuse results.
func (d *reducer) works(r lab.Recipe) string {
	if v := d.once("candidate", d.candidate, r, &d.Account.Candidate, func() ran { return d.runCandidate(r) }); v.why != "" {
		return v.why
	}
	for _, c := range controlRuns(r) {
		if v := d.once("control "+c.name, d.candidate, c.r, &d.Account.Control, func() ran { return d.runControl(c) }); v.why != "" {
			return v.why
		}
	}
	return ""
}

// verify checks r with nothing reused, and notices runs that do not repeat.
func (d *reducer) verify(r lab.Recipe) string {
	before := d.Calls
	why := ""
	step := func(role string, x Runner, on lab.Recipe, run func() ran) {
		if why != "" || d.broken != "" {
			return
		}
		d.count(&d.Account.Verify)
		v := run()
		if old, ok := d.runs[d.key(role, x, on)]; ok && old != v {
			d.broken = fmt.Sprintf("the %s run differs from an earlier one.", role)
		}
		d.keep(role, x, on, v)
		why = v.why
	}
	step("baseline", d.baseline, r, func() ran {
		t, err := d.baseline.Run(r)
		w, n := d.differs(t, err)
		if w == "" {
			s := Judge(d.baseline.Build(), t)
			d.Account.NewHarm = []string{}
			for _, h := range harmed(&s) {
				if !d.first[h] {
					d.Account.NewHarm = append(d.Account.NewHarm, h)
				}
			}
		}
		return ran{w, n, digest(t)}
	})
	step("candidate", d.candidate, r, func() ran { return d.runCandidate(r) })
	for _, c := range controlRuns(r) {
		step("control "+c.name, d.candidate, c.r, func() ran { return d.runControl(c) })
	}
	if d.broken != "" {
		why, d.spent = d.broken, true
	}
	a := Attempt{Change: "check with both versions", Accepted: why == "", Reason: why, Calls: d.Calls - before}
	if a.Accepted {
		d.fresh, a.Reason = plan(r), "Same failure, and the candidate still finishes. Nothing was reused."
	}
	d.Attempts = append(d.Attempts, a)
	return why
}

// guess judges one smaller recipe for the shared passes.
func (d *reducer) guess(r lab.Recipe, what string) (Attempt, bool) {
	if d.full {
		return d.guessBoth(r, what)
	}
	if why := unrecovered(d.Original, r); why != "" {
		return d.note(Attempt{Change: what, Reason: why}), true
	}
	if id, _ := orphan(r); id != "" {
		return d.note(Attempt{Change: what, Reason: "Without a run: " + id + " would have nothing to act on."}), true
	}
	if _, known := d.runs[d.key("baseline", d.baseline, r)]; !known && !d.room(1) {
		d.spent = true
		return Attempt{}, false
	}
	before := d.Calls
	v := d.shows(r)
	x := Attempt{Change: what, Accepted: v.why == "", Reason: v.why, events: v.events, Calls: d.Calls - before}
	if x.Accepted {
		x.Reason = "Same failure. The candidate is checked later."
	}
	return d.note(x), true
}

// orphan predicts the first input that cannot apply, and whether it only ends a
// fault. It is a guess to save runs. Where the state depends on the run it says
// nothing.
func orphan(r lab.Recipe) (id string, ends bool) {
	const up, down, unknown = 0, 1, 2
	node, split := make([]int, r.Nodes+1), false
	as := slices.Clone(r.Actions)
	slices.SortStableFunc(as, func(a, b lab.Action) int { return a.At - b.At })
	if len(r.Cuts) > 0 {
		return "", false
	}
	for _, a := range as {
		switch a.Kind {
		case "partition":
			split = true
		case "heal":
			if !split {
				return a.ID, true
			}
			split = false
		case "crash":
			if node[a.Node] == down {
				return a.ID, false
			}
			node[a.Node] = down
			if a.Point != "" { // it may never get to that point
				node[a.Node] = unknown
			}
		case "restart":
			if node[a.Node] == up {
				return a.ID, true
			}
			node[a.Node] = up
		case "reboot":
			node[a.Node] = up
		case "campaign", "compact", "fail-disk":
			if node[a.Node] == down {
				return a.ID, false
			}
			if a.Kind == "fail-disk" { // a correct node stops at its next write
				node[a.Node] = unknown
			}
		}
	}
	return "", false
}

// tidy drops the end of a fault along with the fault.
func tidy(r lab.Recipe) lab.Recipe {
	for {
		id, ends := orphan(r)
		if !ends {
			return r
		}
		r = drop(r, id)
	}
}

func (d *reducer) guessBoth(r lab.Recipe, what string) (Attempt, bool) {
	need := 0
	for _, k := range []string{d.key("baseline", d.baseline, r), d.key("candidate", d.candidate, r)} {
		if _, ok := d.runs[k]; !ok {
			need++
		}
	}
	if old, ok := d.runs[d.key("baseline", d.baseline, r)]; ok && old.why != "" {
		need = 0 // rejected already, nothing else has to run
	} else {
		for _, c := range controlRuns(r) {
			if _, ok := d.runs[d.key("control "+c.name, d.candidate, c.r)]; !ok {
				need++
			}
		}
	}
	if d.spent && need > 0 || need > 0 && !d.room(need) {
		d.spent = true
		return Attempt{}, false
	}
	before := d.Calls
	v := d.shows(r)
	x := Attempt{Change: what, Reason: v.why, events: v.events}
	if v.why == "" {
		x.Reason = d.works(r)
	}
	if x.Reason == "" {
		x.Accepted, x.Reason = true, "Same failure, and the candidate still finishes."
	}
	x.Calls = d.Calls - before
	return d.note(x), true
}

// note logs an attempt once. A repeat that cost nothing adds no line.
func (d *reducer) note(x Attempt) Attempt {
	if x.Calls > 0 || !slices.ContainsFunc(d.Attempts, func(y Attempt) bool { return y.Change == x.Change && y.Reason == x.Reason }) {
		d.Attempts = append(d.Attempts, x)
	}
	return x
}

// harmed lists every break of a run by rule and customers.
func harmed(s *Side) (out []string) {
	for _, f := range s.Contract.Findings {
		if f.Breaks {
			out = append(out, f.Rule+": "+strings.Join(sorted(f.Requests), ", "))
		}
	}
	if f := s.Progress.Stranded; f != nil {
		out = append(out, f.Rule+": "+strings.Join(sorted(f.Requests), ", "))
	}
	return
}
