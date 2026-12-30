package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ackfork/lab"
	"ackfork/review"
	"ackfork/teaching"
)

func TestNativeComparisonVerifiesDependentBindings(t *testing.T) {
	r, _ := lab.Scenario("last-seat")
	v := review.Compare(r, review.InProcess{Who: teaching.All["early"]}, review.InProcess{Who: lab.Safe{}})
	record := func(digit string, damage bool) string {
		v.Baseline.Build.SHA256 = strings.Repeat(digit, 64)
		c := review.NewCase(v, nil, nil)
		if damage {
			c.Full.BaselineBinding = strings.Repeat("0", 64)
		}
		b, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "case.json")
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	a := record("a", false)
	if !onlyNative(a, record("b", false)) {
		t.Error("valid binding changed with native digest")
	}
	if onlyNative(a, record("b", true)) {
		t.Error("invalid binding accepted")
	}
}
