package raft

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"strconv"
	"testing"
)

// An adversarial host for Step. It owns message order, duplication, loss, the
// moment of every flush and apply, crashes, compaction and restarts.
type mnode struct {
	up      bool
	s       State
	disk    Durable
	out     []Effect
	applies []int
	inc     int
	maxTerm int
}

type ikey struct{ i, t int }
type chain struct {
	cmd      Command
	prevTerm int
}
type committed struct {
	e    Entry
	term int // term of the leader that committed it
}

type model struct {
	r       *rand.Rand
	n       int
	nodes   []mnode
	net     []Message
	leaders map[int]int
	elected map[int]Durable // leader's log when elected, by term
	ents    map[ikey]chain
	comm    map[int]committed
	high    int
	votes   map[[2]int]int // node, term -> candidate, once sent
	mach    map[int]string // machine after index i
	outs    map[int]Outcome
	answers map[string]Outcome
	oracle  Machine
	steps   int
	req     int
	stat    map[string]int
	cut     int // node whose messages are lost, 0 for none
}

func (m *model) bad(f string, a ...any) { panic("VIOLATION " + fmt.Sprintf(f, a...)) }

func js(v any) string { b, _ := json.Marshal(v); return string(b) }

func newModel(seed int64, n int) *model {
	m := &model{r: rand.New(rand.NewSource(seed)), n: n, nodes: make([]mnode, n+1), leaders: map[int]int{}, elected: map[int]Durable{},
		ents: map[ikey]chain{}, comm: map[int]committed{}, votes: map[[2]int]int{}, mach: map[int]string{}, outs: map[int]Outcome{},
		answers: map[string]Outcome{}, stat: map[string]int{}, oracle: Machine{}.clone()}
	for i := 1; i <= n; i++ {
		m.boot(i)
	}
	return m
}

func (m *model) boot(i int) {
	h := &m.nodes[i]
	h.inc++
	if m.r.Intn(2) == 0 { // as if through a file
		var d Durable
		if err := json.Unmarshal([]byte(js(h.disk)), &d); err != nil {
			panic(err)
		}
		h.disk = d
	}
	h.up, h.out, h.applies = true, nil, nil
	h.s = New(i, m.n, m.r.Uint64(), h.disk)
	m.stat["boot"]++
	m.step(i, Input{Kind: "boot"})
}

func (m *model) crash(i int) {
	h := &m.nodes[i]
	h.up, h.out, h.applies = false, nil, nil
	m.stat["crash"]++
}

func termOf(d Durable, i int) (int, bool) { s := State{Durable: d}; return s.termAt(i) }

func has2(d Durable, i, t int) bool {
	if i <= d.Snap.Index {
		return true // checked separately against the committed prefix
	}
	u, ok := termOf(d, i)
	return ok && u == t
}

func (m *model) checkLog(who string, d Durable) {
	prev := d.Snap.Term
	if d.Snap.Index > 0 {
		if c, ok := m.comm[d.Snap.Index]; !ok || c.e.Term != d.Snap.Term {
			m.bad("%s snapshot at %d/%d covers uncommitted", who, d.Snap.Index, d.Snap.Term)
		}
		if w := m.mach[d.Snap.Index]; w != js(d.Snap.Machine) {
			m.bad("%s snapshot machine at %d: %s want %s", who, d.Snap.Index, js(d.Snap.Machine), w)
		}
	}
	for k, e := range d.Log {
		if e.Index != d.Snap.Index+1+k || e.Term < prev || e.Term > d.Term {
			m.bad("%s log shape at %d: %+v prev %d term %d", who, k, e, prev, d.Term)
		}
		c := chain{e.Cmd, prev}
		if old, ok := m.ents[ikey{e.Index, e.Term}]; ok && old != c {
			m.bad("%s log matching at %d/%d", who, e.Index, e.Term)
		}
		m.ents[ikey{e.Index, e.Term}] = c
		prev = e.Term
	}
}

// durable checks that every committed entry sits on a majority of disks, at all times.
func (m *model) durable() {
	lo := m.high
	for i := 1; i <= m.n; i++ {
		lo = min(lo, m.nodes[i].disk.Snap.Index)
	}
	for i := lo + 1; i <= m.high; i++ {
		c := 0
		for k := 1; k <= m.n; k++ {
			if has2(m.nodes[k].disk, i, m.comm[i].e.Term) {
				c++
			}
		}
		if c <= m.n/2 {
			m.bad("committed entry %d is on %d of %d disks", i, c, m.n)
		}
	}
}

func (m *model) commit(i int, term int, d Durable) {
	if i <= m.high {
		return
	}
	for k := m.high + 1; k <= i; k++ {
		if k <= d.Snap.Index {
			m.bad("commit of %d under own snapshot never seen", k)
		}
		e := d.Log[k-d.Snap.Index-1]
		m.comm[k] = committed{e, term}
		out := m.model(e.Cmd)
		m.outs[k] = out
		m.mach[k] = js(m.oracle)
		m.stat["commit"]++
		for t, l := range m.elected {
			if t > term && !has2(l, k, e.Term) {
				m.bad("leader completeness: leader of %d lacks %d committed in %d", t, k, term)
			}
		}
	}
	m.high = i
	m.durable()
}

// model is an independent sequential reservation store.
func (m *model) model(c Command) Outcome {
	switch c.Kind {
	case "read":
		if o, ok := m.oracle.Seats[c.Resource]; ok {
			return Outcome{Result: "owned", Owner: o}
		}
		return Outcome{Result: "free"}
	case "reserve":
		if d, ok := m.oracle.Done[c.Request]; ok {
			if d.Buyer == c.Buyer && d.Resource == c.Resource {
				return d.Out
			}
			return Outcome{Result: "conflict"}
		}
		o, taken := m.oracle.Seats[c.Resource]
		out := Outcome{Result: "occupied", Owner: o}
		if !taken {
			m.oracle.Seats[c.Resource] = c.Buyer
			out = Outcome{Result: "confirmed", Owner: c.Buyer, Receipt: Receipt(c)}
		}
		m.oracle.Done[c.Request] = Saved{c.Resource, c.Buyer, out}
		return out
	}
	return Outcome{}
}

func (m *model) step(i int, in Input) {
	h := &m.nodes[i]
	old := h.s
	pure := m.r.Intn(64) == 0
	before := ""
	if pure {
		before = js(old)
	}
	next, es := Step(old, in)
	m.steps++
	if pure {
		if js(old) != before {
			m.bad("Step changed its argument on %s", in.Kind)
		}
		n2, e2 := Step(old, in)
		if !reflect.DeepEqual(n2, next) || !reflect.DeepEqual(e2, es) {
			m.bad("Step is not deterministic")
		}
	}
	h.s = next
	if next.Term < old.Term || next.Term == old.Term && old.Vote != 0 && next.Vote != old.Vote {
		m.bad("term or vote went back on %d", i)
	}
	if next.Commit < old.Commit || next.Applied < old.Applied || next.Applied > next.Commit || next.Commit > next.last() || next.Snap.Index > next.Applied {
		m.bad("node %d positions: commit %d applied %d snap %d last %d", i, next.Commit, next.Applied, next.Snap.Index, next.last())
	}
	if len(es) > 0 && !reflect.DeepEqual(old.Durable, next.Durable) && js(old.Durable) != js(next.Durable) && es[0].Kind != "persist" {
		m.bad("durable change without a persist first")
	}
	if next.Role == Leader && (old.Role != Leader || old.Term != next.Term) {
		if p, ok := m.leaders[next.Term]; ok {
			m.bad("election safety: %d and %d in term %d", p, i, next.Term)
		}
		m.leaders[next.Term] = i
		m.elected[next.Term] = next.Durable
		m.stat["leader"]++
		for k, c := range m.comm {
			if c.term < next.Term && !has2(next.Durable, k, c.e.Term) {
				m.bad("leader completeness: leader of %d lacks %d", next.Term, k)
			}
		}
	}
	for _, e := range es {
		switch e.Kind {
		case "commit":
			if len(e.Quorum) > 0 {
				m.commit(e.Index, next.Term, next.Durable)
			}
			if e.Index > m.high {
				m.bad("node %d learned commit %d, only %d are committed", i, e.Index, m.high)
			}
		case "applied":
			c, ok := m.comm[e.Index]
			if !ok || c.e != *e.Entry {
				m.bad("state machine safety: node %d applied %+v", i, *e.Entry)
			}
			if *e.Outcome != m.outs[e.Index] {
				m.bad("node %d index %d outcome %+v want %+v", i, e.Index, *e.Outcome, m.outs[e.Index])
			}
			if js(next.Machine) != m.mach[e.Index] {
				m.bad("node %d machine after %d", i, e.Index)
			}
			if e.Entry.Cmd.Kind == "reserve" {
				k := e.Entry.Cmd.Request + "/" + e.Entry.Cmd.Buyer + "/" + e.Entry.Cmd.Resource
				if a, ok := m.answers[k]; ok && a != *e.Outcome {
					m.bad("retry of %s got %+v after %+v", k, *e.Outcome, a)
				}
				m.answers[k] = *e.Outcome
			}
			m.stat["applied"]++
		case "restored":
			m.stat["restored"]++
			if js(next.Machine) != m.mach[e.Index] {
				m.bad("restored machine at %d", e.Index)
			}
		}
		if e.Kind != "timer" && e.Kind != "role" && e.Kind != "ignored" {
			h.out = append(h.out, e)
		}
	}
	m.checkLog(fmt.Sprint("mem ", i), next.Durable)
	for k := next.Snap.Index + 1; k <= next.Commit; k++ {
		if next.Log[k-next.Snap.Index-1] != m.comm[k].e {
			m.bad("node %d committed prefix differs at %d", i, k)
		}
	}
}

// perform runs the head effect of a node's queue.
func (m *model) perform(i int) {
	h := &m.nodes[i]
	e := h.out[0]
	h.out = h.out[1:]
	switch e.Kind {
	case "persist":
		if m.r.Intn(80) == 0 {
			m.crash(i)
			return
		}
		if p := e.Persist; p.Snap != nil && m.r.Intn(8) == 0 {
			// The file store can die between publishing the snapshot and rewriting
			// the log: new snapshot and suffix, but still the old term and vote.
			t, v := h.disk.Term, h.disk.Vote
			h.disk = h.disk.With(*p)
			if h.disk.Term, h.disk.Vote = t, v; t < p.Snap.Term {
				h.disk.Term, h.disk.Vote = p.Snap.Term, 0
			}
			m.stat["half-snapshot"]++
			m.checkLog(fmt.Sprint("disk ", i), h.disk)
			m.durable()
			m.crash(i)
			return
		}
		h.disk = h.disk.With(*e.Persist)
		m.stat["flush"]++
		if h.disk.Term < h.maxTerm {
			m.bad("disk term went back")
		}
		h.maxTerm = h.disk.Term
		m.checkLog(fmt.Sprint("disk ", i), h.disk)
		m.durable()
		if m.r.Intn(80) == 0 {
			m.crash(i)
			return
		}
		pending := false
		for _, o := range h.out {
			pending = pending || o.Kind == "persist"
		}
		if !pending && js(h.disk) != js(h.s.Durable) {
			m.bad("disk %s\nmemory %s", js(h.disk), js(h.s.Durable))
		}
	case "send":
		if e.Msg.Type == "vote-reply" && e.Msg.OK {
			k := [2]int{i, e.Msg.Term}
			if v, ok := m.votes[k]; ok && v != e.Msg.To {
				m.bad("node %d voted twice in %d", i, e.Msg.Term)
			}
			m.votes[k] = e.Msg.To
		}
		m.net = append(m.net, *e.Msg)
		m.stat[e.Msg.Type]++
	case "apply":
		h.applies = append(h.applies, e.Index)
	}
}

func (m *model) command() *Command {
	res := []string{"r/1", "r/2", "r/3"}[m.r.Intn(3)]
	if m.r.Intn(5) == 0 {
		return &Command{Kind: "read", Resource: res, Request: "q"}
	}
	if m.r.Intn(3) == 0 {
		m.req++
	}
	q := max(0, m.req-m.r.Intn(4))
	b := q
	if m.r.Intn(10) == 0 {
		b++ // reused ID
	} else {
		res = []string{"r/1", "r/2", "r/3"}[q%3]
	}
	return &Command{Kind: "reserve", Resource: res, Buyer: fmt.Sprint("b", b), Request: fmt.Sprint("q", q)}
}

func (m *model) deliver(k int, keep bool) {
	msg := m.net[k]
	if !keep {
		m.net[k] = m.net[len(m.net)-1]
		m.net = m.net[:len(m.net)-1]
	} else {
		m.stat["dup"]++
	}
	if m.cut != 0 && (msg.To == m.cut || msg.From == m.cut) {
		return
	}
	if m.nodes[msg.To].up {
		m.step(msg.To, Input{Kind: "message", Msg: &msg})
	}
}

func (m *model) chaos(w [8]int) {
	i := 1 + m.r.Intn(m.n)
	h := &m.nodes[i]
	x := m.r.Intn(1000)
	if m.r.Intn(400) == 0 {
		m.cut = max(0, m.r.Intn(2*m.n+1)-m.n)
	}
	pick := func(p int) bool { x -= p; return x < 0 }
	switch {
	case pick(w[0]): // network
		if len(m.net) > 0 {
			k := m.r.Intn(len(m.net))
			if m.r.Intn(3) == 0 {
				k = len(m.net) - 1
			}
			m.deliver(k, m.r.Intn(6) == 0)
		}
	case pick(w[1]):
		if h.up && len(h.out) > 0 {
			for n := 1 + m.r.Intn(6); n > 0 && h.up && len(h.out) > 0; n-- {
				m.perform(i)
			}
		}
	case pick(w[2]):
		if h.up && len(h.applies) > 0 {
			a := h.applies[0]
			h.applies = h.applies[1:]
			m.step(i, Input{Kind: "apply", Index: a})
		}
	case pick(w[3]):
		if h.up {
			t := h.s.Timer
			if m.r.Intn(5) == 0 {
				t -= m.r.Intn(3)
			}
			if h.s.Role == Leader || m.r.Intn(6) == 0 {
				m.step(i, Input{Kind: "timer", Timer: t})
			}
		}
	case pick(w[4]):
		if h.up && h.s.Role == Leader {
			m.step(i, Input{Kind: "propose", Cmd: m.command()})
		}
	case pick(w[5]):
		if h.up {
			m.step(i, Input{Kind: "compact"})
		}
	case pick(w[6]):
		if h.up {
			m.crash(i)
		} else {
			m.boot(i)
		}
	case pick(w[7]):
		if len(m.net) > 0 {
			k := m.r.Intn(len(m.net))
			m.net[k] = m.net[len(m.net)-1]
			m.net = m.net[:len(m.net)-1]
		}
	default:
		if !h.up && m.r.Intn(3) == 0 {
			m.boot(i)
		} else if h.up && m.r.Intn(20) == 0 {
			m.step(i, Input{Kind: "campaign"})
		}
	}
	for len(m.net) > 120 {
		k := m.r.Intn(len(m.net))
		m.net[k] = m.net[len(m.net)-1]
		m.net = m.net[:len(m.net)-1]
	}
}

// settle runs a fair schedule and requires agreement.
func (m *model) settle() {
	m.cut = 0
	for i := 1; i <= m.n; i++ {
		if !m.nodes[i].up {
			m.boot(i)
		}
	}
	pump := func() {
		for busy, n := true, 0; busy; n++ {
			if n > 20000 {
				m.bad("messages never settle")
			}
			busy = false
			for i := 1; i <= m.n; i++ {
				h := &m.nodes[i]
				if !h.up {
					m.boot(i)
				}
				for h.up && len(h.out) > 0 {
					m.perform(i)
					busy = true
				}
				if h.up && len(h.applies) > 0 {
					a := h.applies[0]
					h.applies = h.applies[1:]
					m.step(i, Input{Kind: "apply", Index: a})
					busy = true
				}
			}
			if len(m.net) > 0 {
				m.deliver(0, false)
				busy = true
			}
		}
	}
	for round := 0; round < 60; round++ {
		pump()
		lead := 0
		for i := 1; i <= m.n; i++ {
			if m.nodes[i].s.Role == Leader {
				lead = max(lead, i)
			}
		}
		if lead == 0 {
			i := 1 + m.r.Intn(m.n)
			m.step(i, Input{Kind: "timer", Timer: m.nodes[i].s.Timer})
			continue
		}
		for i := 1; i <= m.n; i++ {
			if m.nodes[i].s.Role == Leader {
				m.step(i, Input{Kind: "timer", Timer: m.nodes[i].s.Timer})
			}
		}
		pump()
		ok := true
		for i := 1; i <= m.n; i++ {
			s := &m.nodes[i].s
			ok = ok && s.Applied == m.nodes[1].s.Applied && s.Applied == s.last() && s.Applied == m.high
		}
		if ok {
			return
		}
	}
	m.bad("no agreement after faults ended")
}

func env(k string, d int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return v
	}
	return d
}

func TestModelFuzz(t *testing.T) {
	total, stat := 0, map[string]int{}
	seeds, per := env("SEEDS", 200), env("STEPS", 4000)
	for seed := env("FIRST", 1); seed < env("FIRST", 1)+seeds; seed++ {
		func() {
			n := 3 + 2*(seed%2)
			var m *model
			defer func() {
				if p := recover(); p != nil {
					t.Errorf("seed %d nodes %d: %v", seed, n, p)
				}
				if m != nil {
					total += m.steps
					for k, v := range m.stat {
						stat[k] += v
					}
				}
			}()
			m = newModel(int64(seed), n)
			// Three moods: lively, slow disks, and crashy with much compaction.
			w := [][8]int{{450, 300, 80, 40, 40, 10, 1, 20}, {450, 120, 60, 80, 60, 10, 2, 30}, {380, 260, 80, 80, 40, 40, 15, 40}, {500, 300, 80, 20, 40, 20, 0, 5}, {300, 250, 10, 5, 100, 1, 0, 0}}[seed/2%5]
			for k := 0; k < per; k++ {
				m.chaos(w)
			}
			m.settle()
		}()
		if t.Failed() {
			break
		}
	}
	t.Logf("%d raft steps over %d seeds: %v", total, seeds, stat)
}
