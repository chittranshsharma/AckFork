package history

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// Cases found by an adversarial read of the oracle. Each one once gave the wrong verdict.
func TestReviewedCounterexamples(t *testing.T) {
	won := func() *build { return newBuild().reserve("alice", "r1", "a1").confirmed("a1") }
	readAs := func(b *build, attempt, request string) *build {
		r := Row{Type: "invoke", Client: "m", Op: "read", Resource: "show-01/A17", Request: request, Attempt: attempt}
		b.last[attempt] = r
		return b.add(r)
	}
	for name, c := range map[string]struct {
		want string
		b    *build
	}{
		"read attempt named like a request hides a receipt": {"violation",
			readAs(newBuild(), "1", "q").see("1", "free", "", "").reserve("alice", "1", "a1").confirmed("a1").reserve("bob", "2", "a2").confirmed("a2")},
		"read attempt named like a request is not a conflict": {"legal",
			readAs(newBuild().reserve("alice", "1", "a1").confirmed("a1"), "1", "q").see("1", "owned", "alice", "")},
		"one read answered with two owners": {"violation",
			won().read("m", "q").see("q", "owned", "alice", "").see("q", "owned", "bob", "")},
		"a duplicated read may answer free, then owned": {"legal",
			newBuild().read("m", "q").reserve("alice", "r1", "a1").see("q", "free", "", "").confirmed("a1").see("q", "owned", "alice", "")},
		"late refusal names someone who never won": {"violation",
			won().reserve("bob", "r2", "b1").see("b1", "occupied", "", "").see("b1", "occupied", "carol", "")},
		"a refusal to one buyer does not settle another": {"inconclusive",
			newBuild().reserve("alice", "r1", "a1").see("a1", "timeout", "", "").reserve("bob", "r1", "b1").see("b1", "conflict", "", "")},
	} {
		if r := Audit(c.b.done()); r.Status != c.want {
			t.Errorf("%s: %s, want %s\n%+v", name, r.Status, c.want, r.Findings)
		}
	}
}

func TestCaseVariantKeysAreDuplicates(t *testing.T) {
	var sb strings.Builder
	_ = Encode(&sb, newBuild().reserve("alice", "r", "r#1").confirmed("r#1").done())
	bad := strings.Replace(sb.String(), `"owner":"alice"`, `"owner":"alice","Owner":"bob"`, 1)
	if _, err := Parse(strings.NewReader(bad)); err == nil {
		t.Fatal("a second spelling of a key replaced the first")
	}
}

// Recorders that stamp records with UnixNano use numbers above 1<<60.
func TestNanosecondOrdinals(t *testing.T) {
	for _, reads := range []int{0, 12} {
		b := newBuild().reserve("alice", "r1", "a1").see("a1", "timeout", "", "").reserve("bob", "r2", "b1").confirmed("b1")
		for i := 0; i < reads; i++ {
			q := fmt.Sprint("q", i)
			b.read("m", q).see(q, "owned", "bob", "")
		}
		f := b.done()
		for i := range f.Rows {
			f.Rows[i].Ord += 1798600000000000000
		}
		if r := Audit(f); r.Status != "inconclusive" { // alice may still have been first
			t.Errorf("%d reads: %s %s", reads, r.Status, r.Error)
		}
	}
}

// Order comes from ord. The position of a line in the file means nothing.
func TestLineOrderIsNotOrder(t *testing.T) {
	f := newBuild().reserve("alice", "r1", "a1").confirmed("a1").read("m", "q").see("q", "owned", "alice", "").see("q", "free", "", "").done()
	f.Rows = []Row{f.Rows[0], f.Rows[1], f.Rows[3], f.Rows[4], f.Rows[2]}
	if r := Audit(f); r.Status != "violation" {
		t.Fatal(r.Status)
	}
}

func TestLostFirstCallIsInconclusive(t *testing.T) {
	f := newBuild().reserve("b", "r", "t0").confirmed("t0").reserve("b", "r", "t1").confirmed("t1").done()
	f.Rows = f.Rows[1:]
	if r := Audit(f); r.Status != "inconclusive" {
		t.Fatal(r.Status, r.Error)
	}
}

// One finding for every pair of receipts would fill memory on a file of ordinary size.
func TestReportStaysSmall(t *testing.T) {
	b := newBuild()
	for i := 0; i < 600; i++ {
		a := fmt.Sprint("a", i)
		b.reserve(a, a, a).confirmed(a)
	}
	r := Audit(b.done())
	if r.Status != "violation" || len(r.Findings) > maxFindings+2 {
		t.Fatalf("%s with %d findings", r.Status, len(r.Findings))
	}
	if last := r.Findings[len(r.Findings)-1]; !strings.Contains(last.Text, "more") {
		t.Fatalf("the cut is not mentioned: %+v", last)
	}
}

// Harmless notes must not crowd the violation out of a report that was cut.
func TestCutReportKeepsTheViolation(t *testing.T) {
	b := newBuild()
	for i := 0; i < maxFindings+20; i++ {
		a := fmt.Sprint("a", i)
		b.reserve(a, "same", a).see(a, "conflict", "", "")
	}
	r := Audit(b.reserve("x", "x", "x").confirmed("x").reserve("y", "y", "y").confirmed("y").done())
	for _, x := range r.Findings {
		if x.Rule == "double-confirmation" {
			return
		}
	}
	t.Fatalf("%s %s, %d findings, none of them the double booking", r.Status, r.Error, len(r.Findings))
}

// Names made up for the report must never settle somebody else's request.
func TestOneNameNeverStandsForTwoClaims(t *testing.T) {
	b := newBuild().reserve("asha", "R", "a1").confirmed("a1")
	for i, q := range []string{"R (ben)", "R (reserve)", "R (o9)", "R (o9) #2"} {
		a := fmt.Sprint("x", i)
		b.reserve("x", q, a).see(a, "occupied", "", "")
	}
	f := b.reserve("ben", "R", "late").see("late", "timeout", "", "").done()
	f.Rows[len(f.Rows)-2].ID = "o9"
	f.Rows[8].ID = "o11"
	r := Audit(f)
	if r.Status != "inconclusive" || len(r.Unresolved) != 1 {
		t.Errorf("%s, open %v, %s", r.Status, r.Unresolved, r.Error)
	}
	seen := map[string]bool{}
	for _, o := range r.Operations {
		if seen[o.ID] {
			t.Errorf("two operations are called %q", o.ID)
		}
		seen[o.ID] = true
	}
}

// The search budget has to bound the time too, also when the last line comes first.
func TestLongChainsEnd(t *testing.T) {
	b := newBuild()
	b.f.Envelope.Ordering.Source = OrderEdges
	const n = 2400
	for i := n; i > 0; i-- {
		a := fmt.Sprint("a", i)
		b.f.Rows = append(b.f.Rows, Row{Type: "invoke", ID: "i" + a, Client: "c", Op: "read", Resource: "show-01/A17", Request: a, Attempt: a}, Row{Type: "observe", ID: "o" + a, Request: a, Attempt: a, Result: "free"})
		if i > 1 {
			b.f.Edges = append(b.f.Edges, Edge{Before: fmt.Sprint("oa", i-1), After: "i" + a})
		}
	}
	start := time.Now()
	if r := Audit(b.done()); r.Status != "legal" {
		t.Errorf("%s: %s %+v", r.Status, r.Error, r.Gaps)
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Errorf("%d records took %v", 2*n, d)
	}
}

// Go reads half of a surrogate pair as the replacement character, so two files
// that differ would read the same.
func TestHalfACharacterIsRefused(t *testing.T) {
	for s, ok := range map[string]bool{`"\ud83d\ude00"`: true, `"\\ud83d"`: true, `"é�"`: true, `"\ud83d"`: false, `"\ude00"`: false, `"\ud83d\u0041"`: false, `"\ud83dx"`: false} {
		if err := CheckShape([]byte(s), 4); (err == nil) != ok {
			t.Errorf("%s: %v", s, err)
		}
	}
}

func TestZeroSeatsAreNotOneSeat(t *testing.T) {
	b, err := os.ReadFile("../examples/histories/valid.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if r := AuditBytes(bytes.Replace(b, []byte(`"capacity":1`), []byte(`"capacity":0`), 1)); r.Status != "unsupported" {
		t.Error(r.Status)
	}
	if r := AuditBytes(bytes.Replace(b, []byte(`,"capacity":1`), nil, 1)); r.Status != "legal" {
		t.Error("a file that leaves it out was fine in version 1:", r.Status)
	}
}
