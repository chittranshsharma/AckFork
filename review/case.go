package review

import (
	"bytes"
	"encoding/json"
	"fmt"

	"ackfork/history"
	"ackfork/lab"
	"ackfork/teaching"
)

const (
	CaseSchema = "ackfork.case/v1"
	MaxCase    = 32 << 20
)

type Pair struct {
	Baseline  *lab.Trace `json:"baseline"`
	Candidate *lab.Trace `json:"candidate"`
}

// Case is a data-only incident record. Its verdicts are a convenience for
// reading. Verification throws them away and starts from the observations.
type Case struct {
	Schema        string           `json:"schema"`
	Name          string           `json:"name"`
	Engine        string           `json:"engine"`
	Contract      history.Contract `json:"contract"`
	Provenance    string           `json:"provenance"`
	Full          *Pair            `json:"full,omitempty"`
	Reduced       *Pair            `json:"reduced,omitempty"`
	Import        *history.File    `json:"import,omitempty"`
	Reduction     *Reduction       `json:"reduction,omitempty"`
	Review        *Review          `json:"review,omitempty"`
	ReducedReview *Review          `json:"reducedReview,omitempty"`
	Audit         *history.Report  `json:"audit,omitempty"`
	Reproduce     []string         `json:"reproduce"`
}

// NewCase packs a review and, if there is one, its reduction.
func NewCase(v *Review, d *Reduction, reduced *Review) Case {
	c := Case{Schema: CaseSchema, Name: v.Recipe.Name, Engine: lab.Engine, Contract: history.OneShot(v.Recipe.Resource), Review: v, Reduction: d, ReducedReview: reduced,
		Provenance: "Synthetic lab run. Network, clock, disks and faults are simulated. The faulty version is wrong on purpose.",
		Reproduce:  []string{"go run ./cmd/ackfork verify -replay case.json"}}
	if v.Traces[0] != nil && v.Traces[1] != nil {
		c.Full = &Pair{v.Traces[0], v.Traces[1]}
	}
	if reduced != nil && reduced.Traces[0] != nil && reduced.Traces[1] != nil {
		c.Reduced = &Pair{reduced.Traces[0], reduced.Traces[1]}
	}
	return c
}

// NewAuditCase packs a client history. It can never carry a fix verdict.
func NewAuditCase(f *history.File) Case {
	r := history.Audit(f)
	return Case{Schema: CaseSchema, Name: f.Envelope.Experiment, Engine: lab.Engine, Contract: f.Envelope.Contract, Import: f, Audit: &r,
		Provenance: "Imported client history (" + f.Envelope.Provenance.Kind + "). Nothing is known about the servers behind it.",
		Reproduce:  []string{"go run ./cmd/ackfork verify case.json"}}
}

// Verification is what a case proves when its stored verdicts are ignored. It
// shows the records are consistent, not that they are authentic.
type Verification struct {
	Status        string   `json:"status"` // verified | mismatch | invalid | unsupported
	Consistent    bool     `json:"consistent"`
	Decision      string   `json:"decision,omitempty"`
	Reduced       string   `json:"reduced,omitempty"`
	Audit         string   `json:"audit,omitempty"`
	Replayed      int      `json:"replayed"` // traces regenerated event for event
	Discrepancies []string `json:"discrepancies"`
	Notes         []string `json:"notes"`
}

// VerifyCase recomputes every verdict from the recorded observations. With
// replay it also runs the recipes again on this engine.
func VerifyCase(b []byte, replay bool) (v Verification) {
	v = Verification{Status: "invalid", Discrepancies: []string{}, Notes: []string{}}
	defer func() {
		if p := recover(); p != nil {
			v.Status, v.Consistent = "invalid", false
			v.Discrepancies = append(v.Discrepancies, fmt.Sprintf("malformed case: %v", p))
		}
	}()
	differ := func(format string, a ...any) { v.Discrepancies = append(v.Discrepancies, fmt.Sprintf(format, a...)) }
	if len(b) > MaxCase {
		differ("case larger than %d bytes", MaxCase)
		return
	}
	var head struct {
		Schema string `json:"schema"`
	}
	if err := json.Unmarshal(b, &head); err != nil {
		differ("%v", err)
		return
	}
	if head.Schema != CaseSchema {
		v.Status = "unsupported"
		differ("schema %q, this build reads %q", head.Schema, CaseSchema)
		return
	}
	if err := history.CheckShape(b, 32); err != nil { // the page and this program must read the same values
		differ("%v", err)
		return
	}
	var c Case
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		differ("%v", err)
		return
	}
	if c.Full == nil && c.Import == nil {
		differ("the case holds no observations")
		return
	}

	pair := func(name string, p *Pair, stored *Review) string {
		if p.Baseline == nil || p.Candidate == nil {
			differ("%s: a trace is missing", name)
			return ""
		}
		if !sameJSON(p.Baseline.Recipe, p.Candidate.Recipe) {
			differ("%s: the two versions ran different recipes", name)
		}
		var sides [2]Side
		for i, t := range []*lab.Trace{p.Baseline, p.Candidate} {
			if err := t.Recipe.Validate(); err != nil {
				differ("%s: %v", name, err)
				return ""
			}
			if c.Contract != t.History.Envelope.Contract {
				differ("%s: the stated contract is not the one trace %d ran under", name, i+1)
			}
			if !t.Sound() {
				differ("%s: trace %d was changed after it was recorded", name, i+1)
			}
			sides[i] = Judge(Build{}, t)
			if replay {
				who := teaching.All[t.Policy]
				if t.Engine != lab.Engine || who == nil {
					differ("%s: %q on %q cannot be replayed here", name, t.Policy, t.Engine)
					continue
				}
				again, err := lab.Run(t.Recipe, who)
				if err != nil || again.Digest != t.Digest {
					differ("%s: replaying trace %d gave different events", name, i+1)
					continue
				}
				v.Replayed++
			}
		}
		got, _ := decide(&sides[0], &sides[1])
		who := teaching.All[p.Candidate.Policy]
		if stored == nil {
			if got == Fixed || got == BothLegal {
				if !replay || who == nil {
					v.Notes = append(v.Notes, name+": no control runs are recorded, so this shows no fix. Replaying the case runs them.")
					return Inconclusive
				}
				for _, k := range controls(p.Candidate.Recipe, InProcess{Who: who}) {
					if !k.OK {
						got = ControlFailed
					}
				}
			}
			return got
		}
		if !sameJSON(stored.Recipe, p.Baseline.Recipe) {
			differ("%s: the stored review names a different recipe", name)
		}
		if got == Fixed || got == BothLegal {
			ran := stored.Controls
			if replay && who != nil {
				ran = controls(p.Candidate.Recipe, InProcess{Who: who})
				if !sameJSON(ran, stored.Controls) {
					differ("%s: stored control runs do not match a rerun", name)
				}
			} else {
				v.Notes = append(v.Notes, name+": control runs are recorded, not rechecked here.")
			}
			for _, k := range ran {
				if !k.OK {
					got = ControlFailed
				}
			}
			if len(ran) == 0 {
				differ("%s: a %q decision needs control runs", name, got)
			}
		}
		if stored.Decision != got {
			differ("%s: stored decision %q, observations give %q", name, stored.Decision, got)
		}
		for i, s := range []*Side{stored.Baseline, stored.Candidate} {
			if s == nil {
				continue
			}
			sides[i].Build = s.Build
			if !sameJSON(*s, sides[i]) {
				differ("%s: stored results for version %d do not match its observations", name, i+1)
			}
		}
		return got
	}
	if c.Review != nil && c.Full == nil || c.ReducedReview != nil && c.Reduced == nil || c.Audit != nil && c.Import == nil {
		differ("a stored verdict has no observations behind it")
	}
	if c.Reduced != nil && c.Reduction != nil && c.Full != nil && c.Full.Baseline != nil && c.Reduced.Baseline != nil &&
		(!sameJSON(c.Reduction.Reduced, c.Reduced.Baseline.Recipe) || !sameJSON(c.Reduction.Original, c.Full.Baseline.Recipe)) {
		differ("the reduction describes other recipes")
	}
	v.Notes = append(v.Notes, "Build identities, provenance and the reduction log are statements by the author. Nothing here checks them.")
	if c.Full != nil {
		v.Decision = pair("full case", c.Full, c.Review)
	}
	if c.Reduced != nil {
		v.Reduced = pair("reduced case", c.Reduced, c.ReducedReview)
	}
	if c.Import != nil {
		r := history.Audit(c.Import)
		v.Audit = r.Status
		if c.Contract != c.Import.Envelope.Contract {
			differ("the stated contract is not the one in the history")
		}
		if c.Audit != nil && !sameJSON(*c.Audit, r) {
			differ("stored audit %q, records give %q", c.Audit.Status, r.Status)
		}
	}
	v.Consistent = len(v.Discrepancies) == 0
	v.Status = "mismatch"
	if v.Consistent {
		v.Status = "verified"
	}
	return
}
