// A small harness around upstream Porcupine. It imports nothing from AckFork.
// The model is written from docs/history-format.md: one seat, and a table that
// remembers what each request was told.
//
// It reads one {"id","history"} per line and answers one verdict per line.
package main

import (
	"bufio"
	"encoding/json"
	"log"
	"math"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/anishathalye/porcupine"
)

type row struct {
	Type, Op, Buyer, Request, Attempt, Result, Owner, Receipt string
	Ord                                                       int64
}

type saved struct {
	request, buyer, answer, receipt string
}

// world is never changed in place, because Porcupine keeps earlier states.
type world struct {
	owner string
	table []saved
}

func (w world) step(in row, out *row) (bool, world) {
	if in.Op == "read" {
		if w.owner == "" {
			return out.Result == "free", w
		}
		return out.Result == "owned" && out.Owner == w.owner, w
	}
	// Sorted by request, so that the same facts learned in another order are the same state.
	i, known := slices.BinarySearchFunc(w.table, in.Request, func(s saved, r string) int { return strings.Compare(s.request, r) })
	if !known {
		s := saved{request: in.Request, buyer: in.Buyer, answer: "occupied"}
		if w.owner == "" {
			w.owner, s.answer = in.Buyer, "confirmed"
		}
		w.table = slices.Insert(slices.Clone(w.table), i, s)
	}
	if out == nil {
		return true, w
	}
	want := w.table[i].answer
	if w.table[i].buyer != in.Buyer {
		want = "conflict"
	}
	if out.Result != want {
		return false, w
	}
	switch want {
	case "confirmed":
		if w.table[i].receipt == "" {
			w.table = slices.Clone(w.table)
			w.table[i].receipt = out.Receipt
		}
		return out.Owner == in.Buyer && out.Receipt == w.table[i].receipt, w
	case "occupied":
		return out.Owner == "" || out.Owner == w.owner, w
	}
	return true, w
}

var model = porcupine.Model{
	Init: func() interface{} { return world{} },
	Equal: func(a, b interface{}) bool {
		x, y := a.(world), b.(world)
		return x.owner == y.owner && slices.Equal(x.table, y.table)
	},
	Step: func(state, in, out interface{}) (bool, interface{}) {
		o, _ := out.(*row)
		return state.(world).step(in.(row), o)
	},
}

func judge(history string) string {
	calls, order := map[string]*porcupine.Operation{}, []string{}
	for _, line := range strings.Split(strings.TrimSpace(history), "\n") {
		var r row
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			return "unreadable"
		}
		switch r.Type {
		case "invoke":
			calls[r.Attempt] = &porcupine.Operation{ClientId: len(order), Input: r, Call: r.Ord, Output: (*row)(nil), Return: math.MaxInt64}
			order = append(order, r.Attempt)
		case "observe":
			switch r.Result {
			case "confirmed", "occupied", "conflict", "free", "owned":
				c := calls[r.Attempt]
				if c == nil || c.Return != math.MaxInt64 {
					return "skipped" // one attempt answered twice is outside this model
				}
				c.Output, c.Return = &r, r.Ord
			}
		}
	}
	var ops []porcupine.Operation
	for _, a := range order {
		if c := calls[a]; c.Input.(row).Op == "reserve" || c.Return != math.MaxInt64 {
			ops = append(ops, *c)
		}
	}
	switch porcupine.CheckOperationsTimeout(model, ops, 2*time.Second) {
	case porcupine.Ok:
		return "legal"
	case porcupine.Illegal:
		return "violated"
	}
	return "unknown"
}

func main() {
	in, out := bufio.NewScanner(os.Stdin), json.NewEncoder(os.Stdout)
	in.Buffer(nil, 16<<20)
	for in.Scan() {
		var ask struct{ ID, History string }
		if err := json.Unmarshal(in.Bytes(), &ask); err != nil {
			log.Fatal(err)
		}
		// Repeated until the clock can see it. The harness on the other side does the same.
		verdict, n, start := "", int64(0), time.Now()
		for n == 0 || time.Since(start) < 3*time.Millisecond {
			verdict = judge(ask.History)
			n++
		}
		nanos := time.Since(start).Nanoseconds() / n
		if err := out.Encode(map[string]any{"id": ask.ID, "verdict": verdict, "nanos": nanos}); err != nil {
			log.Fatal(err)
		}
	}
}
