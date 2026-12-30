// Package api is the one request surface of AckFork. The localhost server and
// the in-browser engine both call Handle, so they cannot drift apart.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"ackfork/evidence"
	"ackfork/external"
	"ackfork/history"
	"ackfork/lab"
	"ackfork/review"
	"ackfork/teaching"
)

// Engine answers requests. Registry and Root are set only by the local server.
type Engine struct {
	Registry *review.Registry
	Root     string // module root, needed to run exported tests

	runs lab.Store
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

	Strategies []string `json:"strategies"` // for reducing, the default first
}

// Run is one execution with its judgment.
type Run struct {
	Trace  *lab.Trace  `json:"trace"`
	Side   review.Side `json:"side"`
	Shared int         `json:"shared,omitempty"` // events a fork has in common with its parent

	Restore *lab.Restore    `json:"restore,omitempty"` // how a branch got to its starting point
	Change  *lab.Divergence `json:"change,omitempty"`  // what is different from the parent
}

// Point is one exact place in a run and the work under way there.
type Point struct {
	Position lab.Position  `json:"position"`
	Pending  []lab.Pending `json:"pending"` // empty where the run cannot be entered
	Restore  *lab.Restore  `json:"restore,omitempty"`
}

// Pairing is a comparison of the full case. A reduced case never replaces it.
type Pairing struct {
	Review    *review.Review    `json:"review"`
	Baseline  *lab.Trace        `json:"baseline"`
	Candidate *lab.Trace        `json:"candidate"`
	Reduction *review.Reduction `json:"reduction,omitempty"`
	Reduced   *Pairing          `json:"reduced,omitempty"`
	Signoff   review.Signoff    `json:"signoff"` // over both cases
}

func pairing(v *review.Review) *Pairing {
	return &Pairing{Review: v, Baseline: v.Traces[0], Candidate: v.Traces[1], Signoff: review.SignOff(v, nil)}
}

type query struct {
	Recipe    json.RawMessage `json:"recipe"`
	Policy    string          `json:"policy"`
	Profile   string          `json:"profile"`
	Seed      int64           `json:"seed"`
	At        int             `json:"at"`
	Actions   []lab.Action    `json:"actions"`
	Cursor    lab.Cursor      `json:"cursor"`
	Change    lab.Change      `json:"change"`
	Other     json.RawMessage `json:"other"`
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
	"forgetful": "Forgets finished requests", "crossed": "Answers by seat", "stale-install": "Keeps old contents",
	"lost-write": "Ignores failed writes", "parked": "Forgets queued claims",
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
func (g *Engine) Handle(ctx context.Context, path string, body []byte) (any, error) {
	switch path {
	case "info":
		return g.info(), nil
	case "audit":
		return audit(body)
	case "verify":
		return evidence.CheckContext(ctx, body, evidence.Options{Replay: true, Checkpoints: &g.runs}), nil
	case "assure":
		return assure(body)
	case "external":
		return outside(body)
	case "trace":
		return g.open(ctx, body)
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
		if !lab.Generates(q.Profile) {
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
	case "cursor", "branch", "diverge":
		return g.travel(ctx, path, r, q)
	case "review", "case", "export", "export/verify":
		return g.pair(ctx, path, r, q)
	}
	return nil, bad("unknown request %q", path)
}

func (g *Engine) info() Info {
	i := Info{Engine: lab.Engine, Local: g.Registry != nil, CanVerify: g.Root != "", Builds: []review.Build{}, Scenarios: lab.Scenarios(), Profiles: slices.Concat(lab.Profiles, lab.Families), Strategies: review.Strategies,
		Limits: map[string]int{"horizon": lab.MaxHorizon, "actions": lab.MaxActions, "budget": maxBudget, "history": history.MaxRows * 512, "case": review.MaxCase}}
	if g.Registry != nil {
		i.Builds = g.Registry.List()
	}
	for _, id := range teaching.Names {
		p, _ := policy(id)
		i.Policies = append(i.Policies, p.Build())
	}
	return i
}

// assure checks a file again, now with a key that the person at the screen chose.
func assure(b []byte) (any, error) {
	var q struct {
		File  string `json:"file"`
		Trust string `json:"trust"`
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&q); err != nil {
		return nil, bad("request: %v", err)
	}
	k, err := evidence.PublicKey([]byte(q.Trust))
	if err != nil {
		return nil, bad("trusted key: %v", err)
	}
	return evidence.Check([]byte(q.File), evidence.Options{Replay: true, Trust: k}), nil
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

// Outside is evidence from a real service, judged again from its records.
type Outside struct {
	Evidence    *external.Evidence `json:"evidence"`
	Outcomes    []external.Outcome `json:"outcomes"`
	Unavailable []string           `json:"unavailable"`
}

func outside(b []byte) (any, error) {
	e, err := external.Decode(b)
	if err != nil {
		return nil, bad("%v", err)
	}
	_, all := e.Judge()
	return Outside{e, all, external.Unavailable}, nil
}

// open judges a downloaded trace again. Its stored numbers are not trusted.
func (g *Engine) open(ctx context.Context, b []byte) (any, error) {
	var t lab.Trace
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&t); err != nil {
		return nil, bad("trace: %v", err)
	}
	if t.Schema != lab.TraceSchema && t.Schema != lab.TraceSchema1 {
		return nil, bad("trace schema %q, this build reads %q", t.Schema, lab.TraceSchema)
	}
	if err := t.Recipe.Validate(); err != nil {
		return nil, bad("%v", err)
	}
	if !t.Sound() {
		return nil, bad("this trace was changed after it was recorded")
	}
	// Imported data never supplies a snapshot or an executable. Reconstruct
	// state once using the local built-in only for a matching full recording.
	if who := teaching.All[t.Policy]; who != nil && t.Engine == lab.Engine && !t.Truncated {
		if _, err := g.runs.Replay(ctx, &t, who); err != nil {
			return nil, bad("trace: %v", err)
		}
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

// travel answers questions about one exact point of a run.
func (g *Engine) travel(ctx context.Context, path string, r lab.Recipe, q query) (any, error) {
	p, err := policy(q.Policy)
	if err != nil {
		return nil, err
	}
	refuse := func(err error) (any, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, bad("%v", err)
	}
	l, built, err := g.runs.Open(ctx, r, p.Who)
	if err != nil {
		return refuse(err)
	}
	if path == "diverge" { // two branches, side by side
		other, err := lab.DecodeRecipe(q.Other)
		if err != nil {
			return refuse(err)
		}
		m, _, err := g.runs.Open(ctx, other, p.Who)
		if err != nil {
			return refuse(err)
		}
		return lab.Diverge(l.Trace, m.Trace), nil
	}
	mode := func(how lab.Restore) *lab.Restore {
		if how.Built = built; built > 0 {
			how.Mode = "cold"
		}
		return &how
	}
	if path == "branch" {
		t, how, err := l.Branch(ctx, q.Cursor, q.Change)
		if err != nil {
			return refuse(err)
		}
		d := lab.Diverge(l.Trace, t)
		return &Run{Trace: t, Side: review.Judge(p.Build(), t), Shared: d.Shared, Restore: mode(how), Change: &d}, nil
	}
	if q.Cursor.Event == "" && q.Cursor.Parent == l.Trace.Digest { // a caller cannot know the ID before asking
		q.Cursor = l.Cursor(q.Cursor.Seq, q.Cursor.Side)
	}
	at, err := l.Locate(q.Cursor)
	if err != nil {
		return refuse(err)
	}
	out := &Point{Position: at, Pending: []lab.Pending{}}
	if !at.Exact {
		return out, nil
	}
	items, how, err := l.PendingAt(at)
	if err != nil {
		return refuse(err)
	}
	out.Pending, out.Restore = items, mode(how)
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

// leaving refuses to start another run once nobody waits for the answer. A
// reduction can take hundreds of runs, and each would be a new process.
type leaving struct {
	review.Runner
	ctx context.Context
}

func (l leaving) Volatile() bool { return review.IsVolatile(l.Runner) }

func (l leaving) Run(r lab.Recipe) (*lab.Trace, error) {
	if err := l.ctx.Err(); err != nil {
		return nil, err
	}
	return l.Runner.Run(r)
}

func (g *Engine) pair(ctx context.Context, path string, r lab.Recipe, q query) (any, error) {
	b, err := g.runner(q.Baseline, q.Separate)
	if err != nil {
		return nil, err
	}
	c, err := g.runner(q.Candidate, q.Separate)
	if err != nil {
		return nil, err
	}
	b, c = leaving{b, ctx}, leaving{c, ctx}
	// The viewer requires both traces. An unavailable build must never
	// turn into a successful response with null events.
	compare := func(recipe lab.Recipe) (*review.Review, error) {
		result := review.Compare(recipe, b, c)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if result.Traces[0] == nil || result.Traces[1] == nil {
			return nil, fmt.Errorf("comparison could not finish: %s", strings.Join(result.Reasons, " "))
		}
		return result, nil
	}
	v, err := compare(r)
	if err != nil {
		return nil, err
	}
	out := pairing(v)
	var d *review.Reduction
	var small *review.Review
	if q.Reduce {
		if q.Budget == 0 {
			q.Budget = 600
		}
		if q.Strategy == "" {
			q.Strategy = review.Strategies[0]
		}
		if q.Budget < 1 || q.Budget > maxBudget || !review.KnownStrategy(q.Strategy) {
			return nil, bad("budget must be 1 to %d and strategy %s", maxBudget, strings.Join(review.Strategies, ", "))
		}
		x := review.Reduce(r, b, c, q.Strategy, review.Limits{Calls: q.Budget})
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if d = &x; x.Error != "" {
			if path == "review" {
				out.Reduction = d
				return *out, nil
			}
			return nil, bad("%s", x.Error)
		}
		small, err = compare(x.Reduced)
		if err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err // whatever was decided after the caller left is worth nothing
	}
	switch path {
	case "review":
		// Separate processes remain authoritative for the verdict. Retain a
		// matching local reconstruction for the debugger, never for controls.
		if q.Separate {
			for _, pair := range []*review.Review{v, small} {
				if pair == nil {
					continue
				}
				for _, tr := range pair.Traces {
					if tr == nil || tr.Truncated || tr.Engine != lab.Engine {
						continue
					}
					if who := teaching.All[tr.Policy]; who != nil {
						_, _ = g.runs.Replay(ctx, tr, who) // a mismatch stays recorded-only
					}
				}
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if out.Reduction = d; small != nil {
			out.Reduced, out.Signoff = pairing(small), review.SignOff(v, small)
		}
		return *out, nil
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
	runs, err := x.Verify(g.Root)
	if err != nil {
		return nil, err
	}
	return map[string]any{"export": x, "outcomes": runs}, nil
}
