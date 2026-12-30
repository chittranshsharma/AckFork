package lab_test

import (
	"ackfork/lab"
	"testing"
)

func TestTraceBindsPolicy(t *testing.T) {
	r, _ := lab.Scenario("last-seat")
	tr, err := lab.Run(r, lab.Safe{})
	if err != nil || !tr.Sound() {
		t.Fatal(err)
	}
	old := *tr
	old.Schema, old.Identity = lab.TraceSchema1, ""
	if !old.Sound() {
		t.Fatal("legacy digest unreadable")
	}
	tr.Identity = ""
	if tr.Sound() {
		t.Fatal("removed v2 identity accepted")
	}
	tr, err = lab.Run(r, lab.Safe{})
	if err != nil {
		t.Fatal(err)
	}
	tr.Policy = "custom-alias"
	if tr.Sound() {
		t.Fatal("a relabelled trace passed verification")
	}
}
