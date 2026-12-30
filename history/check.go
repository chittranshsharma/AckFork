package history

import (
	"sort"
	"strings"
	"time"

	"github.com/anishathalye/porcupine"
)

// maxFindings bounds a report. Two thousand double bookings are two million pairs.
const maxFindings = 200

const forever = int64(1<<63 - 1)

// op is one operation for the sequential model. An empty result means the
// outcome is unknown: it may have taken effect at any time after the call, or
// never, which is indistinguishable from taking effect last.
type op struct {
	id, kind, request, buyer, result, owner string
	call, ret                               int64
}

func byTime(ops []op) func(i, j int) bool {
	return func(i, j int) bool { return ops[i].ret < ops[j].call }
}

// fits states the contract directly over an order: the first claim in the order
// wins, every later answer follows from it. order lists the operations already
// placed, o is the candidate for the next place.
func fits(ops []op, order []int, o op) bool {
	if o.result == "" {
		return true
	}
	winner, first := -1, -1 // first claim overall, first use of this request ID
	for _, i := range order {
		if ops[i].kind != "reserve" {
			continue
		}
		if winner < 0 {
			winner = i
		}
		if first < 0 && ops[i].request == o.request {
			first = i
		}
	}
	if o.kind == "read" {
		if winner < 0 {
			return o.result == "free"
		}
		return o.result == "owned" && o.owner == ops[winner].buyer
	}
	want := "occupied"
	switch {
	case winner < 0:
		want = "confirmed"
	case first >= 0 && ops[first].buyer != o.buyer:
		want = "conflict"
	case first == winner && first >= 0:
		want = "confirmed"
	}
	if want == "occupied" && o.owner != "" && o.owner != ops[winner].buyer {
		return false
	}
	return o.result == want
}

// enumerate tries sequential orders that respect before. It returns the first
// legal one. Running out of budget is inconclusive, never a verdict.
func enumerate(ops []op, before func(i, j int) bool, budget int) (Verdict, []string) {
	return enumerateWithin(ops, before, &budget)
}

func enumerateWithin(ops []op, before func(i, j int) bool, remaining *int) (Verdict, []string) {
	order, used, free := make([]int, 0, len(ops)), make([]bool, len(ops)), newFrontier(len(ops), before)
	var try func() Verdict
	try = func() Verdict {
		if len(order) == len(ops) {
			return Legal
		}
		for i := range ops {
			if used[i] || free.waits[i] > 0 {
				continue
			}
			if *remaining--; *remaining < 0 {
				return Inconclusive
			}
			if !fits(ops, order, ops[i]) {
				continue
			}
			used[i], order = true, append(order, i)
			free.move(i, -1)
			if v := try(); v != Violated {
				return v
			}
			free.move(i, 1)
			used[i], order = false, order[:len(order)-1]
		}
		return Violated
	}
	v := try()
	if v != Legal {
		return v, nil
	}
	ids := make([]string, len(order))
	for k, i := range order {
		ids[k] = ops[i].id
	}
	return v, ids
}

// everyOrderLegal reports whether all sequential orders consistent with before
// are legal. A real execution only relaxes a sequential one, so if this holds
// the missing order facts cannot change the verdict.
func everyOrderLegal(ops []op, before func(i, j int) bool, budget int) bool {
	order, used, free := make([]int, 0, len(ops)), make([]bool, len(ops)), newFrontier(len(ops), before)
	var all func() bool
	all = func() bool {
		for i := range ops {
			if used[i] || free.waits[i] > 0 {
				continue
			}
			if budget--; budget < 0 || !fits(ops, order, ops[i]) {
				return false
			}
			used[i], order = true, append(order, i)
			free.move(i, -1)
			ok := all()
			free.move(i, 1)
			used[i], order = false, order[:len(order)-1]
			if !ok {
				return false
			}
		}
		return true
	}
	return all()
}

// frontier counts, for each operation, the ones that must come first and are not
// placed yet. Asking before again at every step would cost far more than the
// budget accounts for.
type frontier struct {
	waits []int
	next  [][]int
}

func newFrontier(n int, before func(i, j int) bool) frontier {
	f := frontier{make([]int, n), make([][]int, n)}
	for i := range n {
		for j := range n {
			if i != j && before(i, j) {
				f.waits[j]++
				f.next[i] = append(f.next[i], j)
			}
		}
	}
	return f
}

func (f frontier) move(i, by int) {
	for _, j := range f.next[i] {
		f.waits[j] += by
	}
}

// seat is the state of the second, imperative model used with Porcupine.
type seat struct {
	owner string
	seen  string // sorted "request\x00buyer\x00answer\n" idempotency table
}

func (s seat) step(o op) (bool, seat) {
	if o.kind == "read" {
		if o.result == "" {
			return true, s
		}
		if s.owner == "" {
			return o.result == "free", s
		}
		return o.result == "owned" && o.owner == s.owner, s
	}
	for _, line := range strings.SplitAfter(s.seen, "\n") {
		p := strings.Split(strings.TrimSuffix(line, "\n"), "\x00")
		if len(p) != 3 || p[0] != o.request {
			continue
		}
		answer := p[2]
		if p[1] != o.buyer {
			answer = "conflict"
		}
		return s.answers(o, answer), s
	}
	answer := "occupied"
	next := s
	if s.owner == "" {
		answer, next.owner = "confirmed", o.buyer
	}
	lines := strings.SplitAfter(s.seen, "\n")
	lines = append(lines[:len(lines)-1], o.request+"\x00"+o.buyer+"\x00"+answer+"\n")
	sort.Strings(lines)
	next.seen = strings.Join(lines, "")
	return next.answers(o, answer), next
}

func (s seat) answers(o op, answer string) bool {
	if o.result == "" {
		return true
	}
	return o.result == answer && (answer != "occupied" || o.owner == "" || o.owner == s.owner)
}

func porcupineCheck(ops []op) Verdict {
	model := porcupine.Model{
		Init: func() interface{} { return seat{} },
		Step: func(state, in, _ interface{}) (bool, interface{}) { return state.(seat).step(in.(op)) },
	}
	h := make([]porcupine.Operation, len(ops))
	for i, o := range ops {
		h[i] = porcupine.Operation{ClientId: i, Input: o, Call: o.call, Return: o.ret}
	}
	switch porcupine.CheckOperationsTimeout(model, h, 2*time.Second) {
	case porcupine.Ok:
		return Legal
	case porcupine.Illegal:
		return Violated
	}
	return Inconclusive
}
