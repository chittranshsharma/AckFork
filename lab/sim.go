package lab

import (
	"container/heap"
	"context"
	"fmt"
	"reflect"
	"sort"
	"sync/atomic"

	"ackfork/history"
	"ackfork/raft"
)

const clientDelay = 5 // ticks between a client and a node, each way

// Local is all a responder may consult: what one node believes on its own.
type Local struct {
	Leader bool
	Known  bool // it knows of a leader, itself or another node
	Owner  string
	Saved  map[string]raft.Saved // answers by request ID. Read only.
}

// Responder decides when a node answers its client. The consensus engine does
// not know which responder is attached.
type Responder interface {
	Name() string
	// Before may answer instead of proposing.
	Before(l Local, c raft.Command) *raft.Outcome
	// Proposed may answer once the entry is on the local disk only.
	Proposed(l Local, c raft.Command) *raft.Outcome
	// Applied turns the committed outcome into a reply. Nil stays silent.
	Applied(c raft.Command, out raft.Outcome) *raft.Outcome
}

// Rebuilder is a fault in how a node comes back. It may damage the volatile
// state after a restart or after a snapshot from the leader was installed. Only
// package teaching implements it.
type Rebuilder interface {
	Rebuild(how string, old, next raft.State) raft.State // how: restart | install
}

// Shrugger is a node that ignores a failed disk write. A correct node stops.
type Shrugger interface{ IgnoresFailedWrites() }

// Safe answers only with an applied outcome.
type Safe struct{}

func (Safe) Name() string                                         { return "safe" }
func (Safe) Before(Local, raft.Command) *raft.Outcome             { return nil }
func (Safe) Proposed(Local, raft.Command) *raft.Outcome           { return nil }
func (Safe) Applied(_ raft.Command, o raft.Outcome) *raft.Outcome { return &o }

// Options connect a run to real storage. The zero value simulates disks only.
type Options struct {
	Boot   []raft.Durable                       // durable state per node, index 0 is node 1
	Save   func(node int, p raft.Persist) error // called at each completed flush
	StopAt int                                  // stop before this tick. 0 runs to the horizon

	// DropSends loses the i-th node message sent from tick DropFrom on, for every set bit i.
	DropFrom  int
	DropSends uint64
}

// item is one scheduled event. Everything pending is plain data, so a
// simulation can be copied at any point.
type item struct {
	at, class, ord int // class 0 is external input, which goes first within a tick. -1 was moved here by a branch
	kind           string
	node, inc      int
	n              int // timer generation, apply index or attempt number
	cause          int
	msg            raft.Message
	id             string
	action         int
	request        string
	out            *raft.Outcome
	hint           int
	lost           bool // a branch decided that this never arrives
}

type queue []item

func (q queue) Len() int { return len(q) }
func (q queue) Less(i, j int) bool {
	a, b := q[i], q[j]
	if a.at != b.at {
		return a.at < b.at
	}
	if a.class != b.class {
		return a.class < b.class
	}
	return a.ord < b.ord
}
func (q queue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *queue) Push(x any)   { *q = append(*q, x.(item)) }
func (q *queue) Pop() any {
	old := *q
	x := old[len(old)-1]
	*q = old[:len(old)-1]
	return x
}

type waiter struct {
	term    int
	request string
	attempt int
	cause   int
}

type effect struct {
	raft.Effect
	cause int
}

type host struct {
	up       bool
	inc      int // incarnation. Callbacks from an older one are dropped.
	raft     raft.State
	disk     raft.Durable
	out      []effect // effects not performed yet, in order
	flushing bool
	waiting  map[int]waiter // by log index
	crashAt  string
	quietTo  int // replies are lost until this tick
	slowTo   int // replies take slowBy more ticks until this tick
	slowBy   int
	failing  bool // the next disk write fails
	torn     bool // a write failed and the node went on. Nothing after it can be read back.
	view     View
	log      []Cell
}

type call struct {
	action   Action
	attempt  int
	target   int
	answered bool // some reply arrived for the current attempt
	done     bool // a definitive reply arrived
}

// mark ties the events first..last to the unit that recorded them.
type mark struct {
	unit, first, last int
	kind              string
}

type fault struct {
	Action
	until int
}

// Sim is a run in progress. Copy it with Clone to checkpoint.
type Sim struct {
	r       Recipe
	acts    []Action
	who     Responder
	opt     Options
	now     int
	ord     int
	q       queue
	hosts   []host
	calls   map[string]*call
	links   map[[2]int]int
	group   []int // partition group per node, nil when whole
	faults  []fault
	lose    map[string]bool // message IDs to lose
	damaged bool            // a node went on after a failed write
	sends   int             // node messages sent since opt.DropFrom
	work    []int           // nodes with effects still to perform in this dispatch, innermost last
	units   int             // units of work done since tick zero
	ran     int             // units done by this copy itself
	cut     int             // branch points already applied
	marks   []mark          // which unit recorded which events
	cells   int             // log cells stored in views so far
	watch   observer
	t       Trace
}

// NewSim prepares a run. It does not start it.
func NewSim(r Recipe, who Responder, opt Options) (*Sim, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	s := &Sim{r: r, acts: r.ordered(), who: who, opt: opt, calls: map[string]*call{}, links: map[[2]int]int{}, lose: map[string]bool{}, watch: newObserver(r.Nodes)}
	s.t = Trace{Schema: TraceSchema, Engine: Engine, Policy: who.Name(), Recipe: r, Violations: []Violation{}, Skipped: []string{},
		History: history.File{Rows: []history.Row{}, Envelope: history.Envelope{Type: "envelope", Schema: history.Schema, Experiment: "lab", Contract: history.OneShot(r.Resource),
			Provenance: history.Provenance{Kind: "lab", Source: Engine}, Ordering: history.Ordering{Source: history.OrderRecorder},
			Window: history.Window{Complete: true, ClosedWorld: true}}}}
	for _, d := range opt.Boot {
		if d.Snap.Index+len(d.Log) > 0 { // clients of an earlier run are not in this recording
			s.t.History.Envelope.Window.ClosedWorld = false
		}
	}
	s.hosts = make([]host, r.Nodes+1)
	for i := 1; i <= r.Nodes; i++ {
		if len(opt.Boot) >= i {
			s.hosts[i].disk = opt.Boot[i-1]
			s.watch.floor = max(s.watch.floor, opt.Boot[i-1].Snap.Index)
		}
		s.boot(i, 0)
	}
	s.work = nil // booting asks for timers only
	s.marks = append(s.marks, mark{0, 1, len(s.t.Events), "boot"})
	s.schedule(0)
	return s, nil
}

// schedule queues the external inputs from an index on.
func (s *Sim) schedule(from int) {
	s.acts = s.r.ordered()
	for i, a := range s.acts[from:] {
		heap.Push(&s.q, item{at: a.At, class: 0, ord: from + i, kind: "action", action: from + i})
	}
	for _, c := range s.r.Cuts { // done at a branch point, never from the queue
		s.acts = append(s.acts, c.Do...)
	}
}

// Run executes a recipe to its horizon.
func Run(r Recipe, who Responder) (*Trace, error) { return RunWith(r, who, Options{}) }

func RunWith(r Recipe, who Responder, opt Options) (*Trace, error) {
	s, err := NewSim(r, who, opt)
	if err != nil {
		return nil, err
	}
	return s.Finish()
}

// Finish runs whatever is left.
func (s *Sim) Finish() (*Trace, error) { return s.finish(context.Background(), nil) }

// finish calls each after every unit, and stops early if ctx ends.
func (s *Sim) finish(ctx context.Context, each func()) (t *Trace, err error) {
	defer func() {
		if p := recover(); p != nil {
			t, err = nil, fmt.Errorf("engine stopped at tick %d: %v", s.now, p)
		}
	}()
	for s.Step() {
		if each != nil {
			each()
		}
		if s.ran%256 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	s.close()
	return &s.t, nil
}

// Events returns how many events were recorded so far.
func (s *Sim) Events() int { return len(s.t.Events) }

// Step performs the next unit of work. It returns false at the end.
//
// One scheduled item can record many events. Its work is cut into units: taking
// in the item, then each effect the node asked for. What is left of an item is
// plain data in s.work and host.out, so a run can be copied between any two
// units and go on from there. A unit itself is one atomic step of the model.
func (s *Sim) Step() bool {
	if s.t.Truncated {
		return false
	}
	before := len(s.t.Events)
	kind := s.unit()
	if kind == "" {
		return false
	}
	for len(s.work) > 0 && !s.hosts[s.work[len(s.work)-1]].ready() {
		s.work = s.work[:len(s.work)-1]
	}
	s.units++
	s.ran++
	dispatched.Add(1)
	if len(s.t.Events) > before {
		s.marks = append(s.marks, mark{s.units, before + 1, len(s.t.Events), kind})
	}
	return true
}

// dispatched counts units done by every simulation in this process. Tests use it
// to catch a restore that quietly replays from the start.
var dispatched atomic.Int64

// Dispatched returns how many units of work this process has done.
func Dispatched() int64 { return dispatched.Load() }

// unit does one piece of work and says what kind it was, or nothing at the end.
func (s *Sim) unit() string {
	if s.cut < len(s.r.Cuts) && s.r.Cuts[s.cut].Unit == s.units {
		s.cut++
		s.apply(s.cut)
		return "branch"
	}
	if len(s.work) > 0 {
		n := s.work[len(s.work)-1]
		h := &s.hosts[n]
		e := h.out[0]
		if e.Kind != "persist" {
			h.out = h.out[1:]
			s.perform(n, e)
			return e.Kind
		}
		h.flushing = true
		if s.r.Flush > 0 {
			s.push(s.r.Flush, item{kind: "flush", node: n, inc: h.inc, cause: e.cause})
		} else {
			s.flush(n, e.cause)
		}
		return "persist"
	}
	if len(s.q) == 0 || s.q[0].at > s.end() {
		return ""
	}
	if len(s.t.Events) >= MaxEvents || s.cells >= MaxCells {
		s.t.Truncated = true
		return ""
	}
	it := heap.Pop(&s.q).(item)
	s.now = it.at
	s.handle(it)
	return it.kind
}

// end is the last tick this run may reach.
func (s *Sim) end() int {
	if s.opt.StopAt > 0 {
		return min(s.r.Horizon, s.opt.StopAt-1)
	}
	return s.r.Horizon
}

// ready reports whether a node can perform its next effect now.
func (h *host) ready() bool { return h.up && !h.flushing && len(h.out) > 0 }

func (s *Sim) close() {
	if !s.t.Truncated { // the recorder ran to the end, not to the last event
		s.now = s.end()
	}
	for ; s.cut < len(s.r.Cuts); s.cut++ {
		s.t.Skipped = append(s.t.Skipped, fmt.Sprintf("branch %d: the run ended before this point", s.cut+1))
	}
	// The recorder closes with some calls still open. Say so instead of leaving a hole.
	for _, a := range s.acts {
		if c := s.calls[a.ID]; c != nil && !c.answered && !s.t.Truncated {
			seq := s.record(Event{Kind: "still-waiting", Client: a.Client, Request: a.Request, Attempt: attemptID(a, c.attempt)})
			s.observe(c, c.attempt, seq, raft.Outcome{Result: "pending"})
		}
	}
	s.t.History.Ended, s.t.History.EndCount = !s.t.Truncated, len(s.t.History.Rows)
	s.t.Converged = s.converged()
	s.t.Digest = s.t.digest()
	s.t.Identity = s.t.identity()
}

// Clone copies the simulation so both copies continue independently.
func (s *Sim) Clone() *Sim {
	c := *s
	c.q = append(queue(nil), s.q...)
	c.hosts = append([]host(nil), s.hosts...)
	for i := range c.hosts {
		h := &c.hosts[i]
		h.out = append([]effect(nil), h.out...)
		h.waiting = copyMap(h.waiting)
	}
	c.calls = map[string]*call{}
	for k, v := range s.calls {
		x := *v
		c.calls[k] = &x
	}
	c.links, c.lose = copyMap(s.links), copyMap(s.lose)
	c.group = append([]int(nil), s.group...)
	c.faults = append([]fault(nil), s.faults...)
	c.watch = s.watch.clone()
	c.work, c.ran = append([]int(nil), s.work...), 0
	// Recorded items never change once written. Cutting the capacity makes the
	// next append of either copy go to memory of its own.
	c.t.Events = s.t.Events[:len(s.t.Events):len(s.t.Events)]
	c.t.History.Rows = s.t.History.Rows[:len(s.t.History.Rows):len(s.t.History.Rows)]
	c.t.Violations = s.t.Violations[:len(s.t.Violations):len(s.t.Violations)]
	c.t.Skipped = s.t.Skipped[:len(s.t.Skipped):len(s.t.Skipped)]
	c.marks = s.marks[:len(s.marks):len(s.marks)]
	return &c
}

func copyMap[K comparable, V any](m map[K]V) map[K]V {
	c := make(map[K]V, len(m))
	for k, v := range m {
		c[k] = v
	}
	return c
}

func (s *Sim) push(delay int, it item) {
	s.ord++
	it.at, it.class, it.ord = s.now+delay, 1, s.ord
	heap.Push(&s.q, it)
}

// record appends an event and attaches the node's view if it changed.
func (s *Sim) record(e Event) int {
	e.Seq, e.At = len(s.t.Events)+1, s.now
	if e.Node > 0 {
		h := &s.hosts[e.Node]
		v, log := h.look(s.r.Resource)
		if v != h.view || !reflect.DeepEqual(log, h.log) || h.log == nil {
			x := v
			if h.log == nil || !reflect.DeepEqual(log, h.log) {
				l := log
				s.cells += len(l)
				x.Log = &l
			}
			h.view, h.log = v, log
			e.View = &x
		}
	}
	s.t.Events = append(s.t.Events, e)
	return e.Seq
}

func (h *host) look(resource string) (View, []Cell) {
	r := &h.raft
	v := View{Up: h.up, Role: r.Role, Term: r.Term, Vote: r.Vote, Leader: r.Leader, Commit: r.Commit, Applied: r.Applied, Snap: r.Snap.Index}
	d := raft.State{Durable: h.disk}
	v.Durable, _ = d.Last()
	log := r.Log
	if !h.up {
		v = View{Role: raft.Follower, Term: h.disk.Term, Vote: h.disk.Vote, Commit: h.disk.Snap.Index, Applied: h.disk.Snap.Index, Snap: h.disk.Snap.Index, Durable: v.Durable}
		log = h.disk.Log
	}
	cells := make([]Cell, len(log))
	for i, e := range log {
		cells[i] = Cell{e.Index, e.Term, e.Cmd.Kind, e.Cmd.Request, e.Cmd.Buyer}
	}
	if h.up {
		v.Owner = r.Machine.Seats[resource]
	}
	return v, cells
}

// chance draws from a stream addressed by stable names, so one more draw
// elsewhere never shifts this one.
func (s *Sim) chance(names ...int) uint64 {
	h := uint64(s.r.Seed)*0x9e3779b97f4a7c15 + 1
	for _, n := range names {
		_, h = raft.Draw(h ^ uint64(n+1)*0xd6e8feb86659fd93)
	}
	return h
}

func (s *Sim) boot(n, cause int) {
	h := &s.hosts[n]
	h.inc++
	h.up, h.out, h.flushing, h.waiting = true, nil, false, map[int]waiter{}
	h.failing, h.torn = false, false // recovery cuts the log at the damaged record
	h.raft = raft.New(n, s.r.Nodes, s.chance(0, n, h.inc), h.disk)
	if f, ok := s.who.(Rebuilder); ok {
		h.raft = f.Rebuild("restart", h.raft, h.raft)
	}
	s.watch.restart(n, h.raft.Applied)
	s.record(Event{Kind: "start", Node: n, Cause: cause, Term: h.raft.Term, Index: h.raft.Snap.Index})
	s.step(n, raft.Input{Kind: "boot"}, cause)
}

func (s *Sim) crash(n, cause int, note string) {
	h := &s.hosts[n]
	h.up, h.inc, h.out, h.flushing, h.crashAt = false, h.inc+1, nil, false, ""
	h.waiting = map[int]waiter{}
	s.record(Event{Kind: "crash", Node: n, Cause: cause, Note: note})
}

// step feeds one input to a node and queues what it asks for.
func (s *Sim) step(n int, in raft.Input, cause int) {
	h := &s.hosts[n]
	next, effects, why := s.stepRaft(h.raft, in)
	if why != "" {
		s.record(Event{Kind: "input", Node: n, Cause: cause, Note: why})
		s.crash(n, cause, "stopped itself: "+why)
		return
	}
	if f, ok := s.who.(Rebuilder); ok && in.Kind == "message" && next.Snap.Index > h.raft.Snap.Index {
		next = f.Rebuild("install", h.raft, next)
	}
	moved := next.Applied != h.raft.Applied
	h.raft = next
	if moved {
		s.watch.state(s, n)
	}
	for _, e := range effects {
		switch e.Kind {
		case "timer": // timers do not wait for the disk
			s.push(e.Delay, item{kind: "timer", node: n, inc: h.inc, n: e.Timer})
		case "role":
			seq := s.record(Event{Kind: "role", Node: n, Cause: cause, Term: h.raft.Term, Note: h.raft.Role, Quorum: e.Quorum})
			if h.raft.Role == raft.Leader {
				s.watch.elected(s, n, seq)
			}
		case "ignored":
			if e.Reason != "stale timer" {
				s.record(Event{Kind: "fenced", Node: n, Cause: cause, Index: e.Index, Note: e.Reason})
			}
		default:
			h.out = append(h.out, effect{e, cause})
		}
	}
	s.watch.logs(s, n)
	s.work = append(s.work, n)
}

// stepRaft runs the engine. A contradiction inside it is a bug and stops the run,
// unless a disk lost acknowledged data before. Then the node noticing it is the
// expected end, and it halts as a real one would.
func (s *Sim) stepRaft(st raft.State, in raft.Input) (next raft.State, out []raft.Effect, why string) {
	if s.damaged {
		defer func() {
			if p := recover(); p != nil {
				why = fmt.Sprint(p)
			}
		}()
	}
	next, out = raft.Step(st, in)
	return
}

func (s *Sim) flush(n, cause int) {
	h := &s.hosts[n]
	p := *h.out[0].Persist
	at := func(point string) bool {
		return h.crashAt == point+"-flush" && len(p.Append) > 0 || h.crashAt == point+"-snapshot-flush" && p.Snap != nil
	}
	if at("before") {
		s.crash(n, cause, "before the write reached disk")
		return
	}
	refused := h.failing
	if refused {
		h.failing = false
		if _, ok := s.who.(Shrugger); !ok {
			s.crash(n, cause, "stopped because the disk refused a write")
			return
		}
		h.torn, s.damaged = true, true
	}
	if refused || h.torn && p.Snap == nil { // a later snapshot rewrites the whole file
		h.out, h.flushing = h.out[1:], false
		s.record(Event{Kind: "write-lost", Node: n, Cause: cause, Term: p.Term, Note: "the disk refused the write, and the node went on"})
		return
	}
	h.torn = false
	h.disk = h.disk.With(p)
	if s.opt.Save != nil {
		if err := s.opt.Save(n, p); err != nil {
			panic(err)
		}
	}
	h.out, h.flushing = h.out[1:], false
	last := 0
	if len(p.Append) > 0 {
		last = p.Append[len(p.Append)-1].Index
	}
	s.record(Event{Kind: "persist", Node: n, Cause: cause, Term: p.Term, Index: last})
	if at("after") {
		s.crash(n, cause, "after the write, before anything was sent")
	}
}

func (s *Sim) perform(n int, e effect) {
	h := &s.hosts[n]
	switch e.Kind {
	case "send":
		s.send(*e.Msg, e.cause)
	case "proposed":
		seq := s.record(Event{Kind: "propose", Node: n, Cause: e.cause, Term: e.Entry.Term, Index: e.Index, Cmd: &e.Entry.Cmd, Request: e.Entry.Cmd.Request})
		w, ok := h.waiting[e.Index]
		if !ok || w.term != e.Entry.Term {
			return
		}
		if out := s.who.Proposed(s.local(n), e.Entry.Cmd); out != nil {
			delete(h.waiting, e.Index)
			s.reply(n, w.request, w.attempt, *out, 0, e.Index, w.term, seq)
		}
	case "commit":
		t := 0
		for _, x := range h.raft.Log {
			if x.Index == e.Index {
				t = x.Term
			}
		}
		seq := s.record(Event{Kind: "commit", Node: n, Cause: e.cause, Term: t, Index: e.Index, Quorum: e.Quorum})
		if len(e.Quorum) > 0 {
			s.watch.committed(s, n, e.Index, seq)
		}
	case "apply":
		s.push(s.r.Apply, item{kind: "apply", node: n, inc: h.inc, n: e.Index, cause: len(s.t.Events)})
	case "applied":
		seq := s.record(Event{Kind: "apply", Node: n, Cause: e.cause, Term: e.Entry.Term, Index: e.Index, Cmd: &e.Entry.Cmd, Request: e.Entry.Cmd.Request, Out: outcome(e.Outcome)})
		s.watch.apply(s, n, *e.Entry, seq)
		if h.crashAt == "after-apply" && e.Entry.Cmd.Kind != "noop" {
			s.crash(n, seq, "after applying, before replying")
			return
		}
		if w, ok := h.waiting[e.Index]; ok {
			delete(h.waiting, e.Index)
			if w.term == e.Entry.Term { // otherwise the slot went to another leader's entry
				if out := s.who.Applied(e.Entry.Cmd, *e.Outcome); out != nil {
					s.reply(n, w.request, w.attempt, *out, 0, e.Index, w.term, seq)
				}
			}
		}
		if s.r.SnapshotEvery > 0 && h.raft.Applied-h.raft.Snap.Index >= s.r.SnapshotEvery {
			s.compact(n, seq)
		}
	case "restored":
		s.watch.restart(n, e.Index)
		for i := range h.waiting {
			if i <= e.Index {
				delete(h.waiting, i)
			}
		}
		s.record(Event{Kind: "restore", Node: n, Cause: e.cause, Index: e.Index})
	default:
		panic("lab: unknown effect " + e.Kind)
	}
}

func outcome(o *raft.Outcome) *raft.Outcome {
	if o.Result == "" {
		return nil // a noop
	}
	return o
}

func (s *Sim) compact(n, cause int) {
	seq := s.record(Event{Kind: "compact", Node: n, Cause: cause, Index: s.hosts[n].raft.Applied})
	s.step(n, raft.Input{Kind: "compact"}, seq)
}

func (s *Sim) local(n int) Local {
	r := &s.hosts[n].raft
	lead := r.Role == raft.Leader
	return Local{Leader: lead, Known: lead || r.Leader != 0, Owner: r.Machine.Seats[s.r.Resource], Saved: r.Machine.Done}
}

func (s *Sim) send(m raft.Message, cause int) {
	k := [2]int{m.From, m.To}
	s.links[k]++
	no := s.links[k]
	id := fmt.Sprintf("%d>%d#%d", m.From, m.To, no)
	draw := func(purpose int) int { return int(s.chance(1, purpose, m.From, m.To, no) >> 1) }
	delay := s.r.MinDelay + draw(0)%(s.r.MaxDelay-s.r.MinDelay+1)
	lost, dup := false, false
	for i, f := range s.faults {
		if s.now >= f.until || f.From != 0 && f.From != m.From || f.To != 0 && f.To != m.To {
			continue
		}
		lost = lost || draw(10+i)%1000 < f.Loss
		dup = dup || draw(1000+i)%1000 < f.Dup
		if f.Extra > 0 {
			delay += draw(2000+i) % (f.Extra + 1)
		}
	}
	if s.opt.DropSends != 0 && s.now >= s.opt.DropFrom {
		lost = lost || s.sends < 64 && s.opt.DropSends>>s.sends&1 == 1
		s.sends++
	}
	info := brief(id, m)
	seq := s.record(Event{Kind: "send", Node: m.From, Cause: cause, Term: m.Term, Msg: &info})
	if lost {
		s.record(Event{Kind: "drop", Cause: seq, Msg: &info, Note: "lost by the network"})
		return
	}
	s.push(delay, item{kind: "deliver", node: m.To, msg: m, id: id, cause: seq})
	if dup {
		s.push(delay+1+draw(3)%s.r.MaxDelay, item{kind: "deliver", node: m.To, msg: m, id: id, cause: seq, n: 1})
	}
}

func brief(id string, m raft.Message) Msg {
	x := Msg{ID: id, Type: m.Type, From: m.From, To: m.To, Term: m.Term, OK: m.OK, Entries: len(m.Entries), Prev: m.PrevIndex, Match: m.Match, Commit: m.Commit}
	if m.Type == "vote" {
		x.Prev = m.LastIndex
	}
	if m.Snap != nil {
		x.Prev = m.Snap.Index
	}
	return x
}

// reply sends an answer towards the client. index and term name the log entry
// behind it. They are 0 when the node answered without one.
func (s *Sim) reply(n int, request string, attempt int, out raft.Outcome, hint, index, term, cause int) {
	c := s.calls[request]
	e := Event{Kind: "reply-sent", Node: n, Cause: cause, Client: c.action.Client, Request: c.action.Request, Attempt: attemptID(c.action, attempt), Index: index, Term: term, Out: &out}
	if index > 0 {
		for i := 1; i <= s.r.Nodes; i++ {
			if s.stores(i, index, term) {
				e.Stored = append(e.Stored, i)
			}
		}
	}
	seq := s.record(e)
	if s.now < s.hosts[n].quietTo {
		s.record(Event{Kind: "reply-lost", Cause: seq, Client: e.Client, Request: e.Request, Attempt: e.Attempt, Note: "lost before the client saw it"})
		return
	}
	delay := clientDelay
	if h := &s.hosts[n]; s.now < h.slowTo {
		delay += h.slowBy
	}
	s.push(delay, item{kind: "answer", node: n, request: request, n: attempt, out: &out, hint: hint, cause: seq})
}

// stores reports whether a node's disk holds an entry, in its log or folded into
// a snapshot. A snapshot only ever covers committed entries.
func (s *Sim) stores(n, index, term int) bool {
	d := s.hosts[n].disk
	if index <= d.Snap.Index {
		return s.watch.commits[index].Term == term
	}
	i := index - d.Snap.Index - 1
	return i < len(d.Log) && d.Log[i].Term == term
}

func attemptID(a Action, n int) string { return fmt.Sprintf("%s#%d", a.ID, n) }

func rowID(seq int) string { return fmt.Sprintf("e%d", seq) }

func (s *Sim) attempt(c *call, target, cause int) {
	c.attempt++
	c.target, c.answered = target, false
	a := c.action
	id := attemptID(a, c.attempt)
	seq := s.record(Event{Kind: "request-sent", Cause: cause, Client: a.Client, Request: a.Request, Attempt: id, Msg: &Msg{ID: id, Type: a.Op, To: target}, Cmd: s.command(a)})
	s.t.History.Rows = append(s.t.History.Rows, history.Row{Type: "invoke", ID: rowID(seq), Ord: int64(seq), Client: a.Client, Op: a.Op,
		Resource: s.r.Resource, Buyer: a.Buyer, Request: a.Request, Attempt: id})
	s.push(clientDelay, item{kind: "arrive", node: target, request: a.ID, n: c.attempt, cause: seq})
	s.push(s.r.Retry.Timeout, item{kind: "give-up", request: a.ID, n: c.attempt, cause: seq})
}

func (s *Sim) command(a Action) *raft.Command {
	return &raft.Command{Kind: a.Op, Resource: s.r.Resource, Buyer: a.Buyer, Request: a.Request}
}

func (s *Sim) retry(c *call, target, cause int) {
	if !c.done && c.attempt < s.r.Retry.MaxAttempts {
		s.push(s.r.Retry.Backoff, item{kind: "again", request: c.action.ID, node: target, n: c.attempt, cause: cause})
	}
}

func (s *Sim) observe(c *call, attempt int, seq int, out raft.Outcome) {
	s.t.History.Rows = append(s.t.History.Rows, history.Row{Type: "observe", ID: rowID(seq), Ord: int64(seq), Request: c.action.Request,
		Attempt: attemptID(c.action, attempt), Result: out.Result, Owner: out.Owner, Receipt: out.Receipt})
}

func (s *Sim) handle(it item) {
	c := s.calls[it.request]
	if it.lost {
		s.vanish(it)
		return
	}
	next := func() int { return c.target%s.r.Nodes + 1 }
	switch it.kind {
	case "action":
		s.act(s.acts[it.action])
	case "timer":
		if h := &s.hosts[it.node]; h.up && h.inc == it.inc {
			s.step(it.node, raft.Input{Kind: "timer", Timer: it.n}, 0)
		}
	case "flush":
		if h := &s.hosts[it.node]; h.up && h.inc == it.inc {
			s.flush(it.node, it.cause)
			s.work = append(s.work, it.node)
		}
	case "apply":
		if h := &s.hosts[it.node]; h.up && h.inc == it.inc {
			s.step(it.node, raft.Input{Kind: "apply", Index: it.n}, it.cause)
		}
	case "deliver":
		s.deliver(it)
	case "arrive":
		s.arrive(c, it)
	case "answer":
		id := attemptID(c.action, it.n)
		seq := s.record(Event{Kind: "reply-received", Cause: it.cause, Client: c.action.Client, Request: c.action.Request, Attempt: id, Out: it.out, Msg: &Msg{ID: id, Type: "reply", From: it.node}})
		s.observe(c, it.n, seq, *it.out)
		current := it.n == c.attempt && !c.answered
		c.answered = c.answered || current
		if it.out.Result == "retry" {
			if current {
				to := it.hint
				if to == 0 || to == it.node {
					to = next()
				}
				s.retry(c, to, seq)
			}
			return
		}
		c.done = true
	case "give-up":
		if c.answered || it.n != c.attempt {
			return
		}
		c.answered = true
		seq := s.record(Event{Kind: "client-timeout", Cause: it.cause, Client: c.action.Client, Request: c.action.Request, Attempt: attemptID(c.action, it.n)})
		s.observe(c, it.n, seq, raft.Outcome{Result: "timeout"})
		s.retry(c, next(), seq)
	case "again":
		if !c.done && it.n == c.attempt {
			s.attempt(c, it.node, it.cause)
		}
	default:
		panic("lab: unknown item " + it.kind)
	}
}

func (s *Sim) deliver(it item) {
	info := brief(it.id, it.msg)
	why := ""
	switch {
	case s.group != nil && s.group[it.msg.From] != s.group[it.msg.To]:
		why = "blocked by the partition"
	case s.lose[it.id]:
		why = "lost by request"
	case !s.hosts[it.node].up:
		why = "the node was down"
	}
	if why != "" {
		s.record(Event{Kind: "drop", Cause: it.cause, Msg: &info, Note: why})
		return
	}
	note := ""
	if it.n == 1 {
		note = "duplicate"
	}
	seq := s.record(Event{Kind: "deliver", Node: it.node, Cause: it.cause, Term: it.msg.Term, Msg: &info, Note: note})
	s.step(it.node, raft.Input{Kind: "message", Msg: &it.msg}, seq)
}

func (s *Sim) arrive(c *call, it item) {
	a := c.action
	id := attemptID(a, it.n)
	h := &s.hosts[it.node]
	if !h.up {
		s.record(Event{Kind: "drop", Cause: it.cause, Client: a.Client, Request: a.Request, Attempt: id, Msg: &Msg{ID: id, Type: a.Op, To: it.node}, Note: "the node was down"})
		return
	}
	cmd := *s.command(a)
	seq := s.record(Event{Kind: "request-received", Node: it.node, Cause: it.cause, Client: a.Client, Request: a.Request, Attempt: id, Cmd: &cmd})
	if out := s.who.Before(s.local(it.node), cmd); out != nil {
		s.reply(it.node, a.ID, it.n, *out, 0, 0, 0, seq)
		return
	}
	w := waiter{request: a.ID, attempt: it.n, cause: seq}
	if h.raft.Role == raft.Leader {
		last, _ := h.raft.Last()
		w.term = h.raft.Term
		h.waiting[last+1] = w
	} else {
		s.reply(it.node, a.ID, it.n, raft.Outcome{Result: "retry"}, h.raft.Leader, 0, 0, seq)
		return
	}
	s.step(it.node, raft.Input{Kind: "propose", Cmd: &cmd}, seq)
}

func (s *Sim) act(a Action) {
	skip := func(why string) {
		s.t.Skipped = append(s.t.Skipped, a.ID+": "+why)
		s.record(Event{Kind: "skipped", Action: a.ID, Note: why})
	}
	var h *host
	if a.Node > 0 {
		h = &s.hosts[a.Node]
	}
	switch a.Kind {
	case "request":
		seq := s.record(Event{Kind: "input", Action: a.ID, Client: a.Client, Request: a.Request, Note: a.Op})
		s.calls[a.ID] = &call{action: a}
		s.attempt(s.calls[a.ID], a.Node, seq)
	case "partition":
		s.group = make([]int, s.r.Nodes+1)
		for g, members := range a.Groups {
			for _, n := range members {
				s.group[n] = g
			}
		}
		s.record(Event{Kind: "partition", Action: a.ID, Note: groupText(a.Groups)})
	case "heal":
		if s.group == nil {
			skip("no partition to heal")
			return
		}
		s.group = nil
		s.record(Event{Kind: "heal", Action: a.ID})
	case "lose":
		id := fmt.Sprintf("%d>%d#%d", a.From, a.To, a.Nth)
		s.lose[id] = true
		s.record(Event{Kind: "lose", Action: a.ID, Msg: &Msg{ID: id, From: a.From, To: a.To}})
	case "crash":
		if !h.up {
			skip("the node is already down")
			return
		}
		if a.Point != "" {
			h.crashAt = a.Point
			s.record(Event{Kind: "crash-armed", Action: a.ID, Node: a.Node, Note: a.Point})
			return
		}
		seq := s.record(Event{Kind: "input", Action: a.ID, Note: "crash"})
		s.crash(a.Node, seq, "stopped, memory lost")
	case "restart":
		if h.up {
			if h.crashAt != "" { // the armed boundary never came up in this run
				h.crashAt = ""
				s.record(Event{Kind: "crash-disarmed", Action: a.ID, Node: a.Node})
				return
			}
			skip("the node is already running")
			return
		}
		seq := s.record(Event{Kind: "input", Action: a.ID, Note: "restart"})
		s.boot(a.Node, seq)
	case "reboot":
		seq := s.record(Event{Kind: "input", Action: a.ID, Note: "reboot"})
		if h.up {
			s.crash(a.Node, seq, "power lost for a moment")
		}
		s.boot(a.Node, seq)
	case "campaign":
		if !h.up {
			skip("the node is down")
			return
		}
		seq := s.record(Event{Kind: "input", Action: a.ID, Note: "campaign"})
		s.step(a.Node, raft.Input{Kind: "campaign"}, seq)
	case "compact":
		if !h.up {
			skip("the node is down")
			return
		}
		seq := s.record(Event{Kind: "input", Action: a.ID, Note: "compact"})
		s.compact(a.Node, seq)
	case "drop-replies":
		h.quietTo = s.now + a.Duration
		s.record(Event{Kind: "drop-replies", Action: a.ID, Node: a.Node, Index: h.quietTo})
	case "slow-replies":
		h.slowTo, h.slowBy = s.now+a.Duration, a.Extra
		s.record(Event{Kind: "slow-replies", Action: a.ID, Node: a.Node, Index: h.slowTo, Note: fmt.Sprintf("%d extra ticks", a.Extra)})
	case "fail-disk":
		if !h.up {
			skip("the node is down")
			return
		}
		h.failing = true
		s.record(Event{Kind: "disk-failing", Action: a.ID, Node: a.Node, Note: "its next write will fail"})
	case "degrade":
		s.faults = append(s.faults, fault{a, s.now + a.Duration})
		s.record(Event{Kind: "degrade", Action: a.ID, Index: s.now + a.Duration, Note: fmt.Sprintf("loss %d‰, duplicate %d‰, up to %d extra ticks", a.Loss, a.Dup, a.Extra), Msg: &Msg{From: a.From, To: a.To}})
	}
}

func groupText(groups [][]int) string {
	out := ""
	for i, g := range groups {
		g = append([]int(nil), g...)
		sort.Ints(g)
		if i > 0 {
			out += " | "
		}
		for j, n := range g {
			if j > 0 {
				out += " "
			}
			out += NodeName(n)
		}
	}
	return out
}

// NodeName gives nodes the letters used everywhere in the interface.
func NodeName(n int) string { return string(rune('A' + n - 1)) }

func (s *Sim) converged() bool {
	var first *host
	for i := 1; i <= s.r.Nodes; i++ {
		h := &s.hosts[i]
		if !h.up {
			continue
		}
		if first == nil {
			first = h
			continue
		}
		if h.raft.Applied != first.raft.Applied || h.raft.Commit != first.raft.Commit || !reflect.DeepEqual(h.raft.Machine, first.raft.Machine) {
			return false
		}
	}
	return first != nil
}
