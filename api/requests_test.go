package api

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ackfork/evidence"
	"ackfork/external"
	"ackfork/lab"
	"ackfork/review"
	"ackfork/teaching"
)

func file(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func encode(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func scenario(t *testing.T, name string) json.RawMessage {
	t.Helper()
	r, ok := lab.Scenario(name)
	if !ok {
		t.Fatal(name)
	}
	return encode(t, r)
}

type fields map[string]any

// testKey is the public half of the first RFC 8032 test vector. Its private half
// is printed in the standard, so it can protect nothing.
const testKey = "-----BEGIN PUBLIC KEY-----\nMCowBQYDK2VwAyEA11qYAYKxCrfVS/7TyWQHOg7hcvPapiMlrwIaaPcHURo=\n-----END PUBLIC KEY-----\n"

// Every route with every way it can end. A refusal is an *Error, which the
// server turns into status 400. Any other error is a fault of the engine.
func TestRequestMatrix(t *testing.T) {
	g := &Engine{Registry: &review.Registry{}}
	last := scenario(t, "last-seat")
	early := fields{"recipe": last, "baseline": "early", "candidate": "safe"}
	with := func(more fields) fields {
		out := fields{}
		for k, v := range early {
			out[k] = v
		}
		for k, v := range more {
			out[k] = v
		}
		return out
	}
	var future lab.Recipe
	_ = json.Unmarshal(last, &future)
	future.Schema = "ackfork.recipe/v9"
	trace, err := lab.Run(lab.Recipe(must(lab.DecodeRecipe(last))), lab.Safe{})
	if err != nil {
		t.Fatal(err)
	}
	altered := *trace
	altered.Events = altered.Events[1:]
	newer := *trace
	newer.Schema = "ackfork.trace/v9"
	outside := file(t, "docs/evidence/v2/external-last-seat.json")

	for _, c := range []struct {
		name, path string
		body       any    // raw bytes, or a value to encode
		says       string // in the answer
		refuses    string // in the refusal
	}{
		{"info", "info", fields{}, `"scenarios"`, ""},
		{"generate", "generate", fields{"profile": "mixed", "seed": 4}, `"seed":4`, ""},
		{"generate family", "generate", fields{"profile": "leader-change", "seed": 4}, `"actions"`, ""},
		{"generate unknown", "generate", fields{"profile": "x"}, "", "unknown profile"},
		{"run", "run", fields{"recipe": last}, `"policy":"safe"`, ""},
		{"run unknown policy", "run", fields{"recipe": last, "policy": "x"}, "", "unknown policy"},
		{"run future recipe", "run", fields{"recipe": future}, "", "ackfork.recipe/v9"},
		{"run without recipe", "run", fields{}, "", "recipe"},
		{"not JSON", "run", []byte("{"), "", "request"},
		{"trailing data", "run", append(encode(t, early), " 1"...), "", "trailing"},
		{"unknown field", "run", fields{"recipe": last, "command": "x"}, "", "unknown field"},
		{"too large", "run", []byte(strings.Repeat(" ", lab.MaxRecipe*2+1)), "", "larger than"},
		{"unknown route", "shell", fields{"recipe": last}, "", "unknown request"},
		{"fork", "fork", fields{"recipe": last, "at": 300, "actions": []lab.Action{{ID: "h", At: 400, Kind: "heal"}}}, `"shared"`, ""},
		{"fork into the past", "fork", fields{"recipe": last, "at": 300, "actions": []lab.Action{{ID: "h", At: 10, Kind: "heal"}}}, "", "not after the fork"},
		{"fork unknown policy", "fork", fields{"recipe": last, "policy": "x"}, "", "unknown policy"},
		{"cursor unknown policy", "cursor", fields{"recipe": last, "policy": "x"}, "", "unknown policy"},
		{"diverge without other", "diverge", fields{"recipe": last}, "", ""},

		{"audit legal", "audit", file(t, "examples/histories/valid.jsonl"), `"status":"legal"`, ""},
		{"audit violation", "audit", file(t, "examples/histories/violation.jsonl"), `"status":"violation"`, ""},
		{"audit incomplete", "audit", file(t, "examples/histories/incomplete.jsonl"), `"status":"inconclusive"`, ""},
		{"audit malformed", "audit", file(t, "examples/histories/malformed.jsonl"), `"status":"invalid"`, ""},
		{"audit other contract", "audit", file(t, "examples/histories/unsupported.jsonl"), `"status":"unsupported"`, ""},

		{"trace", "trace", encode(t, trace), `"contract"`, ""},
		{"trace altered", "trace", encode(t, altered), "", "changed after it was recorded"},
		{"trace from the future", "trace", encode(t, newer), "", "ackfork.trace/v9"},
		{"trace not JSON", "trace", []byte("x"), "", "trace"},

		{"assure without a key", "assure", fields{"file": "{}", "trust": ""}, "", "not one Ed25519 public key"},
		{"assure", "assure", fields{"file": "{}", "trust": testKey}, `"levels"`, ""},
		{"assure naming a path", "assure", fields{"path": "x"}, "", "unknown field"},

		{"external", "external", outside, `"unavailable"`, ""},
		{"external altered", "external", []byte(strings.Replace(string(outside), external.Held, "fixed-on-this-case", 1)), "", "does not follow"},
		{"external future", "external", []byte(`{"schema":"ackfork.external-evidence/v9"}`), "", "this build reads"},
		{"external naming a program", "external", []byte(strings.Replace(string(outside), `"repeat"`, `"command":["x"],"repeat"`, 1)), "", "unknown field"},

		{"review", "review", early, `"fixed-on-this-case"`, ""},
		{"review reduced", "review", with(fields{"reduce": true}), `"strategy":"hybrid"`, ""},
		{"review each strategy", "review", with(fields{"reduce": true, "strategy": "recovery-aware"}), `"strategy":"recovery-aware"`, ""},
		{"review out of budget", "review", with(fields{"reduce": true, "budget": 12}), "the limit was reached", ""},
		{"review below any budget", "review", with(fields{"reduce": true, "budget": 1}), "budget too small", ""},
		{"review silent", "review", with(fields{"candidate": "silent"}), `"stalled"`, ""},
		{"review unknown strategy", "review", with(fields{"reduce": true, "strategy": "x"}), "", "strategy"},
		{"review huge budget", "review", with(fields{"reduce": true, "budget": maxBudget + 1}), "", "budget"},
		{"review unknown baseline", "review", with(fields{"baseline": "x"}), "", "unknown policy"},
		{"review unknown candidate", "review", with(fields{"candidate": "x"}), "", "unknown policy"},
		{"review unregistered build", "review", with(fields{"separate": true}), "", "no registered build"},
		{"case", "case", with(fields{"reduce": true}), `"schema":"ackfork.case/v2"`, ""},
		{"case below any budget", "case", with(fields{"reduce": true, "budget": 1}), "", "engine runs"},
		{"export", "export", with(fields{"name": "a-test"}), "regression_test.go", ""},
		{"export bad name", "export", with(fields{"name": "../x"}), "", "lowercase"},
		{"export of no fix", "export", with(fields{"name": "a-test", "candidate": "silent"}), "", "only a verified fix"},
		{"export/verify without tools", "export/verify", with(fields{"name": "a-test"}), "", "local server"},
	} {
		b, raw := c.body.([]byte)
		if !raw {
			b = encode(t, c.body)
		}
		v, err := g.Handle(context.Background(), c.path, b)
		var known *Error
		if (c.says == "") != (err != nil) || err != nil && (!errors.As(err, &known) || !strings.Contains(known.Error(), c.refuses)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.refuses)
			continue
		}
		if err == nil && !strings.Contains(string(encode(t, v)), c.says) {
			t.Errorf("%s: the answer lacks %s: %.300s", c.name, c.says, encode(t, v))
		}
	}
	if _, err := (&Engine{}).Handle(context.Background(), "review", encode(t, with(fields{"separate": true}))); err == nil || !strings.Contains(err.Error(), "local server") {
		t.Errorf("separate builds in a browser: %v", err)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// A case that leaves through the API comes back through it with the same verdict,
// and with a changed one it does not.
func TestCaseRoundTrip(t *testing.T) {
	g := &Engine{}
	v, err := g.Handle(context.Background(), "case", encode(t, fields{"recipe": scenario(t, "last-seat"), "baseline": "early", "candidate": "safe", "reduce": true}))
	if err != nil {
		t.Fatal(err)
	}
	b := encode(t, v)
	check := func(b []byte) evidence.Assurance {
		v, err := g.Handle(context.Background(), "verify", b)
		if err != nil {
			t.Fatal(err)
		}
		return v.(evidence.Assurance)
	}
	if x := check(b); x.Status != "verified" || x.Decision != review.Fixed || x.Replayed == 0 {
		t.Errorf("%+v", x)
	}
	if x := check([]byte(strings.Replace(string(b), review.Fixed, review.BothLegal, 1))); x.Status == "verified" {
		t.Error("a changed decision was verified")
	}
}

func TestInfoNamesEveryFaultAsTeaching(t *testing.T) {
	v, _ := (&Engine{}).Handle(context.Background(), "info", nil)
	i := v.(Info)
	if i.Local || i.CanVerify || len(i.Policies) != len(teaching.Names) {
		t.Fatalf("%+v", i)
	}
	for _, p := range i.Policies {
		if p.Teaching == (p.ID == "safe") || p.Label == "" {
			t.Errorf("%+v", p)
		}
	}
}

// The exported test runs for real, in a copy of the module, and every build fails
// for its own reason.
func TestExportIsRun(t *testing.T) {
	root, err := review.ModuleRoot()
	if err != nil {
		t.Fatal(err)
	}
	v, err := (&Engine{Root: root}).Handle(context.Background(), "export/verify", encode(t, fields{"recipe": scenario(t, "last-seat"), "baseline": "early", "candidate": "safe", "name": "api-check"}))
	if err != nil {
		t.Fatal(err)
	}
	all := v.(map[string]any)["outcomes"].([]review.Outcome)
	if len(all) != 4 {
		t.Fatalf("%d outcomes", len(all))
	}
	for _, o := range all {
		if !o.AsExpected {
			t.Errorf("%s: %s", o.Target, o.Output)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "regress", "cases", "api-check")); err == nil {
		t.Error("the check wrote into the source tree")
	}
}

// quitting leaves after a few runs, the way a closed page does.
type quitting struct {
	review.Runner
	left *int
	stop func()
}

func (q quitting) Run(r lab.Recipe) (*lab.Trace, error) {
	if *q.left--; *q.left == 0 {
		q.stop()
	}
	return q.Runner.Run(r)
}

func TestReviewStopsWhenTheCallerLeaves(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	left := 9 // the review itself takes five
	r, _ := lab.Scenario("last-seat")
	early, _ := policy("early")
	safe, _ := policy("safe")
	d := review.Reduce(r, leaving{quitting{early, &left, stop}, ctx}, leaving{quitting{safe, &left, stop}, ctx}, review.Paired, review.Limits{Calls: 600})
	if left != 0 || d.OneMinimal {
		t.Errorf("%d runs started after the caller left, one-minimal %v", -left, d.OneMinimal)
	}
	stop()
	body := encode(t, fields{"recipe": r, "baseline": "early", "candidate": "safe", "reduce": true})
	for _, path := range []string{"review", "case", "export"} {
		if v, err := (&Engine{}).Handle(ctx, path, body); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: %v %v", path, v, err)
		}
	}
}
