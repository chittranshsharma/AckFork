package main

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"

	"ackfork/history"
)

// audit goes through the encoded file, as a separate process would.
func audit(t *testing.T, bug bool) history.Report {
	var b bytes.Buffer
	if err := run(bug).Write(&b); err != nil {
		t.Fatal(err)
	}
	return history.AuditBytes(b.Bytes())
}

func TestIndependentServiceHistories(t *testing.T) {
	if r := audit(t, false); r.Status != "legal" || r.Evidence != "complete" {
		t.Fatalf("correct service: %s %+v", r.Status, r.Findings)
	}
	r := audit(t, true)
	if r.Status != "violation" || r.Findings[0].Rule != "double-confirmation" {
		t.Fatalf("split check: %s %+v", r.Status, r.Findings)
	}
}

func TestCaptureSharesNothingWithTheLab(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "ackfork/capture", "ackfork/history").Output()
	if err != nil {
		t.Skip("go tool unavailable")
	}
	for _, p := range strings.Fields(string(out)) {
		if strings.HasPrefix(p, "ackfork/") && p != "ackfork/capture" && p != "ackfork/history" {
			t.Errorf("oracle depends on %s", p)
		}
	}
}
