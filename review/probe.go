package review

import (
	"errors"
	"slices"

	"ackfork/lab"
)

// Probe asks the paired strategy's own question about any choice of actions, so
// that another reducer can search with it: does the same failure remain, and is
// the candidate still a verified fix, controls included? It counts engine runs
// exactly as the paired strategy does.
type Probe struct{ d *reducer }

// NewProbe checks the full recipe first, as every reduction does.
func NewProbe(r lab.Recipe, baseline, candidate Runner, l Limits) (*Probe, error) {
	d := newReducer(r, baseline, candidate, Paired, l)
	d.begin()
	if d.Error != "" {
		return nil, errors.New(d.Error)
	}
	return &Probe{d}, nil
}

// Free lists the actions that may be removed.
func (p *Probe) Free() []string { return p.d.free() }

// Calls is the number of engine runs so far.
func (p *Probe) Calls() int { return p.d.Calls }

// With returns the recipe with only the chosen free actions, and all pinned ones.
func (p *Probe) With(keep []string) lab.Recipe {
	var gone []string
	for _, id := range p.Free() {
		if !slices.Contains(keep, id) {
			gone = append(gone, id)
		}
	}
	return drop(p.d.Original, gone...)
}

// Test answers for that recipe. ok is false once the limit is reached.
func (p *Probe) Test(keep []string) (yes, ok bool) {
	if len(keep) == len(p.Free()) {
		return true, true // checked by NewProbe
	}
	x, ok := p.d.evaluate(p.With(keep), "outside proposal")
	return x.Accepted, ok
}
