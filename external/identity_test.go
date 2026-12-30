package external

import (
	"strings"
	"testing"
)

func TestClientMustMatchSchedule(t *testing.T) {
	e := lastSeat(t)
	r, o := one(t, "good", e)
	if o.Result != Kept {
		t.Fatal(o)
	}
	lines := strings.Split(strings.TrimSpace(r.History), "\n")
	lines[1], lines[len(lines)-3] = lines[len(lines)-3], lines[1]
	r.History = strings.Join(lines, "\n") + "\n"
	if r.judge(&e).Result != Kept {
		t.Fatal("line order changed the verdict")
	}
	e.Steps[0].Calls[0].Client = "renamed"
	if r.judge(&e).Result != Unusable {
		t.Fatal("accepted client name absent from recording")
	}
}

func TestExternalLoss(t *testing.T) {
	for _, fault := range []string{"drop-request", "drop-reply"} {
		t.Run(fault, func(t *testing.T) {
			e := example(t, "loss.json")
			e.Steps[0].Fault = fault
			r, o := one(t, "good", e)
			if o.Result != Kept || !strings.Contains(r.History, "timeout") {
				t.Fatalf("%+v %s", o, r.History)
			}
			want := "free"
			if fault == "drop-reply" {
				want = "owned"
			}
			if !strings.Contains(r.History, `"result":"`+want+`"`) {
				t.Fatalf("expected %s: %s", want, r.History)
			}
			e.Steps[0].Fault = ""
			if r.judge(&e).Result != Unusable {
				t.Fatal("ignored changed fault schedule")
			}
		})
	}
	e := lastSeat(t)
	e.Steps[0].Fault = "drop-request"
	if e.Validate() == nil {
		t.Fatal("ambiguous concurrent fault accepted")
	}
}
