package lab

import (
	"container/heap"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"sync"
)

// Cursor names one point in a recorded run: just before or just after an event.
// Many events share a tick, so a tick cannot do that.
type Cursor struct {
	Parent string `json:"parent"` // digest of the run
	Seq    int    `json:"seq"`
	Side   string `json:"side"` // before | after
	At     int    `json:"at"`
	Event  string `json:"event"` // ID of the event, from its content
}

// Position is what a cursor means to the scheduler.
type Position struct {
	Cursor Cursor `json:"cursor"`
	Exact  bool   `json:"exact"` // false: the event is part of a larger atomic step
	First  int    `json:"first"` // events recorded by the same step
	Last   int    `json:"last"`
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
	InTick int    `json:"inTick"` // place of the event within its tick, from 1
	OfTick int    `json:"ofTick"`

	unit, events int
}

// Pending is work under way at a cursor.
type Pending struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"` // message | timer | flush | apply | call | answer | input
	At      int      `json:"at"`   // when it is due
	Node    int      `json:"node,omitempty"`
	Msg     *Msg     `json:"msg,omitempty"`
	Request string   `json:"request,omitempty"`
	Result  string   `json:"result,omitempty"`
	Allowed []string `json:"allowed"` // edits that make sense for it
	Why     string   `json:"why,omitempty"`
}

// Restore says how a point was reached, in units of work, so a replay can never
// pass for a restored checkpoint.
type Restore struct {
	Mode       string `json:"mode"`       // warm: the parent was in memory. cold: it was run again for this request
	Built      int    `json:"built"`      // units spent on running the parent again, 0 when warm
	Checkpoint int    `json:"checkpoint"` // unit of the checkpoint used, 0 is the start
	Advanced   int    `json:"advanced"`   // units from the checkpoint to the cursor
	Skipped    int    `json:"skipped"`    // units not repeated thanks to the checkpoint
}

// Change is what a branch does differently.
type Change struct {
	Edits []Edit   `json:"edits,omitempty"`
	Do    []Action `json:"do,omitempty"`
	// Future replaces the inputs that have not happened yet. Nil keeps them.
	Future *[]Action `json:"future,omitempty"`
}

// EventID identifies an event by its content.
func EventID(e Event) string {
	b, err := json.Marshal(e)
	if err != nil {
		panic(err)
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

func prefix(events []Event) string {
	h := sha256.New()
	if err := json.NewEncoder(h).Encode(events); err != nil {
		panic(err)
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

var reasons = map[string]string{
	"boot":     "All nodes start together. There is no earlier point.",
	"branch":   "The changes of a branch happen together, before anything else runs.",
	"persist":  "One disk write is one atomic operation. It cannot be split.",
	"send":     "The network decides a message's fate as it leaves, in one step.",
	"applied":  "The node applies the entry and hands over its answer in one callback.",
	"proposed": "The node writes the entry and hands over its answer in one callback.",
	"close":    "The recorder has stopped. Nothing runs after this point.",
}

const inputReason = "The node takes in one input and changes state in a single step."

// Timeline is a finished run that can be entered at any point between two units
// of work. It is safe for concurrent use, because its checkpoints are only ever
// copied. It covers simulated disks and responders without state of their own.
type Timeline struct {
	Trace  *Trace
	marks  []mark
	points []*Sim // by unit, ascending. The first is the start.
}

// NewTimeline runs a recipe once and keeps at most max checkpoints of it.
func NewTimeline(ctx context.Context, r Recipe, who Responder, max int) (*Timeline, error) {
	s, err := NewSim(r, who, Options{})
	if err != nil {
		return nil, err
	}
	l := &Timeline{points: []*Sim{s.Clone()}}
	every, held := 16, len(s.q)
	step := func() {
		if s.units%every != 0 {
			return
		}
		if len(l.points) >= max || held+len(s.q) > TimelineItems { // drop every other one and go on at half the rate
			kept := l.points[:1]
			for _, p := range l.points[1:] {
				if p.units%(2*every) == 0 {
					kept = append(kept, p)
				}
			}
			clear(l.points[len(kept):])
			l.points, every = kept, 2*every
			held = l.Held()
			if s.units%every != 0 || len(kept) >= max || held+len(s.q) > TimelineItems {
				return
			}
		}
		l.points, held = append(l.points, s.Clone()), held+len(s.q)
	}
	if l.Trace, err = s.finish(ctx, step); err != nil {
		return nil, err
	}
	l.marks = s.marks
	return l, nil
}

// Checkpoints returns how many copies of the run are held.
func (l *Timeline) Checkpoints() int { return len(l.points) }

// Cursor names a point of this run.
func (l *Timeline) Cursor(seq int, side string) Cursor {
	c := Cursor{Parent: l.Trace.Digest, Seq: seq, Side: side}
	if seq >= 1 && seq <= len(l.Trace.Events) {
		e := l.Trace.Events[seq-1]
		c.At, c.Event = e.At, EventID(e)
	}
	return c
}

// Locate resolves a cursor. It never moves it: a point inside an atomic step
// comes back with Exact false and the bounds of that step.
func (l *Timeline) Locate(c Cursor) (Position, error) {
	es := l.Trace.Events
	switch {
	case c.Parent != l.Trace.Digest:
		return Position{}, fmt.Errorf("this cursor belongs to run %.12s, not %.12s", c.Parent, l.Trace.Digest)
	case c.Seq < 1 || c.Seq > len(es):
		return Position{}, fmt.Errorf("there is no event %d, the run has %d", c.Seq, len(es))
	case c.Side != "before" && c.Side != "after":
		return Position{}, fmt.Errorf("a cursor is before or after an event")
	}
	e := es[c.Seq-1]
	if c.At != e.At || c.Event != EventID(e) {
		return Position{}, fmt.Errorf("event %d is not the one this cursor was made for", c.Seq)
	}
	p := Position{Cursor: c}
	lo := sort.Search(len(es), func(i int) bool { return es[i].At >= e.At })
	hi := sort.Search(len(es), func(i int) bool { return es[i].At > e.At })
	p.InTick, p.OfTick = c.Seq-lo, hi-lo
	i := sort.Search(len(l.marks), func(i int) bool { return l.marks[i].last >= c.Seq })
	m := mark{first: c.Seq, last: c.Seq, kind: "close"}
	if i < len(l.marks) {
		m = l.marks[i]
	}
	p.First, p.Last, p.Kind = m.first, m.last, m.kind
	if p.Reason = reasons[m.kind]; p.Reason == "" {
		p.Reason = inputReason
	}
	if c.Side == "before" {
		p.Exact, p.unit, p.events = c.Seq == m.first && m.unit > 0, m.unit-1, m.first-1
	} else {
		p.Exact, p.unit, p.events = c.Seq == m.last && m.kind != "close", m.unit, m.last
	}
	return p, nil
}

// enter copies the closest checkpoint at or before a position and does only the
// work in between.
func (l *Timeline) enter(p Position) (*Sim, Restore, error) {
	if !p.Exact {
		return nil, Restore{}, fmt.Errorf("event %d cannot be entered from this side. %s It covers events %d to %d", p.Cursor.Seq, p.Reason, p.First, p.Last)
	}
	i := sort.Search(len(l.points), func(i int) bool { return l.points[i].units > p.unit }) - 1
	s := l.points[i].Clone()
	r := Restore{Mode: "warm", Checkpoint: s.units, Skipped: s.units}
	for s.units < p.unit && s.Step() {
	}
	r.Advanced = s.ran
	if s.units != p.unit || len(s.t.Events) != p.events {
		return nil, r, fmt.Errorf("the checkpoint did not lead back to event %d", p.Cursor.Seq)
	}
	return s, r, nil
}

// PendingAt lists the work under way at a position, in the order it is due.
func (l *Timeline) PendingAt(p Position) ([]Pending, Restore, error) {
	s, r, err := l.enter(p)
	if err != nil {
		return nil, r, err
	}
	return s.pending(), r, nil
}

// Branch runs a different future from an exact point. The parent is not changed,
// and nothing before the closest checkpoint runs again.
func (l *Timeline) Branch(ctx context.Context, c Cursor, ch Change) (*Trace, Restore, error) {
	p, err := l.Locate(c)
	if err != nil {
		return nil, Restore{}, err
	}
	s, how, err := l.enter(p)
	if err != nil {
		return nil, how, err
	}
	r, done, err := s.child(p, ch)
	if err != nil {
		return nil, how, err
	}
	s.r, s.t.Recipe = r, r
	s.q = slices.DeleteFunc(s.q, func(it item) bool { return it.kind == "action" })
	heap.Init(&s.q)
	s.schedule(done)
	t, err := s.finish(ctx, nil)
	return t, how, err
}

// child writes the recipe of a branch. It replays from tick zero on its own.
// done counts the inputs of the parent that already happened.
func (s *Sim) child(p Position, ch Change) (r Recipe, done int, err error) {
	at := p.Cursor.At
	waiting := map[string]Action{}
	for _, it := range s.q {
		if it.kind == "action" {
			waiting[s.acts[it.action].ID] = s.acts[it.action]
		}
	}
	r = s.r
	r.Schema, r.Actions = RecipeSchema2, []Action{}
	r.Cuts = append([]Cut(nil), s.r.Cuts[:s.cut]...) // later ones belong to the future being replaced
	r.Parent = &Parent{Digest: p.Cursor.Parent, At: at, Seq: p.Cursor.Seq, Side: p.Cursor.Side, Event: p.Cursor.Event}
	keep := map[string]bool{}
	var added []Action
	if ch.Future != nil {
		for _, a := range *ch.Future {
			if old, ok := waiting[a.ID]; ok && reflect.DeepEqual(old, a) {
				keep[a.ID] = true
			} else if a.At <= at {
				return r, 0, fmt.Errorf("input %q is not after tick %d. To act at this very point, use it as an immediate input", a.ID, at)
			} else {
				added = append(added, a)
			}
		}
	}
	for _, a := range s.r.ordered() {
		_, open := waiting[a.ID]
		if !open {
			done++
		}
		if !open || ch.Future == nil || keep[a.ID] {
			r.Actions = append(r.Actions, a)
		}
	}
	r.Actions = append(r.Actions, added...)

	items := s.pending()
	used := map[string]bool{}
	for _, e := range ch.Edits {
		i := slices.IndexFunc(items, func(x Pending) bool { return x.ID == e.Item })
		switch {
		case i < 0:
			return r, 0, fmt.Errorf("%q is not under way at this point. It has been used up, or it does not exist", e.Item)
		case used[e.Item]:
			return r, 0, fmt.Errorf("%q is changed twice", e.Item)
		case !slices.Contains(items[i].Allowed, e.Op):
			return r, 0, fmt.Errorf("%q cannot be changed with %q. %s", e.Item, e.Op, items[i].Why)
		}
		used[e.Item] = true
	}
	do := append([]Action(nil), ch.Do...)
	for i := range do {
		do[i].At = at
	}
	r.Cuts = append(r.Cuts, Cut{Unit: s.units, Events: len(s.t.Events), Prefix: prefix(s.t.Events), At: at, Edits: append([]Edit(nil), ch.Edits...), Do: do})
	return r, done, r.Validate()
}

// apply performs branch point k, counted from 1.
func (s *Sim) apply(k int) {
	c := s.r.Cuts[k-1]
	if len(s.t.Events) != c.Events || prefix(s.t.Events) != c.Prefix || c.At < s.now || len(s.work) > 0 && c.At != s.now || len(s.q) > 0 && s.q[0].at < c.At {
		why := fmt.Sprintf("branch %d: this run is already different before the branch point", k)
		s.t.Skipped = append(s.t.Skipped, why)
		s.record(Event{Kind: "skipped", Note: why})
		return
	}
	s.now = c.At
	for _, e := range c.Edits {
		i := slices.IndexFunc(s.q, func(it item) bool { return s.pendingID(it) == e.Item })
		if i < 0 {
			why := fmt.Sprintf("branch %d: %s is not under way", k, e.Item)
			s.t.Skipped = append(s.t.Skipped, why)
			s.record(Event{Kind: "skipped", Note: why})
			continue
		}
		it := &s.q[i]
		ev := Event{Kind: "edit", Cause: it.cause, Note: e.Item + " arrives now"}
		if it.kind == "deliver" {
			info := brief(it.id, it.msg)
			ev.Msg = &info
		}
		s.ord++
		switch e.Op {
		case "now":
			it.at, it.class, it.ord = s.now, -1, s.ord
		case "hold":
			it.at, it.class, it.ord = e.Until, 1, s.ord
			ev.Note = fmt.Sprintf("%s is held until %d", e.Item, e.Until)
		case "lose":
			it.lost = true
			ev.Note = e.Item + " will be lost"
		}
		s.record(ev)
	}
	heap.Init(&s.q)
	for _, a := range c.Do {
		s.act(a)
	}
}

// vanish is the end of something a branch decided to lose.
func (s *Sim) vanish(it item) {
	const note = "lost by the branch"
	if it.kind == "deliver" {
		info := brief(it.id, it.msg)
		s.record(Event{Kind: "drop", Cause: it.cause, Msg: &info, Note: note})
		return
	}
	a := s.calls[it.request].action
	id := attemptID(a, it.n)
	e := Event{Kind: "reply-lost", Cause: it.cause, Client: a.Client, Request: a.Request, Attempt: id, Note: note}
	if it.kind == "arrive" {
		e.Kind, e.Msg = "drop", &Msg{ID: id, Type: a.Op, To: it.node}
	}
	s.record(e)
}

// pendingID names a queued item, or returns "" if it can no longer have an
// effect. The name depends only on what the item is.
func (s *Sim) pendingID(it item) string {
	live := it.node > 0 && s.hosts[it.node].up && s.hosts[it.node].inc == it.inc
	switch it.kind {
	case "deliver":
		if it.n == 1 {
			return "message " + it.id + " copy"
		}
		return "message " + it.id
	case "timer":
		if live && s.hosts[it.node].raft.Timer == it.n {
			return "timer " + NodeName(it.node)
		}
	case "flush":
		if live {
			return "flush " + NodeName(it.node)
		}
	case "apply":
		if live {
			return fmt.Sprintf("apply %s %d", NodeName(it.node), it.n)
		}
	case "arrive":
		return "call " + attemptID(s.calls[it.request].action, it.n)
	case "answer":
		return "answer " + attemptID(s.calls[it.request].action, it.n) + " from " + NodeName(it.node)
	case "action":
		return "input " + s.acts[it.action].ID
	}
	return ""
}

func (s *Sim) pending() []Pending {
	q := append(queue(nil), s.q...)
	sort.Sort(q)
	out := []Pending{}
	for _, it := range q {
		id := s.pendingID(it)
		if id == "" || it.lost {
			continue
		}
		p := Pending{ID: id, Kind: it.kind, At: it.at, Node: it.node, Allowed: []string{"now", "hold", "lose"}}
		switch it.kind {
		case "deliver":
			info := brief(it.id, it.msg)
			p.Kind, p.Msg = "message", &info
		case "arrive":
			p.Kind, p.Request = "call", s.calls[it.request].action.Request
		case "answer":
			p.Request, p.Result = s.calls[it.request].action.Request, it.out.Result
		case "timer", "flush":
			p.Allowed, p.Why = []string{"now", "hold"}, "It can only come sooner or later."
		case "apply":
			p.Allowed, p.Why = []string{}, "Entries are applied in log order, one after another."
		case "action":
			p.Kind, p.Node = "input", s.acts[it.action].Node
			p.Allowed, p.Why = []string{}, "It is an outside input. Edit the list of later inputs."
		}
		out = append(out, p)
	}
	return out
}

// Limits of a Store.
const (
	StoreRuns     = 8
	StorePoints   = 64
	TimelineItems = 100_000 // pending items in all checkpoints of one run, about 30 MB
	StoreItems    = 200_000 // the same over all runs
)

// Store keeps the timelines used last. Its zero value is ready.
type Store struct {
	mu   sync.Mutex
	runs []kept // least recently used first
}

type kept struct {
	key string
	run *Timeline
}

// Open returns the timeline of a recipe. A miss runs the recipe once, and the
// returned count says what that took. It is 0 when the timeline was in memory.
func (c *Store) Open(ctx context.Context, r Recipe, who Responder) (*Timeline, int, error) {
	return c.load(ctx, r, who, "")
}

// Replay performs an independent replay even if this recipe is cached. Only a
// matching execution can seed checkpoints for later interactive navigation.
func (c *Store) Replay(ctx context.Context, expected *Trace, who Responder) (*Trace, error) {
	if expected.Digest == "" || expected.Engine != Engine || expected.Policy != who.Name() {
		return nil, fmt.Errorf("incompatible replay identity")
	}
	l, _, err := c.load(ctx, expected.Recipe, who, expected.Digest)
	if err != nil {
		return nil, err
	}
	return l.Trace, nil
}

func (c *Store) load(ctx context.Context, r Recipe, who Responder, expected string) (*Timeline, int, error) {
	b, err := json.Marshal([]any{Engine, TraceSchema, who.Name(), fmt.Sprintf("%T", who), r})
	if err != nil {
		return nil, 0, err
	}
	sum := sha256.Sum256(b)
	key := string(sum[:])
	c.mu.Lock()
	if i := slices.IndexFunc(c.runs, func(k kept) bool { return k.key == key }); expected == "" && i >= 0 {
		k := c.runs[i]
		c.runs = append(slices.Delete(c.runs, i, i+1), k)
		c.mu.Unlock()
		return k.run, 0, nil
	}
	c.mu.Unlock()
	l, err := NewTimeline(ctx, r, who, StorePoints) // outside the lock. Two requests may both do it.
	if err != nil {
		return nil, 0, err
	}
	if expected != "" && l.Trace.Digest != expected {
		return nil, 0, fmt.Errorf("the local replay differs from the recorded events")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.runs = slices.DeleteFunc(c.runs, func(k kept) bool { return k.key == key })
	total := l.Held()
	for _, k := range c.runs {
		total += k.run.Held()
	}
	for len(c.runs) > 0 && (len(c.runs) >= StoreRuns || total > StoreItems) {
		total -= c.runs[0].run.Held()
		c.runs = slices.Delete(c.runs, 0, 1)
	}
	c.runs = append(c.runs, kept{key, l})
	return l, max(1, l.Units()), nil
}

// Held returns the pending items in all checkpoints. A checkpoint costs little
// else, because finished events are shared.
func (l *Timeline) Held() (n int) {
	for _, p := range l.points {
		n += len(p.q)
	}
	return n
}

// Held is the sum over all runs.
func (c *Store) Held() (n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, k := range c.runs {
		n += k.run.Held()
	}
	return n
}

// Units returns how much work the whole run took.
func (l *Timeline) Units() int {
	if len(l.marks) == 0 {
		return 0
	}
	return l.marks[len(l.marks)-1].unit
}
