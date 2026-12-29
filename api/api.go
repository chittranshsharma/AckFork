// Package api is the one request surface of AckFork. The localhost server and
// the in-browser engine both call Handle, so they cannot drift apart.
package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"

	"ackfork/history"
	"ackfork/lab"
	"ackfork/review"
	"ackfork/teaching"
)

// Engine answers requests. Registry and Root are set only by the local server.
type Engine struct {
	Registry *review.Registry
	Root     string // module root, needed to run exported tests
}

// Error is a refusal the caller can fix.
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

func bad(format string, a ...any) error { return &Error{fmt.Sprintf(format, a...)} }

type Info struct {
	Engine    string         `json:"engine"`
	Local     bool           `json:"local"`     // a local server, not the browser build
	CanVerify bool           `json:"canVerify"` // exported tests can be compiled and run here
	Builds    []review.Build `json:"builds"`
	Policies  []review.Build `json:"policies"`
	Scenarios []lab.Recipe   `json:"scenarios"`
	Profiles  []string       `json:"profiles"`
	Limits    map[string]int `json:"limits"`
}

// Run is one execution with its judgment.
type Run struct {
	Trace  *lab.Trace  `json:"trace"`
	Side   review.Side `json:"side"`
	Shared int         `json:"shared,omitempty"` // events a fork has in common with its parent
}

type Pairing struct {
	Review    *review.Review    `json:"review"`
	Baseline  *lab.Trace        `json:"baseline"`
	Candidate *lab.Trace        `json:"candidate"`
	Reduction *review.Reduction `json:"reduction,omitempty"`
}

type query struct {
	Recipe    json.RawMessage `json:"recipe"`
	Policy    string          `json:"policy"`
	Profile   string          `json:"profile"`
	Seed      int64           `json:"seed"`
	At        int             `json:"at"`
	Actions   []lab.Action    `json:"actions"`
	Baseline  string          `json:"baseline"`
	Candidate string          `json:"candidate"`
	Separate  bool            `json:"separate"`
	Strategy  string          `json:"strategy"`
	Budget    int             `json:"budget"`
	Name      string          `json:"name"`
	Reduce    bool            `json:"reduce"`
}

const maxBudget = 2000

var labels = map[string]string{
	"safe": "Replies after commit", "early": "Early confirmation", "stale": "Stale local read",
	"silent": "Never answers claims", "refuse": "Refuses every claim",
}

func policy(id string) (review.InProcess, error) {
	if id == "" {
		id = "safe"
	}
	who, ok := teaching.All[id]
	if !ok {
		return review.InProcess{}, bad("unknown policy %q", id)
	}
	return review.InProcess{Who: who, Label: labels[id]}, nil
}

// Handle answers one request. path has no leading slash.
func (g *Engine) Handle(path string, body []byte) (any, error) {
	switch path {
	case "info":
		return g.info(), nil
	case "audit":
		return audit(body)
	case "verify":
		return review.VerifyCase(body, true), nil
	case "trace":
		return open(body)
	}
	var q query
	if len(body) > lab.MaxRecipe*2 {
		return nil, bad("request larger than %d bytes", lab.MaxRecipe*2)
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if err := d.Decode(&q); err != nil {
		return nil, bad("request: %v", err)
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, bad("request: trailing data")
	}
	if path == "generate" {
		if !slices.Contains(lab.Profiles, q.Profile) {
			return nil, bad("unknown profile %q", q.Profile)
		}
		r := lab.Generate(q.Profile, q.Seed)
		if err := r.Validate(); err != nil {
			return nil, bad("%v", err)
		}
		return r, nil
	}
	r, err := lab.DecodeRecipe(q.Recipe)
	if err != nil {
		return nil, bad("%v", err)
	}
	switch path {
	case "run":
		p, err := policy(q.Policy)
		if err != nil {
			return nil, err
		}
		return run(r, p)
	case "fork":
		return fork(r, q)
	case "review", "case", "export", "export/verify":
		return g.pair(path, r, q)
	}
	return nil, bad("unknown request %q", path)
}

func (g *Engine) info() Info {
	i := Info{Engine: lab.Engine, Local: g.Registry != nil, CanVerify: g.Root != "", Builds: []review.Build{}, Scenarios: lab.Scenarios(), Profiles: lab.Profiles,
		Limits: map[string]int{"horizon": lab.MaxHorizon, "actions": lab.MaxActions, "budget": maxBudget, "history": history.MaxRows * 512, "case": review.MaxCase}}
	if g.Registry != nil {
		i.Builds = g.Registry.List()
	}
	for _, id := range []string{"safe", "early", "stale", "silent", "refuse"} {
		p, _ := policy(id)
		i.Policies = append(i.Policies, p.Build())
	}
	return i
}

func audit(b []byte) (any, error) {
	f, err := history.Parse(bytes.NewReader(b))
	out := struct {
		Report history.Report `json:"report"`
		File   *history.File  `json:"file,omitempty"`
		Case   *review.Case   `json:"case,omitempty"`
	}{Report: history.AuditBytes(b), File: f}
	if err == nil {
		c := review.NewAuditCase(f)
		out.Case = &c
	}
	return out, nil
}

// open judges a downloaded trace again. Its stored numbers are not trusted.
func open(b []byte) (any, error) {
	var t lab.Trace
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&t); err != nil {
		return nil, bad("trace: %v", err)
	}
	if t.Schema != lab.TraceSchema {
		return nil, bad("trace schema %q, this build reads %q", t.Schema, lab.TraceSchema)
	}
	if err := t.Recipe.Validate(); err != nil {
		return nil, bad("%v", err)
	}
	if !t.Sound() {
		return nil, bad("this trace was changed after it was recorded")
	}
	return &Run{Trace: &t, Side: review.Judge(review.Build{ID: t.Policy, Label: "Imported run"}, &t)}, nil
}

func run(r lab.Recipe, p review.InProcess) (*Run, error) {
	t, err := p.Run(r)
	if err != nil {
		return nil, bad("%v", err)
	}
	return &Run{Trace: t, Side: review.Judge(p.Build(), t)}, nil
}

func fork(parent lab.Recipe, q query) (any, error) {
	p, err := policy(q.Policy)
	if err != nil {
		return nil, err
	}
	t, err := p.Run(parent)
	if err != nil {
		return nil, bad("%v", err)
	}
	child, err := lab.Fork(t, q.At, q.Actions)
	if err != nil {
		return nil, bad("%v", err)
	}
	out, err := run(child, p)
	if err != nil {
		return nil, err
	}
	for out.Shared < len(t.Events) && t.Events[out.Shared].At <= q.At {
		a, _ := json.Marshal(t.Events[out.Shared])
		b, _ := json.Marshal(out.Trace.Events[out.Shared])
		if !bytes.Equal(a, b) {
			return nil, errors.New("the fork changed its own past")
		}
		out.Shared++
	}
	return out, nil
}

func (g *Engine) runner(id string, separate bool) (review.Runner, error) {
	if !separate {
		return policy(id)
	}
	if g.Registry == nil {
		return nil, bad("separate builds need the local server")
	}
	p, err := g.Registry.Get(id)
	if err != nil {
		return nil, bad("%v. Run: go run ./cmd/ackfork build", err)
	}
	return p, nil
}

func (g *Engine) pair(path string, r lab.Recipe, q query) (any, error) {
	b, err := g.runner(q.Baseline, q.Separate)
	if err != nil {
		return nil, err
	}
	c, err := g.runner(q.Candidate, q.Separate)
	if err != nil {
		return nil, err
	}
	v := review.Compare(r, b, c)
	var d *review.Reduction
	var small *review.Review
	if q.Reduce {
		if q.Budget == 0 {
			q.Budget = 600
		}
		if q.Strategy == "" {
			q.Strategy = review.Paired
		}
		if q.Budget < 1 || q.Budget > maxBudget || !review.KnownStrategy(q.Strategy) {
			return nil, bad("budget must be 1 to %d and strategy paired, recovery-aware or baseline-only", maxBudget)
		}
		x := review.Reduce(r, b, c, q.Strategy, review.Limits{Calls: q.Budget})
		if d = &x; x.Error != "" {
			if path == "review" {
				return Pairing{Review: v, Baseline: v.Traces[0], Candidate: v.Traces[1], Reduction: d}, nil
			}
			return nil, bad("%s", x.Error)
		}
		small = review.Compare(x.Reduced, b, c)
	}
	switch path {
	case "review":
		if small != nil {
			v = small
		}
		return Pairing{Review: v, Baseline: v.Traces[0], Candidate: v.Traces[1], Reduction: d}, nil
	case "case":
		return review.NewCase(v, d, small), nil
	}
	x, err := review.Export(q.Name, v, small)
	if err != nil {
		return nil, bad("%v", err)
	}
	if path == "export" {
		return x, nil
	}
	if g.Root == "" {
		return nil, bad("running the exported test needs the local server and a Go toolchain")
	}
	out, err := x.Verify(g.Root)
	if err != nil {
		return nil, err
	}
	return map[string]any{"export": x, "outcomes": out}, nil
}
