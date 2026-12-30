package api

import (
	"ackfork/lab"
	"ackfork/review"
	"ackfork/teaching"
	"context"
	"encoding/json"
	"os"
	"testing"
)

func TestReplayedImportsRetainCheckpoints(t *testing.T) {
	r, _ := lab.Scenario("last-seat")
	v := review.Compare(r, review.InProcess{Who: teaching.All["early"]}, review.InProcess{Who: lab.Safe{}})
	tr := v.Traces[0]
	for path, body := range map[string]any{"trace": tr, "verify": review.NewCase(v, nil, nil)} {
		t.Run(path, func(t *testing.T) {
			g := &Engine{}
			b, _ := json.Marshal(body)
			if _, err := g.Handle(context.Background(), path, b); err != nil {
				t.Fatal(err)
			}
			p, err := post[Point](t, g, "cursor", at{Recipe: r, Policy: "early", Cursor: lab.Cursor{Parent: tr.Digest, Seq: v.Baseline.Landmarks.Unsupported, Side: "after"}})
			if err != nil || p.Restore == nil || p.Restore.Built != 0 || p.Restore.Mode != "warm" {
				t.Fatalf("replayed the parent again: %+v %v", p.Restore, err)
			}
		})
	}
}

func TestSeparateReviewRetainsMatchingLocalTimeline(t *testing.T) {
	if testing.Short() {
		t.Skip("builds two real programs")
	}
	root, err := review.ModuleRoot()
	if err != nil {
		t.Fatal(err)
	}
	reg, err := review.OpenRegistry(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Compile(root); err != nil {
		t.Fatal(err)
	}
	g := &Engine{Registry: reg}
	r, _ := lab.Scenario("last-seat")
	v, err := post[Pairing](t, g, "review", fields{"recipe": r, "baseline": "early", "candidate": "safe", "separate": true})
	if err != nil || !v.Review.Separate {
		t.Fatal(err)
	}
	for _, tr := range []*lab.Trace{v.Baseline, v.Candidate} {
		p, err := post[Point](t, g, "cursor", at{Recipe: r, Policy: tr.Policy, Cursor: lab.Cursor{Parent: tr.Digest, Seq: len(tr.Events), Side: "after"}})
		if err != nil || p.Restore == nil || p.Restore.Mode != "warm" || p.Restore.Built != 0 {
			t.Fatalf("%s: %+v %v", tr.Policy, p.Restore, err)
		}
	}

	// The trusted program can disappear after registration, e.g. during a rebuild.
	bin := reg.Paths["safe"]
	if err := os.Rename(bin, bin+".offline"); err != nil {
		t.Fatal(err)
	}
	if _, err := post[Pairing](t, g, "review", fields{"recipe": r, "baseline": "early", "candidate": "safe", "separate": true}); err == nil {
		t.Fatal("returned a successful response containing a missing trace")
	}
}
