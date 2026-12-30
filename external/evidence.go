// Package external runs real services through a small language-neutral protocol
// and judges what their clients saw.
//
// Nothing here knows the lab. A service is a separate program that owns its
// threads, its disk and its clock, so AckFork can repeat a workload but not the
// exact schedule. The verdicts have their own words for that reason, and none of
// them is a sign-off.
package external

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"ackfork/history"
)

const (
	Protocol         = "ackfork.service/v1"
	TargetsSchema    = "ackfork.targets/v1"
	ExperimentSchema = "ackfork.experiment/v1"
	EvidenceSchema   = "ackfork.external-evidence/v1"

	MaxEvidence = 8 << 20
	MaxRuns     = 200 // per version and mode
	maxCalls    = 40
)

// Experiment is a workload. It names no program and no path.
type Experiment struct {
	Schema   string `json:"schema"`
	Name     string `json:"name"`
	Resource string `json:"resource"`
	Deadline int    `json:"deadline_ms"` // for one call
	Steps    []Step `json:"steps"`
}

// Step sends its calls at the same time and waits for all of them, or kills the
// service and starts it again on the same data.
type Step struct {
	Fault   string   `json:"fault,omitempty"` // single call, at the HTTP client boundary
	Calls   []Call   `json:"calls,omitempty"`
	Barrier *Barrier `json:"barrier,omitempty"`
	Restart bool     `json:"restart,omitempty"`
}

// Barrier is a named point inside the service where Parties calls wait for each other.
type Barrier struct {
	Name    string `json:"name"`
	Parties int    `json:"parties"`
}

// Call is one delivery. The same request twice is a retry or a duplicate.
type Call struct {
	Client    string `json:"client"`
	Operation string `json:"operation"` // reserve | read
	Buyer     string `json:"buyer,omitempty"`
	Request   string `json:"request"`
}

func short(s string) bool {
	return s != "" && len(s) <= 128 && !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f })
}

// Validate checks bounds, so a file cannot ask for unlimited work.
func (e *Experiment) Validate() error {
	if e.Schema != ExperimentSchema {
		return fmt.Errorf("experiment schema %q, this build reads %q", e.Schema, ExperimentSchema)
	}
	if !short(e.Name) || !short(e.Resource) {
		return errors.New("an experiment needs a short name and a resource")
	}
	if e.Deadline < 1 || e.Deadline > 30_000 {
		return errors.New("deadline_ms must be 1 to 30000")
	}
	calls, claims := 0, map[string]Call{}
	for i, s := range e.Steps {
		if s.Fault != "" && ((s.Fault != "drop-request" && s.Fault != "drop-reply") || len(s.Calls) != 1 || s.Barrier != nil) {
			return fmt.Errorf("step %d: loss needs exactly one call, no barrier and fault drop-request or drop-reply", i+1)
		}
		if s.Restart == (len(s.Calls) > 0) {
			return fmt.Errorf("step %d must either send calls or restart", i+1)
		}
		if b := s.Barrier; b != nil && (!short(b.Name) || b.Parties < 2 || b.Parties > len(s.Calls)) {
			return fmt.Errorf("step %d: a barrier needs a name and 2 to %d parties", i+1, len(s.Calls))
		}
		for _, c := range s.Calls {
			if !short(c.Client) || !short(c.Request) || (c.Operation == "reserve") != short(c.Buyer) || c.Operation != "reserve" && c.Operation != "read" {
				return fmt.Errorf("step %d: a call needs client, request and operation, and a buyer to reserve", i+1)
			}
			if old, ok := claims[c.Request]; ok && (old.Operation != c.Operation || old.Buyer != c.Buyer) {
				return fmt.Errorf("step %d: request %s was used for something else", i+1, c.Request)
			}
			claims[c.Request] = c
			calls++
		}
	}
	if calls == 0 || calls > maxCalls {
		return fmt.Errorf("an experiment sends 1 to %d calls", maxCalls)
	}
	return nil
}

func (e *Experiment) barriers() (names []string) {
	for _, s := range e.Steps {
		if s.Barrier != nil && !slices.Contains(names, s.Barrier.Name) {
			names = append(names, s.Barrier.Name)
		}
	}
	return
}

func (e *Experiment) restarts() (n int) {
	for _, s := range e.Steps {
		if s.Restart {
			n++
		}
	}
	return
}

// Description is what a service says about itself.
type Description struct {
	Protocol   string   `json:"protocol"`
	Name       string   `json:"name"`
	Version    string   `json:"version"`
	Operations []string `json:"operations"`
	Barriers   []string `json:"barriers"`
	Restart    bool     `json:"restart"` // data survives a kill
}

func (d *Description) check() error {
	if d.Protocol != Protocol {
		return fmt.Errorf("the service speaks %.60q, this build speaks %s", d.Protocol, Protocol)
	}
	if !short(d.Name) || !short(d.Version) || len(d.Operations) > 20 || len(d.Barriers) > 20 {
		return errors.New("the service described itself badly")
	}
	return nil
}

// lacks names what an experiment needs and the service does not offer.
func (d *Description) lacks(e *Experiment) string {
	for _, op := range []string{"reserve", "read"} { // read also proves a clean start
		if !slices.Contains(d.Operations, op) {
			return "operation " + op
		}
	}
	for _, b := range e.barriers() {
		if !slices.Contains(d.Barriers, b) {
			return "barrier " + b
		}
	}
	if e.restarts() > 0 && !d.Restart {
		return "restart"
	}
	return ""
}

// Target identifies a version without saying where it lives.
type Target struct {
	ID      string            `json:"id"`
	Label   string            `json:"label"`
	Service Description       `json:"service"`
	Files   map[string]string `json:"files"` // SHA-256 of the files the owner listed
}

// Problem is a structured reason why a run cannot be used.
type Problem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (p *Problem) Error() string { return p.Code + ": " + p.Message }

const (
	Coordinated = "coordinated"
	Free        = "free"
)

// Run is one execution from an empty data folder.
type Loss struct {
	Step  int    `json:"step"`
	Fault string `json:"fault"`
}

type Run struct {
	Losses   []Loss   `json:"losses,omitempty"`
	Target   string   `json:"target"`
	Mode     string   `json:"mode"`
	N        int      `json:"n"`
	Arrived  []int    `json:"arrived,omitempty"` // calls that reached each barrier
	Restarts int      `json:"restarts,omitempty"`
	Micros   int64    `json:"micros"`
	Problem  *Problem `json:"problem,omitempty"`
	History  string   `json:"history"` // ackfork.history/v1 lines
}

// Evidence is the whole experiment, as recorded.
type Evidence struct {
	Schema     string     `json:"schema"`
	Experiment Experiment `json:"experiment"`
	Baseline   Target     `json:"baseline"`
	Candidate  Target     `json:"candidate"`
	Repeat     int        `json:"repeat"`
	System     string     `json:"system"`
	Runs       []Run      `json:"runs"`
	Verdict    Verdict    `json:"verdict"`
}

// Outcomes of one run.
const (
	Kept     = "kept"     // every request answered, contract kept
	Broke    = "broke"    // the answers contradict each other
	Silent   = "silent"   // some request never got a definite answer
	Unusable = "unusable" // says nothing about the service
)

// Outcome is a run judged from its records alone.
type Outcome struct {
	Target string `json:"target"`
	Mode   string `json:"mode"`
	N      int    `json:"n"`
	Result string `json:"result"`
	Why    string `json:"why"`
	Rule   string `json:"rule,omitempty"`
	// Planned is false when a contradiction was seen but the run did not go as
	// planned. It still counts against a candidate, and never as a reproduction.
	Planned bool `json:"planned"`
}

// Tally counts outcomes of one version in one mode.
type Tally struct {
	Target   string `json:"target"`
	Mode     string `json:"mode"`
	Runs     int    `json:"runs"`
	Kept     int    `json:"kept"`
	Broke    int    `json:"broke"`
	Silent   int    `json:"silent"`
	Unusable int    `json:"unusable"`
}

const (
	Held            = "held-on-this-schedule"
	CandidateBroke  = "candidate-broke"
	CandidateSilent = "candidate-silent"
	NothingBroke    = "baseline-did-not-fail"
	Flaky           = "flaky"
	Inconclusive    = "inconclusive"
)

// Verdict compares two versions. Held means the baseline broke the same rule in
// every coordinated run and the candidate answered correctly in all of its runs.
type Verdict struct {
	Status  string   `json:"status"`
	Reasons []string `json:"reasons"`
	Tallies []Tally  `json:"tallies"`
}

// Unavailable lists what the lab can check and an outside service cannot offer.
// Shown next to every verdict, so that a missing check never looks like a passed one.
var Unavailable = []string{
	"Internal network, disk and clock faults: only process restarts and client request or reply loss are controlled",
	"Internal invariants: only what clients saw is recorded",
	"Checkpoints and time travel: the service cannot be copied at an event",
	"Replica convergence: the service does not show its replicas",
	"Exact replay: the same workload can run on another thread schedule",
}

func (r *Run) judge(e *Experiment) Outcome {
	o := Outcome{Target: r.Target, Mode: r.Mode, N: r.N, Result: Unusable}
	rep := history.AuditBytes([]byte(r.History))
	missed := ""
	if r.Problem != nil {
		missed = r.Problem.Error()
	} else if missed = r.foreign(e, &rep); missed != "" {
		o.Why = missed
		return o
	} else {
		missed = r.unmet(e)
	}
	if rep.Status == "violation" {
		o.Result, o.Why = Broke, missed
		for _, f := range rep.Findings {
			if f.Breaks {
				o.Rule, o.Why = f.Rule, f.Text
				break
			}
		}
		o.Planned = missed == ""
		return o
	}
	switch {
	case missed != "":
		o.Why = missed
		return o
	case rep.Status != "legal" && rep.Status != "inconclusive":
		o.Why = "The records cannot be judged: " + rep.Error
		return o
	}
	for _, op := range rep.Operations {
		if op.Result == "unresolved" {
			o.Result, o.Planned, o.Why = Silent, true, "Request "+op.Request+" got no definite answer within its deadline."
			return o
		}
	}
	if rep.Status != "legal" {
		o.Why = "The records are not complete enough to judge."
		return o
	}
	o.Result, o.Planned, o.Why = Kept, true, "Every request was answered and the answers agree."
	return o
}

// foreign says why the records are not a full recording of this experiment.
func (r *Run) foreign(e *Experiment, rep *history.Report) string {
	// One recorder writes invocations in issue order. Calls within a
	// concurrent step can occur in any order, even for identical retries.
	sort.Slice(rep.Attempts, func(i, j int) bool { return rep.Attempts[i].InvocationOrdinal < rep.Attempts[j].InvocationOrdinal })
	at, lost := 0, 0
	for i, s := range e.Steps {
		end := at + len(s.Calls)
		if end > len(rep.Attempts) {
			return "Calls are missing from the recording."
		}
		want := map[Call]int{}
		for _, c := range s.Calls {
			want[c]++
		}
		for _, a := range rep.Attempts[at:end] {
			c := Call{Client: a.Client, Operation: a.Op, Buyer: a.Buyer, Request: a.Request}
			if a.InvocationOrdinal <= 0 || want[c] == 0 {
				return "The recorded client or call does not match the experiment."
			}
			want[c]--
			if s.Fault != "" {
				if lost >= len(r.Losses) || r.Losses[lost] != (Loss{i + 1, s.Fault}) || !slices.Equal(a.Results, []string{"timeout"}) {
					return "The client loss was not recorded at the planned step."
				}
				lost++
			}
		}
		at = end
	}
	if at != len(rep.Attempts) || lost != len(r.Losses) {
		return "Unexpected calls or losses in the recording."
	}
	if rep.Resource != e.Resource || r.Restarts != e.restarts() {
		return "The records belong to another experiment."
	}
	return ""
}

// unmet says why the planned schedule did not happen.
func (r *Run) unmet(e *Experiment) string {
	if r.Mode != Coordinated {
		return ""
	}
	i := 0
	for _, s := range e.Steps {
		if s.Barrier == nil {
			continue
		}
		if i >= len(r.Arrived) {
			return "A barrier was not reported."
		}
		if r.Arrived[i] < s.Barrier.Parties {
			return fmt.Sprintf("Only %d of %d calls reached the barrier, so the planned schedule did not happen.", r.Arrived[i], s.Barrier.Parties)
		}
		i++
	}
	return ""
}

// Judge decides from the records. Stored verdicts are never read.
func (e *Evidence) Judge() (Verdict, []Outcome) {
	v := Verdict{Reasons: []string{}}
	all := make([]Outcome, len(e.Runs))
	tally := map[[2]string]*Tally{}
	modes := []string{Coordinated}
	if len(e.Experiment.barriers()) > 0 {
		modes = append(modes, Free)
	}
	for _, mode := range modes {
		for _, id := range []string{e.Baseline.ID, e.Candidate.ID} {
			tally[[2]string{id, mode}] = &Tally{Target: id, Mode: mode}
		}
	}
	rules, trouble := map[string]int{}, map[string]int{}
	for i := range e.Runs {
		o := e.Runs[i].judge(&e.Experiment)
		all[i] = o
		t := tally[[2]string{o.Target, o.Mode}]
		t.Runs++
		if o.Result == Broke && !o.Planned && o.Target == e.Baseline.ID {
			o.Result = Unusable
		}
		switch o.Result {
		case Kept:
			t.Kept++
		case Broke:
			t.Broke++
			if o.Mode == Coordinated && o.Target == e.Baseline.ID {
				rules[o.Rule]++
			}
		case Silent:
			t.Silent++
		default:
			t.Unusable++
			trouble[o.Target+": "+o.Why]++
		}
	}
	for _, mode := range modes {
		v.Tallies = append(v.Tallies, *tally[[2]string{e.Baseline.ID, mode}], *tally[[2]string{e.Candidate.ID, mode}])
	}
	b, c := v.Tallies[0], v.Tallies[1]
	broke, silent, unusable, short := 0, 0, 0, false
	for _, t := range v.Tallies {
		short = short || t.Runs != e.Repeat
		unusable += t.Unusable
		if t.Target == c.Target {
			broke, silent = broke+t.Broke, silent+t.Silent
		}
	}
	say := func(status, format string, a ...any) {
		v.Status = status
		v.Reasons = append(v.Reasons, fmt.Sprintf(format, a...))
	}
	switch {
	case broke > 0:
		say(CandidateBroke, "%s broke the contract in %d runs.", c.Target, broke)
	case silent > 0:
		say(CandidateSilent, "%s left a request without an answer in %d runs.", c.Target, silent)
	case unusable > 0 || short:
		say(Inconclusive, "Not every planned run can be used, so nothing is claimed.")
		var why []string
		for w := range trouble {
			why = append(why, w)
		}
		sort.Strings(why)
		for _, w := range why[:min(len(why), 5)] {
			v.Reasons = append(v.Reasons, fmt.Sprintf("%d times %s", trouble[w], w))
		}
	case e.Repeat < 2:
		say(Inconclusive, "One run cannot show that a result repeats.")
	case b.Broke == 0:
		say(NothingBroke, "%s never broke the contract, so there is nothing to compare.", b.Target)
	case b.Broke < b.Runs:
		say(Flaky, "%s broke the contract in only %d of %d coordinated runs.", b.Target, b.Broke, b.Runs)
	case len(rules) > 1:
		say(Flaky, "%s broke different rules in different runs.", b.Target)
	default:
		rule := ""
		for rule = range rules {
		}
		say(Held, "%s broke %s in all %d coordinated runs. %s answered every request correctly in all of its runs.", b.Target, rule, b.Runs, c.Target)
	}
	v.Reasons = append(v.Reasons, "This covers the runs below and no other schedule.")
	return v, all
}

// Decode reads an evidence file from anywhere. The verdict inside must follow
// from the records inside.
func Decode(b []byte) (*Evidence, error) {
	if len(b) > MaxEvidence {
		return nil, fmt.Errorf("evidence is larger than %d bytes", MaxEvidence)
	}
	var e Evidence
	if err := strict(b, &e, EvidenceSchema); err != nil {
		return nil, err
	}
	if err := e.Experiment.Validate(); err != nil {
		return nil, err
	}
	for _, t := range []*Target{&e.Baseline, &e.Candidate} {
		if !targetID.MatchString(t.ID) || !short(t.Label) {
			return nil, errors.New("a version needs an ID and a label")
		}
		if err := t.Service.check(); err != nil {
			return nil, err
		}
	}
	if e.Baseline.ID == e.Candidate.ID {
		return nil, errors.New("both versions have the same ID")
	}
	if e.Repeat < 1 || e.Repeat > MaxRuns {
		return nil, fmt.Errorf("repeat must be 1 to %d", MaxRuns)
	}
	seen := map[string]bool{}
	for _, r := range e.Runs {
		known := r.Target == e.Baseline.ID || r.Target == e.Candidate.ID
		mode := r.Mode == Coordinated || r.Mode == Free && len(e.Experiment.barriers()) > 0
		key := fmt.Sprint(r.Target, r.Mode, r.N)
		if !known || !mode || r.N < 1 || r.N > e.Repeat || seen[key] {
			return nil, fmt.Errorf("run %s %s %d does not belong here", r.Target, r.Mode, r.N)
		}
		seen[key] = true
	}
	v, _ := e.Judge()
	x, _ := json.Marshal(v)
	y, _ := json.Marshal(e.Verdict)
	if !bytes.Equal(x, y) {
		return nil, fmt.Errorf("the stored verdict %q does not follow from the records, which give %q", e.Verdict.Status, v.Status)
	}
	return &e, nil
}

// strict decodes one JSON value of a known schema, without unknown or repeated keys.
func strict(b []byte, v any, schema string) error {
	var head struct {
		Schema string `json:"schema"`
	}
	if err := json.Unmarshal(b, &head); err != nil {
		return err
	}
	if head.Schema != schema {
		return fmt.Errorf("schema %q, this build reads %q", head.Schema, schema)
	}
	if err := history.CheckShape(b, 16); err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(v)
}

// DecodeExperiment reads a workload file.
func DecodeExperiment(b []byte) (*Experiment, error) {
	var e Experiment
	if err := strict(b, &e, ExperimentSchema); err != nil {
		return nil, err
	}
	return &e, e.Validate()
}

// Is reports whether a file claims to be evidence of external runs, any version.
func Is(b []byte) bool {
	var head struct {
		Schema string `json:"schema"`
	}
	return json.Unmarshal(b, &head) == nil && strings.HasPrefix(head.Schema, "ackfork.external-evidence/")
}
