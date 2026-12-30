// Command versus compares AckFork with tools other people wrote, on the parts
// where they do the same job. It needs Go, Python 3.10 and network access the
// first time, to fetch the pinned tools.
//
//	go run ./scripts/versus -out docs/evidence/v2             fetch, build, run both, write raw lines
//	go run ./scripts/versus -from docs/evidence/v2            print the tables again from the raw lines
//
// The checker part compares history.Audit with upstream Porcupine and with an
// exhaustive check in Python. The reducer part compares two strategies with
// picire's delta debugging, which asks AckFork's own predicate.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"ackfork/bench"
	"ackfork/history"
	"ackfork/lab"
	"ackfork/review"
	"ackfork/teaching"
)

type verdict struct {
	Set       string `json:"set"`
	ID        string `json:"id"`
	Attempts  int    `json:"attempts"`
	AckFork   string `json:"ackfork"`            // status
	Contract  string `json:"contract,omitempty"` // the verdict that is compared. The status also counts open claims.
	Rule      string `json:"rule,omitempty"`
	Porcupine string `json:"porcupine"`
	Oracle    string `json:"oracle"`
	Nanos     int64  `json:"ackforkNanos"` // mean over at least 3 ms, parsing included, on both sides
	Theirs    int64  `json:"porcupineNanos"`
	Excluded  string `json:"excluded,omitempty"`
}

type reduced struct {
	bench.ShrinkRow
	Stopped bool  `json:"stopped"`
	Asked   int   `json:"asked,omitempty"`     // proposals
	Own     int64 `json:"ownMicros,omitempty"` // time in the search itself, without the predicate
}

type setup struct {
	Tools  map[string]string `json:"tools"`
	Cold   map[string]int64  `json:"coldMillis"` // fetch and build, and one start on an empty input
	System string            `json:"system"`
	CPUs   int               `json:"cpus"`
}

func main() {
	log.SetFlags(0)
	out := flag.String("out", "", "folder for the raw lines")
	from := flag.String("from", "", "folder with raw lines to read")
	corpus := flag.String("corpus", "bench/v2/eval", "failures to reduce")
	work := flag.String("work", "", "folder that keeps the fetched tools for the next time")
	flag.Parse()
	if (*out == "") == (*from == "") {
		flag.Usage()
		os.Exit(3)
	}
	var s setup
	var vs []verdict
	var rs []reduced
	dir := *from
	if *out != "" {
		dir = *out
		w := *work
		if w == "" {
			var err error
			w, err = os.MkdirTemp("", "ackfork-versus-")
			check(err)
			defer os.RemoveAll(w)
		}
		w, err := filepath.Abs(w)
		check(err)
		t := fetch(w, &s)
		vs = checkers(t, &s)
		rs = reducers(t, *corpus, &s)
		b, err := json.MarshalIndent(s, "", "  ")
		check(err)
		check(os.WriteFile(filepath.Join(dir, "versus-setup.json"), append(b, '\n'), 0o644))
		save(filepath.Join(dir, "versus-checker.jsonl"), vs)
		save(filepath.Join(dir, "versus-reducer.jsonl"), rs)
	}
	b, err := os.ReadFile(filepath.Join(dir, "versus-setup.json"))
	check(err)
	s = setup{}
	check(json.Unmarshal(b, &s))
	report(s, load[verdict](filepath.Join(dir, "versus-checker.jsonl")), load[reduced](filepath.Join(dir, "versus-reducer.jsonl")))
}

type tools struct{ porcupine, python string }

// fetch builds both tools from pinned files. Go checks go.sum, pip checks hashes.
func fetch(work string, s *setup) (t tools) {
	s.System, s.CPUs = runtime.GOOS+"/"+runtime.GOARCH, runtime.NumCPU()
	s.Tools, s.Cold = map[string]string{"go": runtime.Version(), "porcupine": "v1.3.1"}, map[string]int64{}
	timed := func(name string, f func()) {
		start := time.Now()
		f()
		s.Cold[name] = time.Since(start).Milliseconds()
	}
	t.porcupine = filepath.Join(work, "porcupine.exe") // the suffix is needed on Windows and harmless elsewhere
	timed("build porcupine", func() { sh("compare/porcupine", "go", "build", "-o", t.porcupine, ".") })
	venv := filepath.Join(work, "venv")
	t.python = filepath.Join(venv, "bin", "python")
	if runtime.GOOS == "windows" {
		t.python = filepath.Join(venv, "Scripts", "python.exe")
	}
	if _, err := os.Stat(t.python); err != nil {
		base, err := exec.LookPath("python")
		if err != nil {
			base = "python3"
		}
		timed("install picire", func() {
			sh(".", base, "-m", "venv", venv)
			sh(".", t.python, "-m", "pip", "install", "--quiet", "--disable-pip-version-check", "--only-binary=:all:", "--require-hashes", "-r", "compare/requirements.txt")
		})
	}
	return
}

func sh(dir, name string, args ...string) {
	c := exec.Command(name, args...)
	c.Dir = dir
	if b, err := c.CombinedOutput(); err != nil {
		log.Fatalf("%s: %v\n%s", name, err, b)
	}
}

// talk is a program that answers one JSON line per JSON line.
type talk struct {
	in  io.WriteCloser
	out *bufio.Scanner
	cmd *exec.Cmd
}

func start(name string, args ...string) *talk {
	c := exec.Command(name, args...)
	c.Stderr = os.Stderr
	in, err := c.StdinPipe()
	check(err)
	out, err := c.StdoutPipe()
	check(err)
	check(c.Start())
	sc := bufio.NewScanner(out)
	sc.Buffer(nil, 16<<20)
	return &talk{in, sc, c}
}

func (t *talk) say(v any) {
	b, err := json.Marshal(v)
	check(err)
	_, err = t.in.Write(append(b, '\n'))
	check(err)
}

func (t *talk) hear(v any) {
	if !t.out.Scan() {
		log.Fatalf("%s stopped answering", filepath.Base(t.cmd.Path))
	}
	check(json.Unmarshal(t.out.Bytes(), v))
}

func (t *talk) end() { check(t.in.Close()); check(t.cmd.Wait()) }

// checkers

type sample struct{ set, id, text string }

func samples() (all []sample) {
	add := func(set, pattern string) {
		files, err := filepath.Glob(pattern)
		check(err)
		for _, f := range files {
			b, err := os.ReadFile(f)
			check(err)
			all = append(all, sample{set, strings.TrimSuffix(filepath.Base(f), ".jsonl"), string(b)})
		}
	}
	add("shipped examples", "examples/histories/*.jsonl")
	add("lab mechanisms", "docs/evidence/v2/mechanisms/*.jsonl")
	b, err := os.ReadFile("docs/evidence/v2/external-last-seat.json")
	check(err)
	var ev struct {
		Runs []struct {
			Target, Mode, History string
			N                     int
		}
	}
	check(json.Unmarshal(b, &ev))
	for _, r := range ev.Runs {
		all = append(all, sample{"real service", fmt.Sprintf("%s %s %d", r.Target, r.Mode, r.N), r.History})
	}
	for seed := range 3000 {
		all = append(all, sample{"random, small", fmt.Sprint(seed), random(uint64(seed), 2+seed%5, seed%2 == 1)})
	}
	for _, n := range []int{10, 25, 50, 100, 200} {
		for seed := range 40 {
			all = append(all, sample{fmt.Sprintf("random, %d calls", n), fmt.Sprint(seed), random(uint64(100_000+seed), n, seed%2 == 1)})
		}
	}
	return
}

// random plays a correct seat behind slow links, then may change one answer. It
// makes no judgment: a changed answer can still be legal.
func random(seed uint64, n int, change bool) string {
	r := rand.New(rand.NewPCG(seed, 7))
	type call struct {
		row        history.Row
		start, end int
		reply      history.Row
	}
	var calls []*call
	tries := map[string]int{}
	for i := range n {
		c := &call{start: r.IntN(4 * n)}
		c.end = c.start + 1 + r.IntN(12)
		c.row = history.Row{Type: "invoke", Client: fmt.Sprintf("c%d", i), Op: "reserve", Resource: "seat"}
		q := r.IntN(n)
		c.row.Request, c.row.Buyer = fmt.Sprintf("q%d", q), fmt.Sprintf("b%d", q)
		switch x := r.IntN(20); {
		case x < 6:
			c.row.Op, c.row.Buyer, c.row.Request = "read", "", fmt.Sprintf("r%d", i)
		case x == 6:
			c.row.Buyer = "other"
		}
		tries[c.row.Request]++
		c.row.Attempt = fmt.Sprintf("%s#%d", c.row.Request, tries[c.row.Request])
		calls = append(calls, c)
	}
	// Each call takes effect at one moment between its start and its end.
	at := map[*call]float64{}
	for _, c := range calls {
		at[c] = float64(c.start) + r.Float64()*float64(c.end-c.start)
	}
	order := slices.Clone(calls)
	sort.Slice(order, func(i, j int) bool { return at[order[i]] < at[order[j]] })
	owner, first := "", map[string]history.Row{}
	for _, c := range order {
		a := history.Row{Type: "observe", Request: c.row.Request, Attempt: c.row.Attempt, Result: "free"}
		old, seen := first[c.row.Request]
		switch {
		case c.row.Op == "read" && owner != "":
			a.Result, a.Owner = "owned", owner
		case c.row.Op == "read":
		case seen && old.Buyer != c.row.Buyer:
			a.Result = "conflict"
		case seen:
			a.Result, a.Owner, a.Receipt = old.Result, old.Owner, old.Receipt
		default:
			if a.Result, a.Owner = "occupied", owner; owner == "" {
				owner = c.row.Buyer
				a.Result, a.Owner, a.Receipt = "confirmed", owner, "t-"+c.row.Request
			}
			keep := a
			keep.Buyer = c.row.Buyer
			first[c.row.Request] = keep
		}
		if r.IntN(8) == 0 {
			a = history.Row{Type: "observe", Request: a.Request, Attempt: a.Attempt, Result: "timeout"}
		}
		c.reply = a
	}
	if change {
		a := &calls[r.IntN(n)].reply
		switch a.Result {
		case "free":
			a.Result, a.Owner = "owned", "b0"
		case "owned":
			a.Result, a.Owner = "free", ""
		case "confirmed":
			a.Result, a.Owner, a.Receipt = "occupied", "", ""
		case "occupied":
			for _, c := range calls {
				if c.row.Attempt == a.Attempt {
					a.Result, a.Owner, a.Receipt = "confirmed", c.row.Buyer, "t-"+a.Request
				}
			}
		}
	}
	type stamp struct {
		tick int
		row  history.Row
	}
	var rows []stamp
	for _, c := range calls {
		rows = append(rows, stamp{2 * c.start, c.row}, stamp{2*c.end + 1, c.reply})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].tick < rows[j].tick })
	f := history.File{Envelope: history.Envelope{Type: "envelope", Schema: history.Schema, Experiment: "random", Contract: history.OneShot("seat"),
		Provenance: history.Provenance{Kind: "synthetic", Source: "scripts/versus"}, Ordering: history.Ordering{Source: history.OrderRecorder}, Window: history.Window{Complete: true, ClosedWorld: true}}, Ended: true, EndCount: len(rows)}
	for i, x := range rows {
		x.row.Ord, x.row.ID = int64(i+1), fmt.Sprintf("o%d", i+1)
		f.Rows = append(f.Rows, x.row)
	}
	var b strings.Builder
	check(history.Encode(&b, &f))
	return b.String()
}

func checkers(t tools, s *setup) []verdict {
	all := samples()
	begin := time.Now()
	start(t.porcupine).end()
	s.Cold["start porcupine"] = time.Since(begin).Milliseconds()
	theirs, oracle := start(t.porcupine), start(t.python, "-I", "compare/oracle.py")
	var out []verdict
	for _, x := range all {
		v := verdict{Set: x.set, ID: x.id}
		var r history.Report
		n, at := int64(0), time.Now()
		for n == 0 || time.Since(at) < 3*time.Millisecond {
			r = history.AuditBytes([]byte(x.text))
			n++
		}
		v.Nanos = time.Since(at).Nanoseconds() / n
		v.AckFork, v.Contract, v.Attempts = r.Status, string(r.Contract), len(r.Attempts)
		if len(r.Gaps) > 0 && strings.HasPrefix(r.Gaps[0].Text, "The search budget") {
			v.AckFork = undecided
		}
		for _, f := range r.Findings {
			if f.Breaks {
				v.Rule = f.Rule
				break
			}
		}
		// The other two judge complete recordings with a trusted order only.
		f, err := history.Parse(strings.NewReader(x.text))
		switch {
		case err != nil:
			v.Excluded = "not a valid history"
		case f.Envelope.Ordering.Source != history.OrderRecorder:
			v.Excluded = "no total order"
		case !f.Envelope.Window.Complete || !f.Envelope.Window.ClosedWorld || !f.Ended || f.EndCount != len(f.Rows) || len(r.Gaps) > 0 && v.AckFork != undecided:
			v.Excluded = "records missing"
		default:
			ask := map[string]string{"id": x.id, "history": x.text}
			theirs.say(ask)
			oracle.say(ask)
			var a, b struct {
				Verdict string
				Nanos   int64
			}
			theirs.hear(&a)
			oracle.hear(&b)
			v.Porcupine, v.Oracle, v.Theirs = a.Verdict, b.Verdict, a.Nanos
		}
		out = append(out, v)
	}
	theirs.end()
	oracle.end()
	return out
}

// reducers

const limit = 400

func reducers(t tools, corpus string, s *setup) []reduced {
	cases, sum, err := bench.LoadCorpus(corpus)
	check(err)
	s.Tools["corpus"] = sum
	begin := time.Now()
	p := start(t.python, "-I", "compare/picire_run.py")
	var hello map[string]string
	p.hear(&hello)
	s.Cold["start picire"] = time.Since(begin).Milliseconds()
	s.Tools["picire"], s.Tools["python"] = hello["picire"], hello["python"]
	p.end()

	kinds := []string{"picire ddmin", "picire ddmin*", review.Paired, review.Hybrid}
	out := make([]reduced, len(cases)*len(kinds))
	next, wg := make(chan int), sync.WaitGroup{}
	for range max(1, runtime.NumCPU()/2) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := start(t.python, "-I", "compare/picire_run.py")
			p.hear(&struct{}{})
			defer p.end()
			for i := range next {
				f, kind := cases[i/len(kinds)], kinds[i%len(kinds)]
				if !strings.HasPrefix(kind, "picire") {
					r := bench.Shrink(f, kind, review.Limits{Calls: limit})
					r.Micros = 0 // measured on a busy machine
					out[i] = reduced{ShrinkRow: r, Stopped: !r.OneMinimal}
					continue
				}
				out[i] = outside(p, f, kind)
			}
		}()
	}
	for i := range out {
		next <- i
	}
	close(next)
	wg.Wait()
	return out
}

// outside lets picire search with the paired predicate, the same pinned actions,
// the same limit and the same way of counting.
func outside(p *talk, f bench.Failure, kind string) reduced {
	n := 0
	b, c := f.Versions(&n)
	probe, err := review.NewProbe(f.Recipe, b, c, review.Limits{Calls: limit})
	check(err)
	free := probe.Free()
	left := free
	var m struct {
		Test, Done []string
		Stopped    bool
		Asked      int
		Own        int64 `json:"own_micros"`
	}
	if len(free) > 0 {
		p.say(map[string]any{"ids": free, "star": strings.HasSuffix(kind, "*")})
		for {
			m.Test, m.Done = nil, nil
			p.hear(&m)
			if m.Test == nil {
				break
			}
			yes, ok := probe.Test(m.Test)
			p.say(map[string]bool{"interesting": yes, "spent": !ok})
		}
		left = m.Done
	}
	if n != probe.Calls() {
		log.Fatalf("%s: %d runs counted, %d happened", f.Recipe.Name, probe.Calls(), n)
	}
	r := reduced{ShrinkRow: bench.Settle(f, kind, probe.With(left)), Stopped: m.Stopped, Asked: m.Asked, Own: m.Own}
	r.Calls, r.Search, r.Claims = limit, n, true
	// One-minimal is a claim about this predicate, so it is tested, not assumed.
	r.OneMinimal = true
	again, err := review.NewProbe(f.Recipe, review.InProcess{Who: teaching.All[f.Baseline]}, review.InProcess{Who: lab.Safe{}}, review.Limits{Calls: 1 << 20})
	check(err)
	for i := range left {
		if yes, _ := again.Test(slices.Delete(slices.Clone(left), i, i+1)); yes {
			r.OneMinimal = false
		}
	}
	return r
}

// undecided is what this report calls a search that ran out of time.
const undecided = "unknown"

// tables

func report(s setup, vs []verdict, rs []reduced) {
	fmt.Printf("porcupine %s, picire %s, Python %s, %s, %s, %d logical CPUs\n\n", s.Tools["porcupine"], s.Tools["picire"], s.Tools["python"], s.Tools["go"], s.System, s.CPUs)
	fmt.Println("## Checkers\n\n| Histories | Judged by both | Excluded | Same verdict | of these with an open claim | AckFork undecided | Porcupine undecided | Oracle checked | Oracle agrees with both | AckFork, median us | Porcupine, median us |\n|---|---|---|---|---|---|---|---|---|---|---|")
	var sets []string
	for _, v := range vs {
		if !slices.Contains(sets, v.Set) {
			sets = append(sets, v.Set)
		}
	}
	ours := func(v verdict) string {
		if v.AckFork == undecided {
			return undecided
		}
		return v.Contract
	}
	mid := func(xs []int64) string {
		if len(xs) == 0 {
			return "none"
		}
		slices.Sort(xs)
		return fmt.Sprintf("%.0f", float64(xs[len(xs)/2])/1000)
	}
	var odd []string
	apart := map[string]int{}
	excluded := map[string]int{}
	for _, set := range sets {
		var judged, out, same, open, us, them, checked, agree int
		var a, b []int64
		for _, v := range vs {
			if v.Set != set {
				continue
			}
			if v.Excluded == "" && v.Porcupine == "skipped" {
				v.Excluded = "one attempt answered twice"
			}
			if v.Excluded != "" {
				out++
				excluded[v.Excluded]++
				continue
			}
			judged++
			a, b = append(a, v.Nanos), append(b, v.Theirs)
			if ours(v) == v.Porcupine {
				same++
				if v.AckFork == "inconclusive" {
					open++
				}
			} else {
				verb := "disagree"
				if v.AckFork == undecided || v.Porcupine == undecided {
					verb = "one undecided"
				}
				apart[verb]++
				odd = append(odd, verb+": "+fmt.Sprintf("%s %s: AckFork %s %s, Porcupine %s, oracle %s", v.Set, v.ID, v.AckFork, v.Rule, v.Porcupine, v.Oracle))
			}
			if v.AckFork == undecided {
				us++
			}
			if v.Porcupine == "unknown" {
				them++
			}
			if v.Oracle != "skipped" {
				checked++
				if v.Oracle == v.Porcupine && v.Oracle == ours(v) {
					agree++
				}
			}
		}
		fmt.Printf("| %s | %d | %d | %d | %d | %d | %d | %d | %d | %s | %s |\n", set, judged, out, same, open, us, them, checked, agree, mid(a), mid(b))
	}
	fmt.Println("\n| Histories | Kept the contract | Broke it | AckFork, kept, us | Porcupine, kept, us | AckFork, broke, us | Porcupine, broke, us | broke, and AckFork was faster |\n|---|---|---|---|---|---|---|---|")
	for _, set := range sets {
		t := map[string][]int64{}
		faster := 0
		for _, v := range vs {
			if v.Set == set && v.Excluded == "" && v.Porcupine != "skipped" {
				k := ours(v)
				t[k], t[k+" theirs"] = append(t[k], v.Nanos), append(t[k+" theirs"], v.Theirs)
				if k == "violated" && v.Nanos < v.Theirs {
					faster++
				}
			}
		}
		fmt.Printf("| %s | %d | %d | %s | %s | %s | %s | %d |\n", set, len(t["legal"]), len(t["violated"]), mid(t["legal"]), mid(t["legal theirs"]), mid(t["violated"]), mid(t["violated theirs"]), faster)
	}
	fmt.Printf("\nExcluded: %v\n\nNot the same verdict: %v\n\n", excluded, apart)
	for _, o := range odd[:min(len(odd), 20)] {
		fmt.Println("- " + o)
	}

	fmt.Printf("\n## Reducers, %d runs at most, corpus %.12s\n\n| Tool | Cases | Valid pairs | New harm | Ran out | One-minimal removals | Actions left | Events left | Engine runs | Proposals | Own time, ms |\n|---|---|---|---|---|---|---|---|---|---|---|\n", limit, s.Tools["corpus"])
	byCase := map[string]map[string]reduced{}
	var kinds, names []string
	for _, r := range rs {
		if !slices.Contains(kinds, r.Strategy) {
			kinds = append(kinds, r.Strategy)
		}
		if byCase[r.Case] == nil {
			byCase[r.Case] = map[string]reduced{}
			names = append(names, r.Case)
		}
		byCase[r.Case][r.Strategy] = r
	}
	for _, k := range kinds {
		var n, valid, harm, stopped, minimal, left, events, runs, asked int
		var own int64
		for _, name := range names {
			r := byCase[name][k]
			n++
			left, events, runs, asked, own = left+r.After, events+r.EventsTo, runs+r.Search, asked+r.Asked, own+r.Own
			for _, x := range []struct {
				yes bool
				n   *int
			}{{r.ValidPair, &valid}, {r.NewHarm > 0, &harm}, {r.Stopped, &stopped}, {r.OneMinimal, &minimal}} {
				if x.yes {
					*x.n++
				}
			}
		}
		extra := "not separate | not separate"
		if strings.HasPrefix(k, "picire") {
			extra = fmt.Sprintf("%d | %.1f", asked, float64(own)/1000)
		}
		fmt.Printf("| %s | %d | %d | %d | %d | %d | %d | %d | %d | %s |\n", k, n, valid, harm, stopped, minimal, left, events, runs, extra)
	}
	fmt.Println("\n| Case by case | AckFork uses fewer runs | Same | picire uses fewer runs | AckFork leaves fewer actions | Same | picire leaves fewer actions |\n|---|---|---|---|---|---|---|")
	for _, us := range []string{review.Paired, review.Hybrid} {
		for _, them := range kinds[:2] {
			var c [6]int
			for _, n := range names {
				a, b := byCase[n][us], byCase[n][them]
				c[1+sign(a.Search-b.Search)]++
				c[4+sign(a.After-b.After)]++
			}
			fmt.Printf("| %s against %s | %d | %d | %d | %d | %d | %d |\n", us, them, c[0], c[1], c[2], c[3], c[4], c[5])
		}
	}
	fmt.Printf("\nCold steps, ms: %v\n", s.Cold)
}

func sign(n int) int { return min(1, max(-1, n)) }

func save[T any](name string, rows []T) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	for _, r := range rows {
		check(e.Encode(r))
	}
	check(os.WriteFile(name, b.Bytes(), 0o644))
}

func load[T any](name string) (out []T) {
	b, err := os.ReadFile(name)
	check(err)
	for _, line := range bytes.Split(bytes.TrimSpace(b), []byte("\n")) {
		var v T
		check(json.Unmarshal(line, &v))
		out = append(out, v)
	}
	return
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
