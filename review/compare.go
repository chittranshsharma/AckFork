package review

import (
	"fmt"
	"slices"
	"strings"

	"ackfork/history"
	"ackfork/lab"
)

// Decisions. Only Fixed supports signing off a change, and only for the case at hand.
const (
	Fixed          = "fixed-on-this-case"
	BothLegal      = "both-legal"
	StillFailing   = "still-failing"
	Different      = "different-violation"
	Regressed      = "regressed"
	Stalled        = "stalled"
	ControlFailed  = "control-failed"
	Inconclusive   = "inconclusive"
	NotComparable  = "not-comparable"
	Infrastructure = "infrastructure-error"
)

type Control struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Text   string `json:"text"`
	Winner string `json:"winner,omitempty"`
}

// Review is a two-version comparison of one recipe.
type Review struct {
	Recipe    lab.Recipe `json:"recipe"`
	Separate  bool       `json:"separate"` // two executables ran. Otherwise this only compares policies inside one program.
	Decision  string     `json:"decision"`
	Reasons   []string   `json:"reasons"`
	Baseline  *Side      `json:"baseline,omitempty"`
	Candidate *Side      `json:"candidate,omitempty"`
	Controls  []Control  `json:"controls"`

	Traces [2]*lab.Trace `json:"-"`
}

// Compare gives both versions the same external inputs and judges each alone
// before comparing. A difference in winners is not a defect, and matching
// answers are not evidence of correctness.
func Compare(r lab.Recipe, baseline, candidate Runner) *Review {
	v := &Review{Recipe: r, Separate: baseline.Build().Separate && candidate.Build().Separate, Reasons: []string{}, Controls: []Control{}}
	give := func(decision, format string, a ...any) *Review {
		v.Decision = decision
		v.Reasons = append(v.Reasons, fmt.Sprintf(format, a...))
		return v
	}
	bt, err := baseline.Run(r)
	if err != nil {
		return give(Infrastructure, "Baseline: %v", err)
	}
	ct, err := candidate.Run(r)
	if err != nil {
		return give(Infrastructure, "Candidate: %v", err)
	}
	b, c := Judge(baseline.Build(), bt), Judge(candidate.Build(), ct)
	v.Baseline, v.Candidate, v.Traces = &b, &c, [2]*lab.Trace{bt, ct}

	for i, x := range []Runner{baseline, candidate} {
		again, err := x.Run(r)
		if err != nil {
			return give(Infrastructure, "%s, second run: %v", x.Build().ID, err)
		}
		if again.Digest != v.Traces[i].Digest {
			return give(Inconclusive, "%s gave two different runs for one recipe.", x.Build().ID)
		}
	}
	var reason string
	v.Decision, reason = decide(&b, &c)
	v.Reasons = append(v.Reasons, reason)
	if v.Decision != Fixed && v.Decision != BothLegal {
		return v
	}
	v.Controls = controls(r, candidate)
	if why := failed(v.Controls); why != "" {
		return give(ControlFailed, "%s", why)
	}
	return v
}

// decide classifies two judged sides. It reads results only, never build names.
func decide(b, c *Side) (string, string) {
	for _, s := range []*Side{b, c} {
		if s.Contract.Error != "" {
			return Infrastructure, s.Contract.Error
		}
		if s.Evidence.Status == "incompatible" {
			return NotComparable, "An external input could not be applied: " + strings.Join(s.Evidence.Notes, "; ") + "."
		}
	}
	bad, broken := b.Failure(), c.breaking()
	switch {
	case bad != nil && bad.Rule == Stranded && c.Progress.Stranded != nil && broken == nil:
		return StillFailing, "Both versions leave a request behind: " + c.Progress.Stranded.Text
	case broken != nil && bad == nil:
		return Regressed, "Only the candidate breaks the contract: " + broken.Text
	case broken != nil && bad.Rule == broken.Rule:
		return StillFailing, "Both versions break the same rule: " + broken.Text
	case broken != nil:
		return Different, "The original symptom is gone, and a new one took its place: " + broken.Text
	case c.Contract.Contract != history.Legal || c.Progress.Status == "unknown":
		return Inconclusive, "The candidate's history does not support a verdict."
	case c.Progress.Status == "failed":
		return Stalled, "The candidate shows no contradiction, but it did not do its job: " + c.Progress.firstFailure()
	case len(c.Contract.Unresolved) > 0: // also a request that the recipe does not ask about
		return Stalled, "The candidate shows no contradiction, but it never answered " + strings.Join(c.Contract.Unresolved, ", ") + "."
	case c.Invariants.Status == "violation":
		return Different, "The candidate broke a protocol invariant: " + strings.Join(c.Invariants.Notes, "; ")
	case c.Invariants.Status != "passed" || c.Evidence.Status != "complete":
		return Inconclusive, "The candidate's evidence is incomplete."
	case c.unsupported() != "":
		return Different, "The candidate breaks no promise here, but " + c.unsupported() + "."
	case b.Contract.Contract == history.Inconclusive:
		return Inconclusive, "The baseline's history does not support a verdict."
	case bad == nil:
		return BothLegal, "Neither version breaks the contract here, so this case demonstrates no fix."
	}
	if bad.Rule == Stranded {
		return Fixed, "The baseline leaves a request behind. The candidate keeps the contract and answers everyone in time."
	}
	return Fixed, "The baseline breaks the contract. The candidate keeps it and answers everyone in time."
}

// Signoff is the only headline a case may carry. Both verdicts stay visible.
type Signoff struct {
	OK      bool   `json:"ok"`
	Full    string `json:"full"`
	Reduced string `json:"reduced,omitempty"`
	Text    string `json:"text"`
}

// SignOff combines the full case with its reduction, if there is one. The full
// case decides first: a smaller case can lose the evidence against a candidate.
func SignOff(full, small *Review) Signoff {
	s := Signoff{Full: full.Decision}
	if small != nil {
		s.Reduced = small.Decision
	}
	switch {
	case full.Decision != Fixed && s.Reduced == Fixed:
		s.Text = "Not a fix. The full case is " + full.Decision + ". Only the reduced case passes, because it lost the evidence against the candidate."
	case full.Decision != Fixed:
		s.Text = "Not a fix. The full case is " + full.Decision + "."
	case small != nil && small.Decision != Fixed:
		s.Text = "The full case shows a fix, the reduced one is " + small.Decision + ". Do not present the reduced case as evidence."
	default:
		s.OK, s.Text = true, "Every case that was run shows the fix."
	}
	return s
}

func (p Progress) firstFailure() string {
	for _, k := range p.Checks {
		if !k.OK {
			return k.Text
		}
	}
	return ""
}

func failed(ran []Control) string {
	for _, k := range ran {
		if !k.OK {
			return fmt.Sprintf("Control %q failed: %s", k.Name, k.Text)
		}
	}
	return ""
}

// controls run the candidate where nothing is wrong, where the other buyer
// should win, and on a seed the case was not built from.
func controls(r lab.Recipe, candidate Runner) []Control {
	var out []Control
	for _, x := range controlRuns(r) {
		out = append(out, control(x.name, x.r, candidate))
	}
	return out
}

type controlRun struct {
	name string
	r    lab.Recipe
}

func controlRuns(r lab.Recipe) []controlRun {
	return []controlRun{{"no faults", calm(r)}, {"claims swapped", swapped(r)}, {"next seed", neighbor(r)}}
}

// calm is the run without faults. Requests that a branch added belong to it too.
func calm(r lab.Recipe) lab.Recipe {
	r.Actions = slices.Clone(r.Actions)
	for _, c := range r.Cuts {
		for _, a := range c.Do {
			a.At = c.At
			r.Actions = append(r.Actions, a)
		}
	}
	return lab.Calm(r)
}

// swapped is the healthy run with the first two claims trading places.
func swapped(r lab.Recipe) lab.Recipe {
	r = calm(r)
	var claims []int
	for i, a := range r.Actions {
		if a.Op == "reserve" {
			claims = append(claims, i)
		}
	}
	if len(claims) > 1 {
		a, b := &r.Actions[claims[0]], &r.Actions[claims[1]]
		a.At, b.At, a.Node, b.Node = b.At, a.At, b.Node, a.Node
	}
	return r
}

func neighbor(r lab.Recipe) lab.Recipe {
	r.Seed++
	r.Parent = nil
	return r
}

func control(name string, r lab.Recipe, candidate Runner) Control {
	t, err := candidate.Run(r)
	if err != nil {
		return Control{Name: name, Text: err.Error()}
	}
	s := Judge(candidate.Build(), t)
	k := Control{Name: name, OK: s.Problem() == ""}
	for _, o := range s.Contract.Operations {
		if o.Result == "confirmed" {
			k.Winner = o.Buyer
		}
	}
	k.Text = fmt.Sprintf("contract %s, progress %s, %s won", s.Contract.Contract, s.Progress.Status, k.Winner)
	if !k.OK {
		k.Text = s.Problem()
	}
	return k
}
