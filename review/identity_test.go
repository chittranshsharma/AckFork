package review

import (
	"encoding/json"
	"testing"
)

func TestAliasBinding(t *testing.T) {
	v := Compare(recipe(t, "last-seat"), policy("early"), policy("safe"))
	v.Baseline.Build.ID = "old-app"
	v.Candidate.Build.ID = "new-app"
	c := NewCase(v, nil, nil)
	valid := func() bool { b, _ := json.Marshal(c); return VerifyCase(b, false).Consistent }
	if !valid() {
		t.Fatal("rejected original aliases")
	}
	c.Review.Baseline.Build.ID, c.Review.Candidate.Build.ID = "new-app", "old-app"
	if valid() {
		t.Fatal("swapped custom aliases accepted")
	}
}
