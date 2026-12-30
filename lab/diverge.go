package lab

import (
	"encoding/json"
	"reflect"
	"slices"
)

// Divergence compares two runs that share a past.
type Divergence struct {
	Shared  int      `json:"shared"`  // events that are byte for byte the same
	Edits   []int    `json:"edits"`   // events of B that are changes made by hand, not effects
	Gone    []int    `json:"gone"`    // the same of A: inputs and changes that B does not have
	A       int      `json:"a"`       // first event with another effect, in each run. 0 is none
	B       int      `json:"b"`       //
	Answers []Answer `json:"answers"` // requests whose last definite answer differs
}

// Answer is what a client was finally told about one request in two runs. An
// empty result means no answer was seen.
type Answer struct {
	Client  string    `json:"client"`
	Request string    `json:"request"`
	Op      string    `json:"op"`
	A       [3]string `json:"a"` // result, owner, receipt
	B       [3]string `json:"b"`
}

// Diverge finds where two runs part. Changes made by hand are listed apart,
// wherever they stand, so A and B point at the first consequence and never at a
// change itself.
func Diverge(a, b *Trace) Divergence {
	d := Divergence{}
	for d.Shared < min(len(a.Events), len(b.Events)) && text(a.Events[d.Shared]) == text(b.Events[d.Shared]) {
		d.Shared++
	}
	d.Gone, d.Edits = byHand(a, b.Recipe, d.Shared), byHand(b, a.Recipe, d.Shared)
	x, y := effects(a, d.Gone, d.Shared), effects(b, d.Edits, d.Shared)
	i := 0
	for i < min(len(x), len(y)) && x[i].text == y[i].text {
		i++
	}
	if i < len(x) {
		d.A = x[i].seq
	}
	if i < len(y) {
		d.B = y[i].seq
	}
	d.Answers = answers(a, b)
	return d
}

func text(e Event) string {
	x, err := json.Marshal(e)
	if err != nil {
		panic(err)
	}
	return string(x)
}

// byHand lists the events after the shared part that are changes by the user:
// edits of pending work, and inputs that the other recipe does not have.
func byHand(t *Trace, other Recipe, shared int) []int {
	theirs := map[string]Action{}
	for _, x := range inputs(other) {
		theirs[x.ID] = x
	}
	own := map[string]bool{}
	for _, x := range inputs(t.Recipe) {
		if y, ok := theirs[x.ID]; !ok || !reflect.DeepEqual(x, y) {
			own[x.ID] = true
		}
	}
	out := []int{}
	for _, e := range t.Events[shared:] {
		if e.Kind == "edit" || own[e.Action] {
			out = append(out, e.Seq)
		}
	}
	return out
}

func inputs(r Recipe) []Action {
	out := slices.Clone(r.Actions)
	for _, c := range r.Cuts {
		out = append(out, c.Do...)
	}
	return out
}

type numbered struct {
	seq  int
	text string
}

// effects lists the events after the shared part without the changes and
// without row numbers. One added row then does not make every following row
// look different. What an event does and when is what counts.
func effects(t *Trace, hand []int, shared int) []numbered {
	out := []numbered{}
	for _, e := range t.Events[shared:] {
		if len(hand) > 0 && hand[0] == e.Seq {
			hand = hand[1:]
			continue
		}
		seq := e.Seq
		e.Seq, e.Cause = 0, 0
		out = append(out, numbered{seq, text(e)})
	}
	return out
}

// answers compares what each client was told last. A definite answer is not
// taken back by a later attempt that got none.
func answers(a, b *Trace) []Answer {
	type key struct{ client, request string }
	out := []Answer{}
	place := map[key]int{}
	for k, t := range []*Trace{a, b} {
		client := map[string]string{} // by attempt
		for _, r := range t.History.Rows {
			if r.Type == "invoke" {
				client[r.Attempt] = r.Client
			}
			at := key{client[r.Attempt], r.Request}
			i, ok := place[at]
			if !ok {
				i = len(out)
				place[at] = i
				out = append(out, Answer{Client: at.client, Request: r.Request})
			}
			if r.Op != "" {
				out[i].Op = r.Op
			}
			to := &out[i].A
			if k == 1 {
				to = &out[i].B
			}
			if r.Result != "" && (definite[r.Result] || !definite[to[0]]) {
				*to = [3]string{r.Result, r.Owner, r.Receipt}
			}
		}
	}
	return slices.DeleteFunc(out, func(x Answer) bool { return x.A == x.B })
}

var definite = map[string]bool{"confirmed": true, "occupied": true, "conflict": true, "free": true, "owned": true}
