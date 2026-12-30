package review

import (
	"slices"
	"testing"
)

// An outside reducer must get the same answers and the same bill as the paired
// strategy, or a comparison between them means nothing.
func TestProbeAnswersLikeThePairedStrategy(t *testing.T) {
	r := recipe(t, "last-seat")
	n := 0
	p, err := NewProbe(r, counted{policy("early"), &n, 0}, counted{policy("safe"), &n, 0}, Limits{Calls: 400})
	if err != nil {
		t.Fatal(err)
	}
	d := Reduce(r, policy("early"), policy("safe"), Paired, Limits{Calls: 400})
	var left []string
	for _, id := range p.Free() {
		if slices.ContainsFunc(d.Kept, func(k Kept) bool { return k.ID == id }) {
			left = append(left, id)
		}
	}
	if yes, ok := p.Test(left); !yes || !ok {
		t.Errorf("the paired result is not accepted: %v", left)
	}
	for i := range left {
		if yes, _ := p.Test(slices.Delete(slices.Clone(left), i, i+1)); yes {
			t.Errorf("%s could still go", left[i])
		}
	}
	if yes, _ := p.Test(nil); yes {
		t.Error("nothing at all still reproduces")
	}
	if n != p.Calls() {
		t.Errorf("%d runs reported, %d happened", p.Calls(), n)
	}
	small, err := NewProbe(r, policy("early"), policy("safe"), Limits{Calls: 6})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := small.Test(nil); ok {
		t.Error("went past the limit")
	}
	if _, err := NewProbe(r, policy("safe"), policy("safe"), Limits{Calls: 400}); err == nil {
		t.Error("nothing to reduce, and no error")
	}
}
