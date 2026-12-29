package api

import (
	"testing"

	"ackfork/lab"
)

// A recording can end long after its last event. Forking in that quiet stretch is valid.
func TestForkAfterTheLastEvent(t *testing.T) {
	r, _ := lab.Scenario("needs-heal")
	var acts []lab.Action
	for _, a := range r.Actions {
		if a.Kind != "heal" {
			acts = append(acts, a)
		}
	}
	r.Actions = acts
	for at := 1900; at < 2000; at++ {
		if _, err := fork(r, query{Policy: "safe", At: at, Actions: []lab.Action{{ID: "heal", At: at + 1, Kind: "heal"}}}); err != nil {
			t.Errorf("at %d: %v", at, err)
		}
	}
}
