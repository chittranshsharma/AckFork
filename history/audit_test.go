package history

import (
	"fmt"
	"math/rand"
	"os"
	"strings"
	"testing"
)

// build assembles a complete single-recorder history. Each step takes the next ordinal.
type build struct {
	f    File
	ord  int64
	last map[string]Row
}

func newBuild() *build {
	return &build{f: File{Envelope: Envelope{
		Type: "envelope", Schema: Schema, Experiment: "t",
		Contract:   OneShot("show-01/A17"),
		Provenance: Provenance{Kind: "synthetic", Source: "unit test"},
		Ordering:   Ordering{Source: OrderRecorder},
		Window:     Window{Complete: true, ClosedWorld: true},
	}}, last: map[string]Row{}}
}

func (b *build) add(r Row) *build {
	b.ord++
	r.Ord = b.ord
	r.ID = fmt.Sprintf("o%d", b.ord)
	b.f.Rows = append(b.f.Rows, r)
	return b
}

func (b *build) reserve(buyer, req, attempt string) *build {
	r := Row{Type: "invoke", Client: buyer, Op: "reserve", Resource: "show-01/A17", Buyer: buyer, Request: req, Attempt: attempt}
	b.last[attempt] = r
	return b.add(r)
}

func (b *build) read(client, attempt string) *build {
	r := Row{Type: "invoke", Client: client, Op: "read", Resource: "show-01/A17", Request: attempt, Attempt: attempt}
	b.last[attempt] = r
	return b.add(r)
}

func (b *build) see(attempt, result, owner, receipt string) *build {
	return b.add(Row{Type: "observe", Attempt: attempt, Request: b.last[attempt].Request, Result: result, Owner: owner, Receipt: receipt})
}

func (b *build) confirmed(attempt string) *build {
	i := b.last[attempt]
	return b.see(attempt, "confirmed", i.Buyer, "rcpt-"+i.Request)
}

func (b *build) done() *File { b.f.EndCount = len(b.f.Rows); b.f.Ended = true; return &b.f }

func TestAuditVectors(t *testing.T) {
	cases := []struct {
		name       string
		f          *File
		contract   Verdict
		completion string
		rule       string // a finding that must exist, when set
	}{
		{"two buyers confirmed", newBuild().reserve("asha", "ra", "ra#1").confirmed("ra#1").reserve("kabir", "rk", "rk#1").confirmed("rk#1").done(),
			Violated, "resolved", "double-confirmation"},
		{"two buyers confirmed while a third call is pending", newBuild().reserve("asha", "ra", "ra#1").confirmed("ra#1").reserve("kabir", "rk", "rk#1").confirmed("rk#1").reserve("mira", "rm", "rm#1").see("rm#1", "timeout", "", "").done(),
			Violated, "unresolved", "double-confirmation"},
		{"one winner one occupied", newBuild().reserve("asha", "ra", "ra#1").confirmed("ra#1").reserve("kabir", "rk", "rk#1").see("rk#1", "occupied", "asha", "").done(),
			Legal, "resolved", ""},
		{"overlap, second invoker wins", newBuild().reserve("asha", "ra", "ra#1").reserve("kabir", "rk", "rk#1").confirmed("rk#1").see("ra#1", "occupied", "kabir", "").done(),
			Legal, "resolved", ""},
		{"overlap, first invoker wins", newBuild().reserve("asha", "ra", "ra#1").reserve("kabir", "rk", "rk#1").confirmed("ra#1").see("rk#1", "occupied", "", "").done(),
			Legal, "resolved", ""},
		{"lost reply then same-ID retry", newBuild().reserve("asha", "ra", "ra#1").see("ra#1", "timeout", "", "").reserve("asha", "ra", "ra#2").confirmed("ra#2").done(),
			Legal, "resolved", ""},
		{"duplicate delivery of one receipt", newBuild().reserve("asha", "ra", "ra#1").reserve("asha", "ra", "ra#2").confirmed("ra#2").confirmed("ra#1").done(),
			Legal, "resolved", ""},
		{"retry exposes a contradictory reply", newBuild().reserve("asha", "ra", "ra#1").confirmed("ra#1").reserve("asha", "ra", "ra#2").see("ra#2", "occupied", "kabir", "").done(),
			Violated, "resolved", "conflicting-replies"},
		{"two receipts for one request", newBuild().reserve("asha", "ra", "ra#1").confirmed("ra#1").reserve("asha", "ra", "ra#2").see("ra#2", "confirmed", "asha", "other").done(),
			Violated, "resolved", "conflicting-replies"},
		{"receipt names another buyer", newBuild().reserve("asha", "ra", "ra#1").see("ra#1", "confirmed", "kabir", "x").done(),
			Violated, "resolved", "receipt-wrong-buyer"},
		{"read overlapping the win may see free", newBuild().read("mira", "q#1").reserve("asha", "ra", "ra#1").confirmed("ra#1").see("q#1", "free", "", "").done(),
			Legal, "resolved", ""},
		{"read overlapping the win may see owner", newBuild().read("mira", "q#1").reserve("asha", "ra", "ra#1").confirmed("ra#1").see("q#1", "owned", "asha", "").done(),
			Legal, "resolved", ""},
		{"read started after success sees free", newBuild().reserve("asha", "ra", "ra#1").confirmed("ra#1").read("mira", "q#1").see("q#1", "free", "", "").done(),
			Violated, "resolved", "stale-read"},
		{"reads go backwards", newBuild().reserve("asha", "ra", "ra#1").see("ra#1", "timeout", "", "").read("m", "q#1").see("q#1", "owned", "asha", "").read("m", "q#2").see("q#2", "free", "", "").done(),
			Violated, "unresolved", "stale-read"},
		{"everyone rejected while free", newBuild().reserve("asha", "ra", "ra#1").see("ra#1", "occupied", "", "").reserve("kabir", "rk", "rk#1").see("rk#1", "occupied", "", "").done(),
			Violated, "resolved", "not-linearizable"},
		{"timeout alone is not a violation", newBuild().reserve("asha", "ra", "ra#1").see("ra#1", "timeout", "", "").done(),
			Legal, "unresolved", ""},
		{"a timed-out claim may have won", newBuild().reserve("asha", "ra", "ra#1").see("ra#1", "timeout", "", "").reserve("kabir", "rk", "rk#1").see("rk#1", "occupied", "asha", "").done(),
			Legal, "unresolved", ""},
		{"queued is not a receipt", newBuild().reserve("asha", "ra", "ra#1").see("ra#1", "queued", "", "").reserve("kabir", "rk", "rk#1").confirmed("rk#1").done(),
			Legal, "unresolved", ""},
		{"reused ID, other buyer, refused", newBuild().reserve("asha", "r1", "r1#1").confirmed("r1#1").reserve("kabir", "r1", "r1#2").see("r1#2", "conflict", "", "").done(),
			Legal, "resolved", "request-id-reuse"},
		{"reused ID, other buyer, both confirmed", newBuild().reserve("asha", "r1", "r1#1").confirmed("r1#1").reserve("kabir", "r1", "r1#2").confirmed("r1#2").done(),
			Violated, "resolved", "double-confirmation"},
		{"conflict without any earlier use", newBuild().reserve("asha", "r1", "r1#1").see("r1#1", "conflict", "", "").done(),
			Violated, "resolved", "not-linearizable"},
		{"empty history proves nothing", newBuild().done(), Inconclusive, "unresolved", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := Audit(c.f)
			if r.Contract != c.contract || r.Completion != c.completion {
				t.Fatalf("got %s/%s want %s/%s\nfindings %+v gaps %+v", r.Contract, r.Completion, c.contract, c.completion, r.Findings, r.Gaps)
			}
			if c.rule == "" {
				return
			}
			for _, x := range r.Findings {
				if x.Rule == c.rule && len(x.Records) > 0 {
					return
				}
			}
			t.Fatalf("no %q finding with records in %+v", c.rule, r.Findings)
		})
	}
}

func TestIncompleteEvidenceIsNeverLegal(t *testing.T) {
	ok := func() *build {
		return newBuild().reserve("asha", "ra", "ra#1").confirmed("ra#1").reserve("kabir", "rk", "rk#1").see("rk#1", "occupied", "asha", "")
	}
	edit := map[string]func(f *File){
		"partial window":      func(f *File) { f.Envelope.Window.Complete = false },
		"open world":          func(f *File) { f.Envelope.Window.ClosedWorld = false },
		"no end record":       func(f *File) { f.Ended = false },
		"end count disagrees": func(f *File) { f.EndCount++ },
		"reply never logged":  func(f *File) { f.Rows = f.Rows[:3]; f.EndCount = 3 },
		"missing invocation":  func(f *File) { f.Rows = f.Rows[1:]; f.EndCount = 3 },
	}
	for name, e := range edit {
		f := ok().done()
		e(f)
		if r := Audit(f); r.Contract != Inconclusive || r.Evidence != "partial" || len(r.Gaps) == 0 {
			t.Errorf("%s: contract=%s evidence=%s gaps=%v", name, r.Contract, r.Evidence, r.Gaps)
		}
	}
	// A narrow contradiction survives missing unrelated context.
	f := newBuild().reserve("asha", "ra", "ra#1").confirmed("ra#1").reserve("kabir", "rk", "rk#1").confirmed("rk#1").done()
	f.Envelope.Window.Complete = false
	f.Rows = f.Rows[1:]
	if r := Audit(f); r.Contract != Violated || r.Evidence != "partial" {
		t.Errorf("narrow witness: %s/%s", r.Contract, r.Evidence)
	}
}

func TestUncertainOrder(t *testing.T) {
	// Without a trusted order the read may have preceded the win. Do not guess.
	stale := newBuild().reserve("asha", "ra", "ra#1").confirmed("ra#1").read("m", "q#1").see("q#1", "free", "", "").done()
	stale.Envelope.Ordering.Source = OrderNone
	if r := Audit(stale); r.Contract != Inconclusive {
		t.Errorf("no order: %s", r.Contract)
	}
	// A declared causal edge from the receipt to the read proves it.
	stale.Envelope.Ordering.Source = OrderEdges
	stale.Edges = []Edge{{Before: "o2", After: "o3"}}
	if r := Audit(stale); r.Contract != Violated {
		t.Errorf("with edge: %s", r.Contract)
	}
	// Every order of this one is legal, so the missing order does not matter.
	any := newBuild().reserve("asha", "ra", "ra#1").confirmed("ra#1").done()
	any.Envelope.Ordering.Source = OrderNone
	if r := Audit(any); r.Contract != Legal {
		t.Errorf("order-insensitive: %s %v", r.Contract, r.Gaps)
	}
	// Two confirmations contradict each other in any order.
	two := newBuild().reserve("asha", "ra", "ra#1").confirmed("ra#1").reserve("kabir", "rk", "rk#1").confirmed("rk#1").done()
	two.Envelope.Ordering.Source = OrderNone
	if r := Audit(two); r.Contract != Violated {
		t.Errorf("double without order: %s", r.Contract)
	}
}

// The enumerator and the Porcupine model are written separately. They must agree everywhere.
func TestCheckersAgreeOnRandomHistories(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	legal, illegal := 0, 0
	for i := 0; i < 20000; i++ {
		n := 1 + rng.Intn(6)
		ops := make([]op, n)
		for j := range ops {
			call := int64(rng.Intn(20))
			o := op{id: fmt.Sprint(j), call: call*2 + 1, ret: (call+1+int64(rng.Intn(10)))*2 + 2}
			who := []string{"a", "b", "c"}[rng.Intn(3)]
			if rng.Intn(3) == 0 {
				o.kind = "read"
				o.result = []string{"free", "owned"}[rng.Intn(2)]
				if o.result == "owned" {
					o.owner = who
				}
			} else {
				o.kind, o.buyer = "reserve", who
				o.request = []string{"r1", "r2", "r3"}[rng.Intn(3)]
				o.result = []string{"confirmed", "occupied", "conflict", ""}[rng.Intn(4)]
				if o.result == "" {
					o.ret = forever
				}
			}
			ops[j] = o
		}
		a, w := enumerate(ops, byTime(ops), 1<<20)
		b := porcupineCheck(ops)
		if a != b {
			t.Fatalf("history %d: enumerator %s porcupine %s\n%+v", i, a, b, ops)
		}
		if a == Legal {
			legal++
			if len(w) == 0 {
				t.Fatal("legal without witness order")
			}
		} else {
			illegal++
		}
	}
	if legal < 1000 || illegal < 1000 {
		t.Fatalf("generator is lopsided: %d legal %d illegal", legal, illegal)
	}
}

func TestBudgetIsInconclusive(t *testing.T) {
	ops := make([]op, 12)
	for i := range ops {
		ops[i] = op{id: fmt.Sprint(i), kind: "read", result: "owned", owner: "z", call: 1, ret: 99}
	}
	ops = append(ops, op{id: "w", kind: "reserve", buyer: "a", request: "r", result: "confirmed", call: 1, ret: 99},
		op{id: "f", kind: "read", result: "free", call: 1, ret: 99})
	if v, _ := enumerate(ops, byTime(ops), 1); v != Inconclusive {
		t.Fatalf("exhausted budget gave %s", v)
	}
}

func TestParseRejects(t *testing.T) {
	env := `{"type":"envelope","schema":"ackfork.history/v1","experiment":"x","contract":{"id":"one-shot-claim/v1","resource":"s/1","initial":"free"},"provenance":{"kind":"synthetic","source":"t"},"ordering":{"source":"single-monotonic-recorder"},"window":{"complete":true,"closedWorld":true}}`
	inv := `{"type":"invoke","id":"o1","ord":1,"client":"a","op":"reserve","resource":"s/1","buyer":"a","request":"r","attempt":"r#1"}`
	cases := map[string]struct{ in, code string }{
		"empty":                {"", "invalid"},
		"no envelope":          {inv, "invalid"},
		"newer schema":         {strings.Replace(env, "history/v1", "history/v9", 1), "unsupported"},
		"release semantics":    {strings.Replace(env, `"initial":"free"`, `"initial":"free","release":true`, 1), "unsupported"},
		"capacity two":         {strings.Replace(env, `"initial":"free"`, `"initial":"free","capacity":2`, 1), "unsupported"},
		"starts owned":         {strings.Replace(env, `"initial":"free"`, `"initial":"owned"`, 1), "unsupported"},
		"unknown field":        {env + "\n" + strings.Replace(inv, `"ord":1`, `"ord":1,"exec":"rm"`, 1), "invalid"},
		"duplicate key":        {env + "\n" + strings.Replace(inv, `"ord":1`, `"ord":1,"ord":2`, 1), "invalid"},
		"missing request":      {env + "\n" + strings.Replace(inv, `"request":"r",`, ``, 1), "invalid"},
		"receipt without ID":   {env + "\n" + inv + "\n" + `{"type":"observe","id":"o2","ord":2,"request":"r","attempt":"r#1","result":"confirmed","owner":"a"}`, "invalid"},
		"unknown result":       {env + "\n" + inv + "\n" + `{"type":"observe","id":"o2","ord":2,"request":"r","attempt":"r#1","result":"probably"}`, "invalid"},
		"altered duplicate ID": {env + "\n" + inv + "\n" + strings.Replace(inv, `"ord":1`, `"ord":2`, 1), "invalid"},
		"clock repeats":        {env + "\n" + inv + "\n" + `{"type":"observe","id":"o2","ord":1,"request":"r","attempt":"r#1","result":"timeout"}`, "invalid"},
		"reply before call":    {env + "\n" + strings.Replace(inv, `"ord":1`, `"ord":5`, 1) + "\n" + `{"type":"observe","id":"o2","ord":2,"request":"r","attempt":"r#1","result":"timeout"}`, "invalid"},
		"second seat":          {env + "\n" + strings.Replace(inv, `"s/1"`, `"s/2"`, 1), "unsupported"},
		"huge line":            {env + "\n" + `{"type":"invoke","id":"` + strings.Repeat("x", MaxLine) + `"}`, "invalid"},
		"deep nesting":         {env + "\n" + strings.Repeat(`{"a":`, 50) + "1" + strings.Repeat("}", 50), "invalid"},
		"not UTF-8":            {env + "\n" + strings.Replace(inv, `"r#1"`, "\"\xff\"", 1), "invalid"},
		"trailing data":        {env + ` {"x":1}`, "invalid"},
		"control characters":   {env + "\n" + strings.Replace(inv, `"r#1"`, `"r\u0000"`, 1), "invalid"},
	}
	for name, c := range cases {
		_, err := Parse(strings.NewReader(c.in))
		ie, ok := err.(*InputError)
		if !ok || ie.Code != c.code {
			t.Errorf("%s: got %v, want code %s", name, err, c.code)
		}
	}
	if _, err := Parse(strings.NewReader(env + "\n" + inv + "\n")); err != nil {
		t.Errorf("control case must parse: %v", err)
	}
}

func TestEncodeRoundTrip(t *testing.T) {
	f := newBuild().reserve("asha", "ra", "ra#1").confirmed("ra#1").read("m", "q#1").see("q#1", "owned", "asha", "").done()
	var sb strings.Builder
	if err := Encode(&sb, f); err != nil {
		t.Fatal(err)
	}
	g, err := Parse(strings.NewReader(sb.String()))
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprintf("%+v", *f) != fmt.Sprintf("%+v", *g) {
		t.Fatalf("round trip changed the history\n%+v\n%+v", *f, *g)
	}
}

func TestExampleFiles(t *testing.T) {
	want := map[string]string{"valid": "legal", "violation": "violation", "incomplete": "inconclusive", "malformed": "invalid", "unsupported": "unsupported"}
	for name, status := range want {
		b, err := os.ReadFile("../examples/histories/" + name + ".jsonl")
		if err != nil {
			t.Fatal(err)
		}
		if r := AuditBytes(b); r.Status != status {
			t.Errorf("%s: status %s want %s", name, r.Status, status)
		}
	}
}
