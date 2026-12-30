package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"ackfork/lab"
)

func post[T any](t *testing.T, g *Engine, path string, body any) (T, error) {
	t.Helper()
	var out T
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	v, err := g.Handle(context.Background(), path, b)
	if err != nil {
		return out, err
	}
	b, err = json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return out, json.Unmarshal(b, &out)
}

type at struct {
	Recipe lab.Recipe `json:"recipe"`
	Policy string     `json:"policy"`
	Cursor lab.Cursor `json:"cursor"`
	Change lab.Change `json:"change"`
}

// The path a browser takes: pick an event, read what is under way there, hold
// one packet in one branch and lose it in another, and compare the two.
func TestTravelThroughTheAPI(t *testing.T) {
	g := &Engine{}
	r, _ := lab.Scenario("last-seat")
	parent, err := post[Run](t, g, "run", map[string]any{"recipe": r, "policy": "early"})
	if err != nil {
		t.Fatal(err)
	}
	seq := parent.Side.Landmarks.Unsupported
	q := at{r, "early", lab.Cursor{Parent: parent.Trace.Digest, Seq: seq, Side: "after"}, lab.Change{}}
	p, err := post[Point](t, g, "cursor", q)
	if err != nil || !p.Position.Exact || p.Restore == nil || p.Restore.Mode != "cold" || p.Restore.Built == 0 {
		t.Fatalf("first visit: %+v, %v", p, err)
	}
	if e := parent.Trace.Events[seq-1]; p.Position.Cursor.Event != lab.EventID(e) || p.Position.Cursor.At != e.At || p.Position.InTick < 1 || p.Position.InTick > p.Position.OfTick {
		t.Errorf("position %+v", p.Position)
	}
	item := ""
	for _, x := range p.Pending {
		if x.Kind == "message" {
			item = x.ID
		}
	}
	if item == "" {
		t.Fatalf("no packet under way at event %d: %+v", seq, p.Pending)
	}
	q.Cursor = p.Position.Cursor
	var runs [2]Run
	for i, e := range []lab.Edit{{Op: "lose", Item: item}, {Op: "hold", Item: item, Until: q.Cursor.At + 90}} {
		q.Change = lab.Change{Edits: []lab.Edit{e}}
		if runs[i], err = post[Run](t, g, "branch", q); err != nil {
			t.Fatal(err)
		}
		c := runs[i].Change
		if runs[i].Restore.Mode != "warm" || runs[i].Restore.Built != 0 {
			t.Errorf("second visit restored %+v", runs[i].Restore)
		}
		if len(c.Edits) != 1 || runs[i].Trace.Events[c.Edits[0]-1].Kind != "edit" || c.Shared != seq || c.B <= c.Edits[0] {
			t.Errorf("change %+v", c)
		}
		if runs[i].Trace.Recipe.Parent.Digest != parent.Trace.Digest {
			t.Error("the branch forgot its parent")
		}
	}
	d, err := post[lab.Divergence](t, g, "diverge", map[string]any{"recipe": runs[0].Trace.Recipe, "other": runs[1].Trace.Recipe, "policy": "early"})
	if err != nil || d.Shared != seq || d.A == 0 || d.B == 0 {
		t.Errorf("siblings %+v, %v", d, err)
	}
	q.Cursor.Event = "0000000000000000"
	if _, err := post[Run](t, g, "branch", q); err == nil || !strings.Contains(err.Error(), "not the one") {
		t.Errorf("wrong event: %v", err)
	}
	// A point inside an atomic step is described, not entered.
	for s := 1; ; s++ {
		p, err := post[Point](t, g, "cursor", at{r, "early", lab.Cursor{Parent: parent.Trace.Digest, Seq: s, Side: "after"}, lab.Change{}})
		if err != nil {
			t.Fatal(err)
		}
		if !p.Position.Exact {
			if p.Position.Reason == "" || p.Position.Last <= s || len(p.Pending) != 0 {
				t.Errorf("event %d: %+v", s, p)
			}
			break
		}
	}
}

func TestTravelStopsWhenTheCallerLeaves(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	stop()
	r, _ := lab.Scenario("last-seat")
	b, _ := json.Marshal(at{Recipe: r, Cursor: lab.Cursor{Seq: 9, Side: "after"}})
	if _, err := (&Engine{}).Handle(ctx, "cursor", b); err != context.Canceled {
		t.Errorf("got %v", err)
	}
}
