package review

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"

	"ackfork/history"
	"ackfork/lab"
	"ackfork/teaching"
)

const (
	CaseSchema  = "ackfork.case/v2" // what this build writes
	CaseSchema1 = "ackfork.case/v1" // read as before: no sign-off, and an abandoned request is no failure of its own
	MaxCase     = 32 << 20
)

// bind records the association between a version alias, binary metadata
// and the trace in this particular role. A publisher signature or rebuild
// is still needed to independently establish the origin of a file.
func bind(role string, t *lab.Trace, s *Side) string {
	if s == nil || t == nil || t.Schema == lab.TraceSchema1 {
		return ""
	}
	b, _ := json.Marshal([]any{"ackfork.binding/v1", role, t.Identity, s.Build})
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func bindPair(v *Review) *Pair {
	a, b := v.Traces[0], v.Traces[1]
	return &Pair{a, b, bind("baseline", a, v.Baseline), bind("candidate", b, v.Candidate)}
}

type Pair struct {
	Baseline         *lab.Trace `json:"baseline"`
	Candidate        *lab.Trace `json:"candidate"`
	BaselineBinding  string     `json:"baselineBinding,omitempty"`
	CandidateBinding string     `json:"candidateBinding,omitempty"`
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
	Signoff       *Signoff         `json:"signoff,omitempty"`
	Audit         *history.Report  `json:"audit,omitempty"`
	Reproduce     []string         `json:"reproduce"`
}

// NewCase packs a review and, if there is one, its reduction.
func NewCase(v *Review, d *Reduction, reduced *Review) Case {
	c := Case{Schema: CaseSchema, Name: v.Recipe.Name, Engine: lab.Engine, Contract: history.OneShot(v.Recipe.Resource), Review: v, Reduction: d, ReducedReview: reduced,
		Provenance: "Synthetic lab run. Network, clock, disks and faults are simulated. The faulty version is wrong on purpose.",
		Reproduce:  []string{"go run ./cmd/ackfork verify -replay case.json"}}
	s := SignOff(v, reduced)
	c.Signoff = &s
	if v.Traces[0] != nil && v.Traces[1] != nil {
		c.Full = bindPair(v)
	}
	if reduced != nil && reduced.Traces[0] != nil && reduced.Traces[1] != nil {
		c.Reduced = bindPair(reduced)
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
	Signoff       *Signoff `json:"signoff,omitempty"` // of a comparison
	Replayed      int      `json:"replayed"`          // traces regenerated event for event
	Discrepancies []string `json:"discrepancies"`
	Notes         []string `json:"notes"`
}

// DecodeCase reads the fields of a case. It checks nothing else.
func DecodeCase(b []byte) (*Case, error) {
	var c Case
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return nil, err
	}
	return &c, nil
}

// VerifyCase recomputes every verdict from the recorded observations. With
// replay it also runs the recipes again on this engine.
func VerifyCase(b []byte, replay bool) Verification {
	return VerifyWithCheckpoints(context.Background(), b, replay, nil)
}

// VerifyWithCheckpoints lets an interactive caller retain the fresh replays.
func VerifyWithCheckpoints(ctx context.Context, b []byte, replay bool, store *lab.Store) (v Verification) {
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
	if head.Schema != CaseSchema && head.Schema != CaseSchema1 {
		v.Status = "unsupported"
		differ("schema %q, this build reads %q and %q", head.Schema, CaseSchema1, CaseSchema)
		return
	}
	if err := history.CheckShape(b, 32); err != nil { // the page and this program must read the same values
		differ("%v", err)
		return
	}
	c, err := DecodeCase(b)
	if err != nil {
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
			if c.Schema == CaseSchema1 {
				sides[i].Progress.Stranded = nil
			}
			if replay {
				who := teaching.All[t.Policy]
				if t.Engine != lab.Engine || who == nil {
					differ("%s: %q on %q cannot be replayed here", name, t.Policy, t.Engine)
					continue
				}
				var again *lab.Trace
				var err error
				if store == nil {
					again, err = lab.Run(t.Recipe, who)
				} else {
					again, err = store.Replay(ctx, t, who)
				}
				if err != nil || again.Digest != t.Digest {
					differ("%s: replaying trace %d gave different events", name, i+1)
					continue
				}
				v.Replayed++
			}
		}
		got, why := decide(&sides[0], &sides[1])
		reasons := []string{why}
		who := teaching.All[p.Candidate.Policy]
		if stored == nil {
			if got == Fixed || got == BothLegal {
				if !replay || who == nil {
					v.Notes = append(v.Notes, name+": no control runs are recorded, so this shows no fix. Replaying the case runs them.")
					return Inconclusive
				}
				if failed(controls(p.Candidate.Recipe, InProcess{Who: who})) != "" {
					got = ControlFailed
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
			if why := failed(ran); why != "" {
				got, reasons = ControlFailed, append(reasons, why)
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
			tr := []*lab.Trace{p.Baseline, p.Candidate}[i]
			binding := []string{p.BaselineBinding, p.CandidateBinding}[i]
			if binding != bind([]string{"baseline", "candidate"}[i], tr, s) {
				differ("%s: build identity for version %d does not match its trace", name, i+1)
			} else if tr.Schema == lab.TraceSchema1 {
				v.Notes = append(v.Notes, name+": legacy trace has no policy or build identity binding.")
			}
			// The versions of this program have names, and a trace says which one ran.
			if t := []*lab.Trace{p.Baseline, p.Candidate}[i]; teaching.All[s.Build.ID] != nil && s.Build.ID != t.Policy {
				differ("%s: version %d is called %q, and %q made its events", name, i+1, s.Build.ID, t.Policy)
			}
			if !sameJSON(*s, sides[i]) {
				differ("%s: stored results for version %d do not match its observations", name, i+1)
			}
		}
		if c.Schema == CaseSchema1 {
			return got // its wording was another
		}
		if !slices.Equal(stored.Reasons, reasons) {
			differ("%s: the stored reasons are not the ones that the observations give", name)
		}
		if b, k := stored.Baseline, stored.Candidate; b != nil && k != nil && stored.Separate != (b.Build.Separate && k.Build.Separate) {
			differ("%s: it is wrong about whether two programs ran", name)
		}
		return got
	}
	if c.Reduced != nil && c.Full == nil {
		differ("a reduced case needs the full case it came from")
	}
	if c.Review != nil && c.Full == nil || c.ReducedReview != nil && c.Reduced == nil || c.Audit != nil && c.Import == nil {
		differ("a stored verdict has no observations behind it")
	}
	if d := c.Reduction; d != nil {
		// A branch forgets its parent when it is reduced, so only the inputs count.
		same := func(r lab.Recipe, p *Pair) bool {
			if p == nil || p.Baseline == nil {
				return false
			}
			q := p.Baseline.Recipe
			r.Parent, q.Parent = nil, nil
			return sameJSON(r, q)
		}
		switch {
		case !same(d.Original, c.Full) || c.Reduced != nil && !same(d.Reduced, c.Reduced):
			differ("the reduction describes other recipes")
		case d.Error != "" && (c.Reduced != nil || d.OneMinimal):
			differ("the reduction says that it failed, and it has a result")
		case !KnownStrategy(d.Strategy):
			differ("there is no reduction strategy %q", d.Strategy)
		}
	}
	v.Notes = append(v.Notes, "This part does not check build identities, provenance or the reduction log. The levels below say what was checked.")
	if c.Full != nil {
		v.Decision = pair("full case", c.Full, c.Review)
	}
	if c.Reduced != nil {
		v.Reduced = pair("reduced case", c.Reduced, c.ReducedReview)
	}
	if c.Full != nil {
		var small *Review
		if c.Reduced != nil {
			small = &Review{Decision: v.Reduced}
		}
		s := SignOff(&Review{Decision: v.Decision}, small)
		v.Signoff = &s
		if c.Signoff != nil && c.Schema == CaseSchema1 {
			differ("version 1 cases have no sign-off")
		} else if c.Signoff != nil && c.Review == nil {
			differ("a sign-off has no review behind it")
		} else if c.Signoff != nil && *c.Signoff != s {
			differ("stored sign-off %q, observations give %q", c.Signoff.Text, s.Text)
		}
	} else if c.Signoff != nil {
		differ("a sign-off has no observations behind it")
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
