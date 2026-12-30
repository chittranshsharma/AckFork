package history

import "testing"

func TestForcedOverlap(t *testing.T) {
	f := newBuild().reserve("a", "A", "a").reserve("b", "B", "b").confirmed("a").see("b", "occupied", "", "").done()
	f.Envelope.Ordering.Source = OrderEdges
	for i := range f.Rows {
		f.Rows[i].Ord = 0
	}
	// The winner was invoked before the loser got its answer. No possible
	// recorder order forces the loser to precede the winner.
	f.Edges = []Edge{{Before: "o1", After: "o4"}}
	if r := Audit(f); r.Status != "legal" {
		t.Fatalf("forced overlap: %+v", r.Gaps)
	}
	f.Envelope.Window.Complete = false
	if r := Audit(f); r.Status != "inconclusive" {
		t.Fatal("partial file promoted to legal")
	}
	f.Envelope.Window.Complete = true
	f.Edges = nil
	if r := Audit(f); r.Status != "inconclusive" {
		t.Fatalf("unknown order: %s", r.Status)
	}
	f.Edges = []Edge{{Before: "o4", After: "o1"}}
	if r := Audit(f); r.Status != "violation" {
		t.Fatalf("impossible order: %s", r.Status)
	}
}
