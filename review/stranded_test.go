package review

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"ackfork/history"
)

// The rule for abandoned requests against its definition, on every kind of small
// recording: somebody asked first, got nothing in time, and a later one did.
func TestStrandedAgainstItsDefinition(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	const deadline = 10
	yes, no := 0, 0
	for range 20_000 {
		var rows []history.Row
		at, tick := map[string]int{}, 0
		type req struct {
			first, answered int // row number of the first call, and tick of the first answer in time or 99
		}
		reqs := map[string]*req{}
		late := map[string]bool{}
		for i := range 3 + rng.IntN(7) {
			tick += rng.IntN(4)
			q, id := fmt.Sprint("q", rng.IntN(4)), fmt.Sprint("e", i)
			at[id] = tick
			if reqs[q] == nil || rng.IntN(4) == 0 {
				if reqs[q] == nil {
					reqs[q] = &req{i, 99}
				}
				rows = append(rows, history.Row{Type: "invoke", ID: id, Request: q})
				continue
			}
			res := []string{"confirmed", "occupied", "owned", "timeout", "retry", "queued", "pending"}[rng.IntN(7)]
			rows = append(rows, history.Row{Type: "observe", ID: id, Request: q, Result: res})
			if slices.Contains([]string{"confirmed", "occupied", "owned"}, res) {
				reqs[q].answered = min(reqs[q].answered, tick)
			}
		}
		var want []string
		for name, q := range reqs {
			late[name] = q.answered > deadline
			for _, p := range reqs {
				if q.answered > deadline && p.answered <= deadline && p.first > q.first && !slices.Contains(want, name) {
					want = append(want, name)
				}
			}
		}
		var got []string
		if f := stranded(rows, at, deadline, late); f != nil {
			got = slices.Clone(f.Requests)
		}
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(want, got) {
			t.Fatalf("want %v, got %v\n%+v\n%v", want, got, rows, at)
		}
		if len(want) > 0 {
			yes++
		} else {
			no++
		}
	}
	if yes < 1000 || no < 1000 {
		t.Fatalf("lopsided sample: %d and %d", yes, no)
	}
}
