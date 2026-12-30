package review

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"ackfork/history"
	"ackfork/lab"
)

// Strategies a reduction can use.
const (
	Paired       = "paired"        // the failure stays and the candidate stays a verified fix, controls included
	BaselineOnly = "baseline-only" // the failure stays, nothing else is checked

	// RecoveryAware is baseline-only with one structural rule and no candidate
	// runs: a fault that was ended in the original must still be ended.
	RecoveryAware = "recovery-aware"

	// Hybrid searches like recovery-aware, treats what it finds as a guess, and
	// keeps only what a full check of both versions confirms. See hybrid.go.
	Hybrid = "hybrid"
)

// Strategies lists every name Reduce accepts. The first is the default.
var Strategies = []string{Hybrid, Paired, RecoveryAware, BaselineOnly}

// KnownStrategy reports whether Reduce accepts a strategy name.
func KnownStrategy(s string) bool { return slices.Contains(Strategies, s) }

// Signature pins what a smaller case must still show.
type Signature struct {
	Rule     string   `json:"rule"`
	Requests []string `json:"requests"`
	Saw      []string `json:"saw"` // what the affected clients were told, by request
}

// Sign describes one finding by the customers it affects.
func Sign(f history.Finding, h history.File) Signature {
	in := map[string]bool{}
	for _, id := range f.Records {
		in[id] = true
	}
	saw := []string{}
	for _, r := range h.Rows {
		if in[r.ID] && r.Type == "observe" && slices.Contains(f.Requests, r.Request) {
			saw = append(saw, strings.TrimRight(strings.Join([]string{r.Request, r.Result, r.Owner, r.Receipt}, " "), " "))
		}
	}
	if f.Rule == Stranded { // how often a client gave up is not part of the harm
		saw = slices.Compact(sorted(saw))
	}
	return Signature{Rule: f.Rule, Requests: sorted(f.Requests), Saw: sorted(saw)}
}

type Attempt struct {
	Change   string `json:"change"`
	Accepted bool   `json:"accepted"`
	Reason   string `json:"reason"`
	Calls    int    `json:"calls"` // engine runs this attempt cost. 0 needed none.

	events int // baseline events, when accepted
}

// Kept explains why an action survived.
type Kept struct {
	ID     string `json:"id"`
	Pinned bool   `json:"pinned"`
	Why    string `json:"why"`
}

type Reduction struct {
	Strategy   string     `json:"strategy"`
	Signature  Signature  `json:"signature"`
	Original   lab.Recipe `json:"original"`
	Reduced    lab.Recipe `json:"reduced"`
	Events     [2]int     `json:"events"` // baseline events before and after
	Attempts   []Attempt  `json:"attempts"`
	Kept       []Kept     `json:"kept"`
	Calls      int        `json:"calls"`
	Limits     Limits     `json:"limits"`
	Millis     int64      `json:"millis"`
	OneMinimal bool       `json:"oneMinimal"` // no single unpinned action can go
	Stop       string     `json:"stop"`
	Error      string     `json:"error,omitempty"`
	Account    *Account   `json:"account,omitempty"` // hybrid only
}

// Limits bound a reduction. A zero Wall means no time limit.
type Limits struct {
	Calls int           `json:"calls"`
	Wall  time.Duration `json:"wall"`
}

type reducer struct {
	*Reduction
	start               time.Time
	baseline, candidate Runner
	cache               map[string]Attempt
	controls            map[string]string // why a control recipe failed, by recipe
	pinned              map[string]string
	spent               bool
	lost                string // why a run that should have worked did not
	*hybrid
}

// Reduce shrinks the external inputs of a failing recipe. Every candidate is run
// from scratch. The deadline and the horizon never move.
func Reduce(r lab.Recipe, baseline, candidate Runner, strategy string, limits Limits) Reduction {
	d := newReducer(r, baseline, candidate, strategy, limits)
	switch {
	case !KnownStrategy(strategy):
		d.Stop, d.Error = "unknown strategy", fmt.Sprintf("There is no reduction strategy %q.", strategy)
	case strategy == Hybrid:
		d.hybridReduce()
	default:
		d.reduce()
	}
	if d.lost != "" && d.Error == "" {
		d.OneMinimal = false
		d.Stop = "a version did not run on some smaller case, so this may not be minimal: " + d.lost
	}
	d.Millis = time.Since(d.start).Milliseconds()
	return *d.Reduction
}

// watched remembers that a build crashed or went missing. The smaller recipe is
// rejected either way, but such a rejection says nothing about the recipe.
type watched struct {
	Runner
	lost *string
}

func (w watched) Volatile() bool { return IsVolatile(w.Runner) }

func (w watched) Run(r lab.Recipe) (*lab.Trace, error) {
	t, err := w.Runner.Run(r)
	if err != nil && *w.lost == "" && r.Validate() == nil {
		*w.lost = err.Error()
	}
	return t, err
}

func newReducer(r lab.Recipe, baseline, candidate Runner, strategy string, limits Limits) *reducer {
	r.Parent = nil
	d := &reducer{start: time.Now(), baseline: baseline, candidate: candidate, cache: map[string]Attempt{}, controls: map[string]string{}, pinned: map[string]string{},
		Reduction: &Reduction{Strategy: strategy, Original: r, Reduced: r, Limits: limits, Attempts: []Attempt{}, Kept: []Kept{}, Signature: Signature{Requests: []string{}}}}
	d.baseline, d.candidate = watched{baseline, &d.lost}, watched{candidate, &d.lost}
	return d
}

// begin checks the full recipe and pins what the failure needs.
func (d *reducer) begin() {
	refuse := func(stop, format string, a ...any) { d.Stop, d.Error = stop, fmt.Sprintf(format, a...) }
	r := d.Original
	need := d.cost()
	if d.Limits.Calls < need {
		refuse("budget too small", "Checking the full recipe takes %d engine runs, the limit is %d.", need, d.Limits.Calls)
		return
	}
	d.Calls++
	t, err := d.baseline.Run(r)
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
	d.Signature = Sign(*f, t.History)
	if d.Strategy == Paired {
		if why := d.candidateFails(r); why != "" {
			refuse("no pair to preserve", "The candidate does not work on the full recipe: %s", why)
			return
		}
	}
	d.pin(r)
}

func (d *reducer) reduce() {
	if d.begin(); d.Error != "" {
		return
	}
	for changed := true; changed && !d.spent; {
		changed = d.chunks()
		changed = d.linked() || changed
		changed = d.simplify() || changed
	}
	d.finish()
}

// pin protects the requests that the failure and the deadline check need.
func (d *reducer) pin(r lab.Recipe) {
	for _, a := range r.Actions {
		if a.Kind != "request" {
			continue
		}
		for _, q := range d.Signature.Requests {
			if a.Request == q {
				d.pinned[a.ID] = "Part of the contradiction itself."
			}
		}
		for _, q := range r.Expect.Resolve {
			if a.Request == q && d.pinned[a.ID] == "" {
				d.pinned[a.ID] = "The deadline check needs its answer."
			}
		}
	}
}

func sorted(s []string) []string {
	out := append([]string{}, s...)
	sort.Strings(out)
	return out
}

func (d *reducer) free() (ids []string) {
	for _, a := range d.Reduced.Actions {
		if d.pinned[a.ID] == "" {
			ids = append(ids, a.ID)
		}
	}
	return
}

// chunks is delta debugging over the unpinned actions, down to single removals.
func (d *reducer) chunks() (changed bool) {
	for size := (len(d.free()) + 1) / 2; size >= 1; {
		hit := false
		ids := d.free()
		for i := 0; i < len(ids); i += size {
			if d.remove(ids[i:min(i+size, len(ids))]) {
				hit, changed = true, true
				break
			}
		}
		if d.spent {
			return
		}
		if hit {
			size = min(size, (len(d.free())+1)/2)
		} else {
			size /= 2
		}
	}
	return
}

// linked removes a fault together with the action that ends it.
func (d *reducer) linked() (changed bool) {
	for again := true; again && !d.spent; {
		again = false
		as := d.Reduced.Actions
	scan:
		for i, a := range as {
			for _, b := range as[i+1:] {
				if a.Kind == "partition" && b.Kind == "heal" || a.Kind == "crash" && b.Kind == "restart" && a.Node == b.Node {
					if d.remove([]string{a.ID, b.ID}) {
						again, changed = true, true
						break scan
					}
				}
			}
		}
	}
	return
}

// simplify weakens what is left: less loss, shorter faults, no snapshots.
func (d *reducer) simplify() (changed bool) {
	try := func(change string, edit func(*lab.Recipe)) {
		r := d.Reduced
		r.Actions = append([]lab.Action(nil), r.Actions...)
		edit(&r)
		if !sameJSON(r, d.Reduced) && d.try(r, change) {
			changed = true
		}
	}
	try("turn off automatic snapshots", func(r *lab.Recipe) { r.SnapshotEvery = 0 })
	for i := range d.Reduced.Actions {
		id := d.Reduced.Actions[i].ID
		try("no loss in "+id, func(r *lab.Recipe) { r.Actions[i].Loss = 0 })
		try("no duplicates in "+id, func(r *lab.Recipe) { r.Actions[i].Dup = 0 })
		try("no extra delay in "+id, func(r *lab.Recipe) { r.Actions[i].Extra = 0 })
		for d.Reduced.Actions[i].Duration > 1 {
			before := d.Reduced.Actions[i].Duration
			try("halve "+id, func(r *lab.Recipe) { r.Actions[i].Duration /= 2 })
			if d.Reduced.Actions[i].Duration == before {
				break
			}
		}
	}
	return
}

// finish checks every remaining single removal once more and records why each
// one failed.
func (d *reducer) finish() {
	for _, a := range d.Reduced.Actions {
		if why := d.pinned[a.ID]; why != "" {
			d.Kept = append(d.Kept, Kept{ID: a.ID, Pinned: true, Why: why})
			continue
		}
		x, ok := d.evaluate(drop(d.Reduced, a.ID), "remove "+a.ID)
		if !ok {
			d.Kept = append(d.Kept, Kept{ID: a.ID, Why: "Not checked: the budget ran out."})
			continue
		}
		d.Kept = append(d.Kept, Kept{ID: a.ID, Why: x.Reason})
		if x.Accepted {
			d.spent = true // only reachable when the budget cut the loop short
		}
	}
	d.OneMinimal = !d.spent
	d.Stop = "every remaining single removal was tried and rejected"
	if d.spent {
		d.Stop = "the limit was reached. This is the best case found, not a minimal one."
	}
}

func drop(r lab.Recipe, ids ...string) lab.Recipe {
	gone := map[string]bool{}
	for _, id := range ids {
		gone[id] = true
	}
	var as []lab.Action
	for _, a := range r.Actions {
		if !gone[a.ID] {
			as = append(as, a)
		}
	}
	r.Actions = as
	return r
}

func (d *reducer) remove(ids []string) bool {
	return d.try(drop(d.Reduced, ids...), "remove "+strings.Join(ids, ", "))
}

func (d *reducer) try(r lab.Recipe, change string) bool {
	if d.hybrid != nil && !d.full {
		r = tidy(r)
	}
	x, ok := d.evaluate(r, change)
	if ok && x.Accepted {
		if d.hybrid != nil {
			d.chain = append(d.chain, delta(d.Reduced, r))
		}
		d.Reduced, d.Events[1] = r, x.events
		return true
	}
	return false
}

// evaluate runs one candidate recipe. It returns false once the budget is gone.
func (d *reducer) evaluate(r lab.Recipe, change string) (Attempt, bool) {
	if d.hybrid != nil {
		return d.guess(r, change)
	}
	k, _ := json.Marshal(r)
	if x, ok := d.cache[string(k)]; ok {
		return x, true
	}
	if why := unrecovered(d.Original, r); d.Strategy == RecoveryAware && why != "" {
		x := Attempt{Change: change, Reason: why}
		d.Attempts = append(d.Attempts, x)
		d.cache[string(k)] = x
		return x, true
	}
	if d.spent || d.Calls+d.cost() > d.Limits.Calls || d.Limits.Wall > 0 && time.Since(d.start) > d.Limits.Wall {
		d.spent = true
		return Attempt{}, false
	}
	x, before := Attempt{Change: change}, d.Calls
	d.Calls++
	why, events := d.baselineDiffers(r)
	x.events = events
	switch {
	case why != "":
		x.Reason = why
	case d.Strategy != Paired:
		x.Accepted, x.Reason = true, "Same contradiction."
	default:
		if why := d.candidateFails(r); why != "" {
			x.Reason = why
		} else {
			x.Accepted, x.Reason = true, "Same contradiction, and the candidate still finishes."
		}
	}
	x.Calls = d.Calls - before
	d.Attempts = append(d.Attempts, x)
	d.cache[string(k)] = x
	return x, true
}

// cost is the most engine runs that one recipe can take.
func (d *reducer) cost() int {
	if d.Strategy == Paired {
		return 5 // both versions, then three controls
	}
	return 1
}

// unrecovered names a fault that the original ended and this recipe leaves open.
func unrecovered(original, r lab.Recipe) string {
	ends := func(r lab.Recipe, a lab.Action) bool {
		for _, b := range r.Actions {
			if b.At >= a.At && (a.Kind == "partition" && b.Kind == "heal" || a.Kind == "crash" && b.Kind == "restart" && a.Node == b.Node) {
				return true
			}
		}
		return false
	}
	for _, a := range r.Actions {
		if (a.Kind == "partition" || a.Kind == "crash") && !ends(r, a) && ends(original, a) {
			return "Nothing would end " + a.ID + " any more."
		}
	}
	return ""
}

// baselineDiffers explains why a run no longer shows the pinned failure, and
// returns how many events the run had.
func (d *reducer) baselineDiffers(r lab.Recipe) (string, int) {
	t, err := d.baseline.Run(r)
	return d.differs(t, err)
}

func (d *reducer) differs(t *lab.Trace, err error) (string, int) {
	if err != nil {
		return "Baseline did not run: " + err.Error(), 0
	}
	if len(t.Skipped) > 0 {
		return "Another input stopped applying (" + t.Skipped[0] + ").", len(t.Events)
	}
	s := Judge(d.baseline.Build(), t)
	switch f := s.Failure(); { // the finding that every report leads with
	case f == nil:
		return "Baseline no longer fails.", len(t.Events)
	case sameJSON(Sign(*f, t.History), d.Signature):
		return "", len(t.Events)
	case f.Rule == d.Signature.Rule:
		return "Baseline breaks the same rule for other customers.", len(t.Events)
	default:
		return "Baseline fails differently: " + f.Rule + ".", len(t.Events)
	}
}

// candidateFails explains why the candidate is no longer a verified fix.
func (d *reducer) candidateFails(r lab.Recipe) string {
	d.Calls++
	if why := d.unfit(d.candidate.Run(r)); why != "" {
		return why
	}
	for _, c := range controlRuns(r) {
		key, _ := json.Marshal(c.r)
		why, known := d.controls[string(key)]
		if !known {
			d.Calls++
			if k := control(c.name, c.r, d.candidate); !k.OK {
				why = fmt.Sprintf("Candidate fails the control %q: %s", c.name, k.Text)
			}
			d.controls[string(key)] = why
		}
		if why != "" {
			return why
		}
	}
	return ""
}

// unfit explains why one candidate run does not show a working version.
func (d *reducer) unfit(t *lab.Trace, err error) string {
	if err != nil {
		return "Candidate did not run: " + err.Error()
	}
	if len(t.Skipped) > 0 {
		return "Another input stopped applying (" + t.Skipped[0] + ")."
	}
	s := Judge(d.candidate.Build(), t)
	switch {
	case s.breaking() != nil:
		return "Candidate breaks the contract: " + s.breaking().Text
	case s.Contract.Contract != history.Legal:
		return "Candidate's history is inconclusive."
	case s.Progress.Status != "satisfied":
		return "Candidate can no longer finish. " + s.Progress.firstFailure()
	case s.Invariants.Status != "passed":
		return "Candidate broke a protocol invariant."
	case s.unsupported() != "":
		return "Candidate is not sound: " + s.unsupported() + "."
	}
	return ""
}

// FirstFailure searches generated schedules, in seed order, for one where the
// baseline fails and the candidate is a verified fix.
func FirstFailure(profile string, from int64, count int, baseline, candidate Runner) (lab.Recipe, bool) {
	for s := from; s < from+int64(count); s++ {
		r := lab.Generate(profile, s)
		if t, err := baseline.Run(r); err != nil || history.Audit(&t.History).Contract != history.Violated {
			continue
		}
		if Compare(r, baseline, candidate).Decision == Fixed {
			return r, true
		}
	}
	return lab.Recipe{}, false
}

// Recheck runs a recorded reduction again. same reports whether every attempt,
// accepted or not, came out as recorded. still lists the inputs of the reduced
// recipe that can go after all. That second part removes each input for real
// and does not trust the reducer that made the claim.
func Recheck(old Reduction, baseline, candidate Runner) (same bool, still []string) {
	again := Reduce(old.Original, baseline, candidate, old.Strategy, old.Limits)
	again.Millis = old.Millis
	same = sameJSON(again, old)

	strategy := old.Strategy
	if strategy == Hybrid {
		strategy = Paired // the claim is about the full check
	}
	d := newReducer(old.Reduced, baseline, candidate, strategy, Limits{Calls: 1 << 30})
	if d.begin(); d.Error != "" {
		return false, nil
	}
	d.Original = old.Original
	for _, id := range d.free() {
		if x, _ := d.evaluate(drop(d.Reduced, id), "remove "+id); x.Accepted {
			still = append(still, id)
		}
	}
	return same, still
}
