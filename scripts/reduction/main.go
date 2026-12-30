// Command reduction runs the experiment described in docs/v2-evaluation.md.
//
//	go run ./scripts/reduction -out FILE bench/v2/eval     run it, one line per case, strategy and limit
//	go run ./scripts/reduction -from FILE                  print the tables again from the raw lines
//
// Counts do not depend on the machine, so those runs share the processor. Times
// do, so with -repeat the 400-run cases are measured again, one at a time and in
// an order that changes with every repetition.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"runtime"
	"slices"
	"sync"

	"ackfork/bench"
	"ackfork/review"
)

type line struct {
	Corpus string           `json:"corpus,omitempty"` // manifest hash
	Row    *bench.ShrinkRow `json:"row,omitempty"`
	Times  []int64          `json:"micros,omitempty"` // repetitions, 400 runs only
	Go     string           `json:"go,omitempty"`
	OS     string           `json:"os,omitempty"`
	CPUs   int              `json:"cpus,omitempty"`
}

var limits = []int{40, 100, 400}

func main() {
	log.SetFlags(0)
	out := flag.String("out", "", "raw lines to write")
	from := flag.String("from", "", "raw lines to read")
	repeat := flag.Int("repeat", 3, "timed repetitions")
	flag.Parse()
	var lines []line
	switch {
	case *from != "":
		f, err := os.Open(*from)
		check(err)
		sc := bufio.NewScanner(f)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			var l line
			check(json.Unmarshal(sc.Bytes(), &l))
			lines = append(lines, l)
		}
		check(sc.Err())
	case *out != "" && flag.NArg() == 1:
		lines = run(flag.Arg(0), *repeat)
		f, err := os.Create(*out)
		check(err)
		e := json.NewEncoder(f)
		for _, l := range lines {
			check(e.Encode(l))
		}
		check(f.Close())
	default:
		flag.Usage()
		os.Exit(3)
	}
	report(lines)
}

func run(dir string, repeat int) []line {
	cases, sum, err := bench.LoadCorpus(dir)
	check(err)
	lines := []line{{Corpus: sum, Go: runtime.Version(), OS: runtime.GOOS + "/" + runtime.GOARCH, CPUs: runtime.NumCPU()}}
	type job struct {
		c        bench.Failure
		strategy string
		at       int
	}
	var timed []job
	for _, n := range limits {
		for _, s := range bench.Strategies {
			for _, c := range cases {
				if n == 400 && s != bench.KeepSeed {
					timed = append(timed, job{c, s, len(lines)})
				}
				lines = append(lines, line{Row: &bench.ShrinkRow{Strategy: s, Calls: n}})
			}
		}
	}
	var wg sync.WaitGroup
	slots := make(chan bool, max(1, runtime.NumCPU()/2))
	for i := range lines[1:] {
		wg.Add(1)
		slots <- true
		go func() {
			defer wg.Done()
			l := &lines[i+1]
			r := bench.Shrink(cases[i%len(cases)], l.Row.Strategy, review.Limits{Calls: l.Row.Calls})
			r.Micros = 0 // taken on a busy machine
			l.Row = &r
			<-slots
		}()
	}
	wg.Wait()
	for round := range repeat {
		order := rand.New(rand.NewPCG(1, uint64(round))).Perm(len(timed))
		for _, i := range order {
			j := timed[i]
			r := bench.Shrink(j.c, j.strategy, review.Limits{Calls: 400})
			if r.Search != lines[j.at].Row.Search || r.After != lines[j.at].Row.After {
				log.Fatalf("%s %s: a repetition gave another result", r.Case, r.Strategy)
			}
			lines[j.at].Times = append(lines[j.at].Times, r.Micros)
		}
	}
	return lines
}

func median[T int | int64 | float64](xs []T) T {
	xs = slices.Clone(xs)
	slices.Sort(xs)
	return xs[len(xs)/2]
}

type total struct {
	cases, valid, false_, harm, errors, minimal, before, after, eventsBefore, eventsAfter, search, verify int
	sizes                                                                                                 []int
	micros                                                                                                int64
}

func sum(lines []line, pick func(line) bool) (t total) {
	for _, l := range lines {
		r := l.Row
		if r == nil || !pick(l) {
			continue
		}
		t.cases++
		one := func(yes bool, n *int) {
			if yes {
				*n++
			}
		}
		one(r.ValidPair, &t.valid)
		one(r.Claims && !r.ValidPair, &t.false_)
		one(r.NewHarm > 0, &t.harm)
		one(r.Error != "", &t.errors)
		one(r.OneMinimal, &t.minimal)
		t.before, t.after, t.search, t.verify = t.before+r.Before, t.after+r.After, t.search+r.Search, t.verify+r.Verify
		t.eventsBefore, t.eventsAfter = t.eventsBefore+r.EventsFrom, t.eventsAfter+r.EventsTo
		t.sizes = append(t.sizes, r.After)
		if len(l.Times) > 0 {
			t.micros += median(l.Times)
		}
	}
	return
}

const head = "| Limit | Strategy | Valid pairs | False fix claims | New harm | Errors | One-minimal | Actions | Median | Events | Runs | With the outside check | Time, ms |\n|---|---|---|---|---|---|---|---|---|---|---|---|---|"

func (t total) row(limit int, name string) string {
	ms := "not timed"
	if t.micros > 0 {
		ms = fmt.Sprintf("%.0f", float64(t.micros)/1000)
	}
	return fmt.Sprintf("| %d | %s | %d/%d | %d | %d | %d | %d | %d to %d | %d | %d to %d | %d | %d | %s |", limit, name, t.valid, t.cases, t.false_, t.harm, t.errors, t.minimal, t.before, t.after, median(t.sizes), t.eventsBefore, t.eventsAfter, t.search, t.search+t.verify, ms)
}

func report(lines []line) {
	h := lines[0]
	fmt.Printf("Corpus manifest %s, %s, %s, %d logical CPUs\n\n%s\n", h.Corpus, h.Go, h.OS, h.CPUs, head)
	at := func(n int, s string) func(line) bool {
		return func(l line) bool { return l.Row.Calls == n && l.Row.Strategy == s }
	}
	for _, n := range limits {
		for _, s := range bench.Strategies {
			fmt.Println(sum(lines, at(n, s)).row(n, s))
		}
	}
	var faults []string
	for _, l := range lines {
		if l.Row != nil && !slices.Contains(faults, l.Row.Baseline) {
			faults = append(faults, l.Row.Baseline)
		}
	}
	fmt.Printf("\nBy fault, 400 runs\n\n| Fault | Strategy | Valid pairs | New harm | Actions | Runs |\n|---|---|---|---|---|---|\n")
	for _, f := range faults {
		for _, s := range bench.Strategies[1:] {
			t := sum(lines, func(l line) bool { return at(400, s)(l) && l.Row.Baseline == f })
			fmt.Printf("| %s | %s | %d/%d | %d | %d to %d | %d |\n", f, s, t.valid, t.cases, t.harm, t.before, t.after, t.search)
		}
	}
	byCase := map[string]map[string]line{}
	var names []string
	for _, l := range lines {
		if l.Row != nil && l.Row.Calls == 400 {
			if byCase[l.Row.Case] == nil {
				byCase[l.Row.Case] = map[string]line{}
				names = append(names, l.Row.Case)
			}
			byCase[l.Row.Case][l.Row.Strategy] = l
		}
	}
	fmt.Printf("\nHybrid against each other strategy, case by case, 400 runs\n\n| Against | Fewer runs | Same | More | Median difference in runs | Fewer actions | More actions | Median difference in time, ms |\n|---|---|---|---|---|---|---|---|\n")
	for _, s := range []string{review.Paired, review.RecoveryAware, review.BaselineOnly} {
		var fewer, same, more, small, large int
		var runs []int
		var ms []float64
		for _, n := range names {
			h, o := byCase[n][review.Hybrid], byCase[n][s]
			switch d := h.Row.Search - o.Row.Search; {
			case d < 0:
				fewer++
			case d == 0:
				same++
			default:
				more++
			}
			runs = append(runs, h.Row.Search-o.Row.Search)
			if h.Row.After < o.Row.After {
				small++
			} else if h.Row.After > o.Row.After {
				large++
			}
			if len(h.Times) > 0 && len(o.Times) > 0 {
				ms = append(ms, float64(median(h.Times)-median(o.Times))/1000)
			}
		}
		diff := "not timed"
		if len(ms) > 0 {
			diff = fmt.Sprintf("%.1f", median(ms))
		}
		fmt.Printf("| %s | %d | %d | %d | %+d | %d | %d | %s |\n", s, fewer, same, more, median(runs), small, large, diff)
	}
	fmt.Printf("\nCases that did not stay a valid pair, 400 runs\n\n")
	for _, l := range lines {
		if r := l.Row; r != nil && r.Calls == 400 && !r.ValidPair {
			fmt.Printf("- %s, %s: %s, same harm %v %s\n", r.Strategy, r.Case, r.Decision, r.SameHarm, r.Error)
		}
	}
	h4, p4 := sum(lines, at(400, review.Hybrid)), sum(lines, at(400, review.Paired))
	pass := func(ok bool) string { return map[bool]string{true: "holds", false: "FAILS"}[ok] }
	fmt.Printf("\nPromotion rule, fixed beforehand, 400 runs\n\n")
	fmt.Printf("1. false fix claims %d: %s\n", h4.false_, pass(h4.false_ == 0))
	fmt.Printf("2. valid pairs %d against %d: %s\n", h4.valid, p4.valid, pass(h4.valid >= p4.valid))
	fmt.Printf("3. runs %d against %d, %.1f%% fewer: %s\n", h4.search, p4.search, 100*(1-float64(h4.search)/float64(p4.search)), pass(5*h4.search <= 4*p4.search))
	fmt.Printf("4. median actions %d against %d: %s\n", median(h4.sizes), median(p4.sizes), pass(10*median(h4.sizes) <= 11*median(p4.sizes)))
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
