// Command ackfork is the headless side of the workbench and its local server.
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"ackfork/api"
	"ackfork/bench"
	"ackfork/history"
	"ackfork/lab"
	"ackfork/review"
	"ackfork/server"
	"ackfork/storage"
	"ackfork/teaching"
	"ackfork/web"
)

// Exit codes, stable for CI.
const (
	exitOK           = 0 // legal and complete, verified, or fixed on this case
	exitViolation    = 1 // an observed violation, a missed obligation, or a review that is not a fix
	exitInconclusive = 2
	exitInput        = 3 // invalid or unsupported input
	exitTool         = 4
)

const usage = `ackfork <command>

  serve                         open the workbench on localhost
  audit <history.jsonl|->       judge a client history
  run <scenario|recipe.json>    run the lab          -policy safe -seed N -out trace.json
                                on real files        -store DIR -stop-at TICK
  generate <profile> <seed>     print a generated recipe
  build                         compile the programs under builds/ and register them
  register <id> <binary>        register your own compatible build
  review <scenario|recipe.json> compare two builds   -baseline early -candidate safe
                                -reduce -case case.json -export NAME -check-export
                                -in-process compares policies without separate builds
  verify <case.json>            recompute a case     -replay
  report <case.json>            write a portable page -out report.html
  sweep                         run seeded schedules -from 1 -seeds 150 -policies safe,early -out FILE
  explore <scenario>            lose every subset of a few messages  -policy safe -start 230 -depth 10
  bench                         run the ablations    -out bench.json
  scenarios                     list shipped scenarios and profiles

Every command prints JSON with -json. Exit codes: 0 ok, 1 violation, missed
deadline or no fix, 2 inconclusive, 3 bad input, 4 tool error.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(exitInput)
	}
	cmd := commands[os.Args[1]]
	if cmd == nil {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(exitInput)
	}
	c := &cli{FlagSet: flag.NewFlagSet("ackfork "+os.Args[1], flag.ContinueOnError)}
	c.asJSON = c.Bool("json", false, "print JSON")
	code, err := cmd(c, os.Args[2:])
	if errors.Is(err, flag.ErrHelp) {
		os.Exit(exitOK)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "ackfork:", err)
		if code == 0 {
			code = exitTool
		}
	}
	os.Exit(code)
}

type cli struct {
	*flag.FlagSet
	asJSON *bool
	args   []string
}

// parse accepts flags before and after positional arguments.
func (c *cli) parse(args []string, want int) error {
	for {
		if err := c.Parse(args); err != nil {
			return err
		}
		if c.NArg() == 0 {
			break
		}
		c.args = append(c.args, c.Arg(0))
		args = c.Args()[1:]
	}
	if len(c.args) != want {
		return fmt.Errorf("%s takes %d argument(s), got %d", c.Name(), want, len(c.args))
	}
	return nil
}

func (c *cli) print(v any, text func()) error {
	if !*c.asJSON {
		text()
		return nil
	}
	e := json.NewEncoder(os.Stdout)
	e.SetIndent("", "  ")
	return e.Encode(v)
}

var commands map[string]func(*cli, []string) (int, error)

func init() {
	commands = map[string]func(*cli, []string) (int, error){
		"serve": serve, "audit": audit, "run": run, "generate": generate, "build": build, "register": register,
		"review": reviewCmd, "verify": verify, "report": report, "sweep": sweep, "explore": explore, "bench": benchCmd, "scenarios": scenarios,
	}
}

func read(name string, limit int64) ([]byte, error) {
	in := os.Stdin
	if name != "-" {
		f, err := os.Open(name)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		in = f
	}
	b, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = fmt.Errorf("%s is larger than %d bytes", name, limit)
	}
	return plain(b), err
}

// plain undoes the encodings Windows PowerShell and Notepad give to text files.
func plain(b []byte) []byte {
	var order binary.ByteOrder
	switch {
	case bytes.HasPrefix(b, []byte("\xef\xbb\xbf")):
		return b[3:]
	case bytes.HasPrefix(b, []byte("\xff\xfe")):
		order = binary.LittleEndian
	case bytes.HasPrefix(b, []byte("\xfe\xff")):
		order = binary.BigEndian
	default:
		return b
	}
	units := make([]uint16, 0, len(b)/2)
	for i := 2; i+1 < len(b); i += 2 {
		units = append(units, order.Uint16(b[i:]))
	}
	return []byte(string(utf16.Decode(units)))
}

func writeJSON(name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return os.WriteFile(name, append(b, '\n'), 0o644)
}

func recipe(name string) (lab.Recipe, error) {
	if r, ok := lab.Scenario(name); ok {
		return r, nil
	}
	b, err := read(name, lab.MaxRecipe)
	if err != nil {
		return lab.Recipe{}, err
	}
	return lab.DecodeRecipe(b)
}

func audit(c *cli, args []string) (int, error) {
	out := c.String("case", "", "write a data-only case file")
	if err := c.parse(args, 1); err != nil {
		return exitInput, err
	}
	b, err := read(c.args[0], history.MaxRows*512)
	if err != nil {
		return exitInput, err
	}
	r := history.AuditBytes(b)
	if *out != "" {
		f, err := history.Parse(bytes.NewReader(b))
		if err != nil {
			return exitInput, err
		}
		if err := writeJSON(*out, review.NewAuditCase(f)); err != nil {
			return exitTool, err
		}
	}
	err = c.print(r, func() { printAudit(r) })
	return auditExit(r), err
}

func auditExit(r history.Report) int {
	switch r.Status {
	case "legal":
		return exitOK
	case "violation":
		return exitViolation
	case "inconclusive":
		return exitInconclusive
	case "invalid", "unsupported":
		return exitInput
	}
	return exitTool
}

func printAudit(r history.Report) {
	fmt.Printf("%-10s %s\n", "status", r.Status)
	if r.Error != "" {
		fmt.Printf("%-10s %s\n", "error", r.Error)
		return
	}
	fmt.Printf("%-10s %s\n%-10s %s\n%-10s %s\n", "contract", r.Contract, "answers", r.Completion, "evidence", r.Evidence)
	for _, f := range r.Findings {
		kind := "breaks"
		if !f.Breaks {
			kind = "note"
		}
		fmt.Printf("%-10s [%s] %s\n%-10s records %s\n", kind, f.Rule, f.Text, "", strings.Join(f.Records, ", "))
	}
	for _, g := range r.Gaps {
		fmt.Printf("%-10s %s\n", "missing", g.Text)
	}
	if len(r.Witness) > 0 && r.Contract == history.Legal {
		fmt.Printf("%-10s %s\n", "one order", strings.Join(r.Witness, " → "))
	}
}

func run(c *cli, args []string) (int, error) {
	policy := c.String("policy", "safe", "safe, or a teaching fault: early, stale, silent, refuse")
	seed := c.Int64("seed", -1, "override the recipe's seed")
	out := c.String("out", "", "write the trace")
	store := c.String("store", "", "keep each node's log in real files under this directory")
	stop := c.Int("stop-at", 0, "stop before this tick, with -store")
	if err := c.parse(args, 1); err != nil {
		return exitInput, err
	}
	r, err := recipe(c.args[0])
	if err != nil {
		return exitInput, err
	}
	who := teaching.All[*policy]
	if who == nil {
		return exitInput, fmt.Errorf("unknown policy %q", *policy)
	}
	if *seed >= 0 {
		r.Seed = *seed
	}
	opt := lab.Options{StopAt: *stop}
	if *store != "" {
		k, err := storage.OpenCluster(*store, r.Nodes)
		if err != nil {
			return exitTool, err
		}
		defer k.Close()
		opt.Boot, opt.Save = k.Boot, k.Save
	}
	t, err := lab.RunWith(r, who, opt)
	if err != nil {
		return exitTool, err
	}
	if *out != "" {
		if err := writeJSON(*out, t); err != nil {
			return exitTool, err
		}
	}
	s := review.Judge(review.Build{ID: *policy}, t)
	err = c.print(s, func() {
		printAudit(s.Contract)
		for _, n := range s.Evidence.Notes[len(s.Contract.Gaps):] { // the lab's own, after the client's
			fmt.Printf("%-10s %s\n", "evidence", n)
		}
		fmt.Printf("%-10s %s\n%-10s %s\n%-10s %d events, digest %s\n", "progress", s.Progress.Status, "protocol", s.Invariants.Status, "trace", s.Events, s.Digest)
	})
	return runExit(s, *stop > 0), err
}

func runExit(s review.Side, stopped bool) int {
	code := auditExit(s.Contract)
	switch {
	case code != exitOK && code != exitInconclusive:
		return code
	case s.Invariants.Status == "violation":
		return exitViolation
	case stopped || s.Evidence.Status != "complete":
		return exitInconclusive
	case s.Progress.Status == "failed":
		return exitViolation
	}
	return code
}

func generate(c *cli, args []string) (int, error) {
	if err := c.parse(args, 2); err != nil {
		return exitInput, err
	}
	seed, err := strconv.ParseInt(c.args[1], 10, 64)
	if err != nil {
		return exitInput, fmt.Errorf("seed: %w", err)
	}
	ok := false
	for _, p := range lab.Profiles {
		ok = ok || p == c.args[0]
	}
	if !ok {
		return exitInput, fmt.Errorf("profiles are %s", strings.Join(lab.Profiles, ", "))
	}
	r := lab.Generate(c.args[0], seed)
	if err := r.Validate(); err != nil {
		return exitInput, err
	}
	*c.asJSON = true
	return exitOK, c.print(r, nil)
}

func registry() (*review.Registry, string, error) {
	root, err := review.ModuleRoot()
	if err != nil {
		return nil, "", err
	}
	g, err := review.OpenRegistry(root)
	return g, root, err
}

func build(c *cli, args []string) (int, error) {
	if err := c.parse(args, 0); err != nil {
		return exitInput, err
	}
	g, root, err := registry()
	if err != nil {
		return exitTool, err
	}
	if err := g.Compile(root); err != nil {
		return exitTool, err
	}
	return exitOK, c.print(g.List(), func() {
		for _, b := range g.List() {
			fmt.Printf("%-8s %-24s sha256 %s\n", b.ID, b.Label, b.SHA256[:16])
		}
	})
}

func register(c *cli, args []string) (int, error) {
	if err := c.parse(args, 2); err != nil {
		return exitInput, err
	}
	g, _, err := registry()
	if err != nil {
		return exitTool, err
	}
	return exitOK, g.Add(c.args[0], c.args[1])
}

func reviewCmd(c *cli, args []string) (int, error) {
	baseline := c.String("baseline", "early", "build ID")
	candidate := c.String("candidate", "safe", "build ID")
	inProcess := c.Bool("in-process", false, "compare responders inside this process")
	reduce := c.Bool("reduce", false, "shrink the case and compare again")
	strategy := c.String("strategy", review.Paired, "paired, recovery-aware or baseline-only")
	budget := c.Int("budget", 600, "engine runs for the reduction")
	caseFile := c.String("case", "", "write a data-only case file")
	export := c.String("export", "", "write a Go regression test under this name")
	check := c.Bool("check-export", false, "run the exported test in a clean copy of the module")
	if err := c.parse(args, 1); err != nil {
		return exitInput, err
	}
	r, err := recipe(c.args[0])
	if err != nil {
		return exitInput, err
	}
	if !review.KnownStrategy(*strategy) {
		return exitInput, fmt.Errorf("unknown strategy %q", *strategy)
	}
	if *budget < 5 {
		return exitInput, fmt.Errorf("a budget of %d runs cannot check the full case", *budget)
	}
	runner := func(id string) (review.Runner, error) {
		who := teaching.All[id]
		if who == nil {
			return nil, fmt.Errorf("unknown policy %q", id)
		}
		return review.InProcess{Who: who, Label: id}, nil
	}
	root := ""
	if !*inProcess || *export != "" {
		g, at, err := registry()
		if err != nil {
			return exitTool, err
		}
		root = at
		if !*inProcess {
			runner = g.Get
		}
	}
	b, err := runner(*baseline)
	if err != nil {
		return exitInput, fmt.Errorf("%w (run: go run ./cmd/ackfork build)", err)
	}
	n, err := runner(*candidate)
	if err != nil {
		return exitInput, fmt.Errorf("%w (run: go run ./cmd/ackfork build)", err)
	}

	type result struct {
		Review    *review.Review    `json:"review"`
		Reduction *review.Reduction `json:"reduction,omitempty"`
		Reduced   *review.Review    `json:"reduced,omitempty"`
		Export    *review.Exported  `json:"export,omitempty"`
		Outcomes  []review.Outcome  `json:"outcomes,omitempty"`
	}
	x := result{Review: review.Compare(r, b, n)}
	if *reduce {
		d := review.Reduce(r, b, n, *strategy, review.Limits{Calls: *budget})
		x.Reduction = &d
		if d.Error == "" {
			x.Reduced = review.Compare(d.Reduced, b, n)
		}
	}
	if *caseFile != "" {
		if err := writeJSON(*caseFile, review.NewCase(x.Review, x.Reduction, x.Reduced)); err != nil {
			return exitTool, err
		}
	}
	if *export != "" {
		if x.Export, err = review.Export(*export, x.Review, x.Reduced); err != nil {
			return exitInput, err
		}
		if err := x.Export.Write(root); err != nil {
			return exitTool, err
		}
		if *check {
			if x.Outcomes, err = x.Export.Verify(root); err != nil {
				return exitTool, err
			}
		}
	}
	code := exitViolation
	switch x.Review.Decision {
	case review.Fixed:
		code = exitOK
		if x.Reduced != nil && x.Reduced.Decision != review.Fixed {
			code = exitViolation
		}
	case review.Inconclusive, review.NotComparable:
		code = exitInconclusive
	case review.Infrastructure:
		code = exitTool
	}
	for _, o := range x.Outcomes {
		if !o.AsExpected {
			code = exitTool
		}
	}
	return code, c.print(x, func() {
		printReview("full case", x.Review)
		if d := x.Reduction; d != nil {
			fmt.Printf("\nreduction  %d → %d actions, %d engine runs, %s\n", len(d.Original.Actions), len(d.Reduced.Actions), d.Calls, d.Stop)
			for _, k := range d.Kept {
				fmt.Printf("  kept %-14s %s\n", k.ID, k.Why)
			}
			if d.Error != "" {
				fmt.Printf("  %s\n", d.Error)
			}
		}
		if x.Reduced != nil {
			fmt.Println()
			printReview("reduced case", x.Reduced)
		}
		if x.Export != nil {
			fmt.Printf("\nexported   regress/cases/%s\n", x.Export.Slug)
			for _, k := range x.Export.Commands {
				fmt.Println("  " + k)
			}
		}
		for _, o := range x.Outcomes {
			state := "fails"
			if o.Passed {
				state = "passes"
			}
			fmt.Printf("  %-8s %-6s as expected: %-5v %s\n", o.Target, state, o.AsExpected, o.Assertion)
		}
	})
}

func printReview(name string, v *review.Review) {
	kind := "two separate builds"
	if !v.Separate {
		kind = "two policies in one program, not a two-build review"
	}
	fmt.Printf("%-10s %s\n%-10s %s\n", "decision", v.Decision, name, kind)
	for _, r := range v.Reasons {
		fmt.Printf("%-10s %s\n", "", r)
	}
	if v.Baseline == nil || v.Candidate == nil {
		return
	}
	fmt.Printf("%-14s %-22s %-22s\n", "", "baseline "+v.Baseline.Build.ID, "candidate "+v.Candidate.Build.ID)
	for _, row := range [][3]string{
		{"contract", string(v.Baseline.Contract.Contract), string(v.Candidate.Contract.Contract)},
		{"progress", v.Baseline.Progress.Status, v.Candidate.Progress.Status},
		{"protocol", v.Baseline.Invariants.Status, v.Candidate.Invariants.Status},
		{"evidence", v.Baseline.Evidence.Status, v.Candidate.Evidence.Status},
	} {
		fmt.Printf("%-14s %-22s %-22s\n", row[0], row[1], row[2])
	}
	for _, k := range v.Controls {
		fmt.Printf("control %-14s ok %-5v %s\n", k.Name, k.OK, k.Text)
	}
}

func verify(c *cli, args []string) (int, error) {
	replay := c.Bool("replay", false, "run the recipes again on this engine")
	if err := c.parse(args, 1); err != nil {
		return exitInput, err
	}
	b, err := read(c.args[0], review.MaxCase)
	if err != nil {
		return exitInput, err
	}
	v := review.VerifyCase(b, *replay)
	code := exitViolation
	switch v.Status {
	case "verified":
		code = exitOK
	case "invalid", "unsupported":
		code = exitInput
	}
	return code, c.print(v, func() {
		fmt.Printf("%-10s %s\n", "status", v.Status)
		for _, p := range [][2]string{{"full", v.Decision}, {"reduced", v.Reduced}, {"audit", v.Audit}} {
			if p[1] != "" {
				fmt.Printf("%-10s %s\n", p[0], p[1])
			}
		}
		fmt.Printf("%-10s %d traces\n", "replayed", v.Replayed)
		for _, d := range append(v.Discrepancies, v.Notes...) {
			fmt.Println("  " + d)
		}
		fmt.Println("Consistent records are not proof of where they came from.")
	})
}

func report(c *cli, args []string) (int, error) {
	out := c.String("out", "report.html", "output file")
	if err := c.parse(args, 1); err != nil {
		return exitInput, err
	}
	b, err := read(c.args[0], review.MaxCase)
	if err != nil {
		return exitInput, err
	}
	v := review.VerifyCase(b, false)
	if !v.Consistent {
		return exitInput, fmt.Errorf("refusing to report a case that does not verify: %s", strings.Join(v.Discrepancies, "; "))
	}
	page, err := web.Fill(b)
	if err != nil {
		return exitTool, err
	}
	if err := os.WriteFile(*out, page, 0o644); err != nil {
		return exitTool, err
	}
	fmt.Printf("wrote %s (%d KB). It opens offline in any browser.\n", *out, len(page)/1024)
	return exitOK, nil
}

func sweep(c *cli, args []string) (int, error) {
	from := c.Int64("from", 1, "first seed")
	seeds := c.Int("seeds", 150, "seeds per profile")
	policies := c.String("policies", "safe,early", "comma separated")
	out := c.String("out", "sweep.jsonl", "one line per finished run, reused on restart")
	if err := c.parse(args, 0); err != nil {
		return exitInput, err
	}
	for _, p := range strings.Split(*policies, ",") {
		if teaching.All[p] == nil {
			return exitInput, fmt.Errorf("unknown policy %q", p)
		}
	}
	s, err := bench.Sweep(*out, *from, *seeds, strings.Split(*policies, ","))
	if err != nil {
		return exitTool, err
	}
	bad := 0
	for _, t := range s.Totals {
		if t.Policy == "safe" {
			bad += t.Violations + t.Errors + t.Invariants
		}
	}
	code := exitOK
	if bad > 0 {
		code = exitViolation
	}
	return code, c.print(s, func() {
		fmt.Printf("%-8s %-16s %9s %6s %10s %12s %6s %11s %10s\n", "policy", "profile", "attempted", "legal", "violations", "inconclusive", "errors", "no progress", "invariants")
		for _, t := range s.Totals {
			fmt.Printf("%-8s %-16s %9d %6d %10d %12d %6d %11d %10d\n", t.Policy, t.Profile, t.Attempted, t.Legal, t.Violations, t.Inconclusive, t.Errors, t.NoProgress, t.Invariants)
		}
		fmt.Printf("ran %d, resumed %d, %.1f s\n", s.Ran, s.Resumed, float64(s.WallMillis)/1000)
	})
}

func explore(c *cli, args []string) (int, error) {
	policy := c.String("policy", "safe", "responder")
	start := c.Int("start", 230, "first tick considered")
	depth := c.Int("depth", 10, "messages that may each be lost, up to 16")
	if err := c.parse(args, 1); err != nil {
		return exitInput, err
	}
	x, err := bench.Explore(c.args[0], *policy, *start, *depth)
	if err != nil {
		return exitInput, err
	}
	code := exitOK
	if x.Status["violation"] > 0 || x.Invariants > 0 {
		code = exitViolation
	}
	return code, c.print(x, func() {
		fmt.Printf("%d runs, %d different traces, %v, %d invariant violations\n%s\n", x.Runs, x.Distinct, x.Status, x.Invariants, x.Limits)
	})
}

func benchCmd(c *cli, args []string) (int, error) {
	out := c.String("out", "", "write JSON results")
	seeds := c.Int("seeds", 300, "seeds searched per family and fault")
	limit := c.Int("cases", 10, "cases kept per family and fault")
	heldOut := c.String("held-out", "", "also evaluate this frozen corpus directory")
	if err := c.parse(args, 0); err != nil {
		return exitInput, err
	}
	limits := []review.Limits{{Calls: 40}, {Calls: 400}, {Calls: 1 << 20, Wall: 100 * time.Millisecond}}
	var all struct {
		Corpus   []bench.Verdict     `json:"corpus"`
		Supply   []bench.Supply      `json:"supply"`
		Frozen   string              `json:"heldOutManifestSha256,omitempty"`
		Totals   []bench.ShrinkTotal `json:"totals"`
		Families []bench.ShrinkTotal `json:"families"`
		Rows     []bench.ShrinkRow   `json:"rows"`
	}
	var err error
	if all.Corpus, err = bench.Classify(); err != nil {
		return exitTool, err
	}
	cases, supply := bench.Failures("exploratory", 1, *seeds, *limit)
	all.Supply = supply
	heal, _ := lab.Scenario("needs-heal")
	cases = append(cases, bench.Failure{Set: "constructed", Family: "needs-heal", Baseline: "early", Recipe: heal})
	if *heldOut != "" {
		frozen, sum, err := bench.LoadCorpus(*heldOut)
		if err != nil {
			return exitInput, err
		}
		cases, all.Frozen = append(cases, frozen...), sum
	}
	all.Rows = bench.ShrinkAll(cases, limits)
	all.Totals = bench.Summarize(all.Rows, func(r bench.ShrinkRow) string { return r.Set })
	all.Families = bench.Summarize(all.Rows, func(r bench.ShrinkRow) string { return r.Set + " " + r.Family + " " + r.Baseline })
	if *out != "" {
		if err := writeJSON(*out, all); err != nil {
			return exitTool, err
		}
	}
	code := exitOK
	for _, r := range all.Rows {
		if r.Error != "" {
			fmt.Fprintf(os.Stderr, "%s %s %s: %s\n", r.Set, r.Case, r.Strategy, r.Error)
			code = exitTool
		}
	}
	return code, c.print(all, func() {
		mark := map[bool]string{true: "sign off", false: "block"}
		fmt.Printf("%-34s %-9s %-9s %-9s %-9s %-9s %s\n", "case", "truth", "final", "output", "checker", "full", "decision")
		for _, v := range all.Corpus {
			fmt.Printf("%-34s %-9s %-9s %-9s %-9s %-9s %s\n", v.Case, mark[v.Truth], mark[v.Final], mark[v.Output], mark[v.Checker], mark[v.Full], v.Decision)
		}
		fmt.Printf("\n%-18s %-9s %6s %10s %7s %6s\n", "generated family", "fault", "seeds", "violating", "usable", "taken")
		for _, s := range all.Supply {
			fmt.Printf("%-18s %-9s %6d %10d %7d %6d\n", s.Family, s.Baseline, s.Seeds, s.Violating, s.Usable, s.Taken)
		}
		table := func(ts []bench.ShrinkTotal, limit string) {
			fmt.Printf("\n%-34s %-15s %-9s %5s %9s %9s %8s %11s %8s %13s %7s %7s %9s\n", "group", "strategy", "limit", "cases", "same rule", "same harm", "new harm", "valid pairs", "minimal", "actions", "search", "verify", "search ms")
			for _, t := range ts {
				if limit == "" || t.Limit == limit {
					fmt.Printf("%-34s %-15s %-9s %5d %9d %9d %8d %11d %8d %6d→%-6d %7d %7d %9.0f\n", t.Group, t.Strategy, t.Limit, t.Cases, t.SameRule, t.SameHarm, t.NewHarm, t.ValidPair, t.OneMinimal, t.Before, t.After, t.Search, t.Verify, t.Millis)
				}
			}
		}
		table(all.Totals, "")
		table(all.Families, "400 runs")
	})
}

func scenarios(c *cli, args []string) (int, error) {
	if err := c.parse(args, 0); err != nil {
		return exitInput, err
	}
	return exitOK, c.print(lab.Scenarios(), func() {
		for _, r := range lab.Scenarios() {
			fmt.Printf("%-20s %s\n", r.Name, r.Note)
		}
		p := append([]string(nil), lab.Profiles...)
		sort.Strings(p)
		fmt.Printf("\ngenerated profiles: %s\n", strings.Join(p, ", "))
	})
}

func serve(c *cli, args []string) (int, error) {
	addr := c.String("addr", "127.0.0.1:7117", "loopback address")
	if err := c.parse(args, 0); err != nil {
		return exitInput, err
	}
	g := &api.Engine{Registry: &review.Registry{}}
	if r, root, err := registry(); err == nil {
		g.Registry = r
		if _, err := os.Stat(filepath.Join(root, "vendor")); err == nil {
			g.Root = root
		}
	} else {
		fmt.Println("Not in the source tree: separate builds and exported test runs are off.")
	}
	if !server.Loopback(*addr) {
		return exitInput, fmt.Errorf("%s is not a loopback address, for example 127.0.0.1:7117", *addr)
	}
	return exitTool, server.Serve(*addr, server.New(g, web.Site()), func(url string) {
		fmt.Printf("AckFork is at %s\n%d registered builds. Press Ctrl+C to stop.\n", url, len(g.Registry.Paths))
	})
}
