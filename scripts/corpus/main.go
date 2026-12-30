// Command corpus draws the version 2 reduction cases: a development set to tune
// on and an evaluation set to report. The same source writes the same bytes.
//
//	go run ./scripts/corpus -set dev -out DIR    draw a set into an empty directory
//	go run ./scripts/corpus -check bench/v2      hashes, then draws both sets again and compares
//
// Every attempt is counted, also the ones that never failed. Which cases are kept
// depends on review.Compare alone. No reducer is called here. The rules are in
// docs/v2-evaluation.md.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"sync"

	"ackfork/bench"
	"ackfork/lab"
	"ackfork/review"
	"ackfork/teaching"
)

type set struct {
	stream   uint64 // seeds of the two sets never meet
	attempts int    // per pair
	keep     int    // per pair, the first ones that qualify
}

var sets = map[string]set{"dev": {20261231, 120, 10}, "eval": {20270101, 240, 20}}

// pairs name a faulty version and the schedules drawn for it.
var pairs = []struct {
	Fault    string
	Families []string
}{
	{"early", lab.Profiles}, {"stale", lab.Profiles},
	{"forgetful", []string{"rolling-restart"}}, {"crossed", []string{"second-buyer"}}, {"stale-install", []string{"lagging-replica"}},
	{"lost-write", []string{"disk-failure"}}, {"parked", []string{"leader-change"}},
}

// draw makes one schedule: a family's own events, and unrelated trouble on top.
func draw(s set, pair, attempt int) (lab.Recipe, string) {
	rng := rand.New(rand.NewPCG(s.stream, uint64(pair)<<32|uint64(attempt)))
	in := func(lo, hi int) int { return lo + rng.IntN(hi-lo+1) }
	families := pairs[pair].Families
	family := families[attempt%len(families)]
	r := lab.Generate(family, int64(rng.Uint64()>>12))
	r.Name = fmt.Sprintf("%s %s %d", pairs[pair].Fault, family, attempt)
	n := 0
	add := func(a lab.Action) {
		n++
		a.ID = fmt.Sprintf("extra-%d", n)
		if a.Kind == "request" {
			a.Request = a.ID
		}
		r.Actions = append(r.Actions, a)
	}
	other := func(a int) int { return a%r.Nodes + 1 }
	for range in(1, 4) {
		at, node := in(100, 1700), in(1, r.Nodes)
		switch in(0, 6) {
		case 0: // a short split that ends
			g := [][]int{{node}, {}}
			for i := 1; i <= r.Nodes; i++ {
				if i != node {
					g[1] = append(g[1], i)
				}
			}
			add(lab.Action{At: at, Kind: "partition", Groups: g})
			add(lab.Action{At: at + in(50, 400), Kind: "heal"})
		case 1: // a split that changes shape before it ends
			mate := other(node)
			add(lab.Action{At: at, Kind: "partition", Groups: [][]int{{node}, {mate, 6 - node - mate}}})
			at += in(50, 300)
			add(lab.Action{At: at, Kind: "partition", Groups: [][]int{{mate}, {node, 6 - node - mate}}})
			add(lab.Action{At: at + in(50, 300), Kind: "heal"})
		case 2: // may meet a node that is already down, which is counted as a skipped input
			add(lab.Action{At: at, Kind: "crash", Node: node})
			add(lab.Action{At: at + in(40, 300), Kind: "restart", Node: node})
		case 3:
			add(lab.Action{At: at, Kind: "degrade", From: node, To: other(node), Duration: in(100, 700), Loss: in(0, 300), Dup: in(0, 200), Extra: in(0, 80)})
		case 4:
			add(lab.Action{At: at, Kind: "drop-replies", Node: node, Duration: in(20, 200)})
		case 5:
			add(lab.Action{At: at, Kind: "campaign", Node: node})
		case 6:
			add(lab.Action{At: at, Kind: "lose", From: node, To: other(node), Nth: in(1, 40)})
		}
	}
	for range in(0, 3) {
		add(lab.Action{At: in(100, 2000), Kind: "request", Node: in(1, r.Nodes), Client: "bystander", Op: "read"})
	}
	if pairs[pair].Fault == "stale" { // a screen that keeps asking one node
		at, node, pace := in(300, 900), in(1, r.Nodes), in(60, 300)
		for range in(3, 6) {
			add(lab.Action{At: at, Kind: "request", Node: node, Client: "gate-screen", Op: "read"})
			at += pace
		}
	}
	if in(0, 9) < 3 {
		add(lab.Action{At: in(200, 1500), Kind: "request", Node: in(1, r.Nodes), Client: "zoya", Op: "reserve", Buyer: "zoya"})
	}
	sort.SliceStable(r.Actions, func(i, j int) bool { return r.Actions[i].At < r.Actions[j].At })
	return r, family
}

// Count says what became of every attempt for one faulty version. The outcomes
// add up to Attempts.
type Count struct {
	Fault    string         `json:"fault"`
	Attempts int            `json:"attempts"`
	Outcomes map[string]int `json:"outcomes"`
	Rules    map[string]int `json:"rules"` // what clients could show, over all attempts that failed
	Safe     map[string]int `json:"safe"`  // the correct version on the same schedules
}

type file struct {
	Name    string `json:"name"`
	SHA256  string `json:"sha256"`
	Fault   string `json:"fault"`
	Family  string `json:"family"`
	Attempt int    `json:"attempt"`
	Rule    string `json:"rule"`
	Actions int    `json:"actions"`
}

type manifest struct {
	Schema    string            `json:"schema"`
	Set       string            `json:"set"`
	Stream    uint64            `json:"stream"`
	PerPair   int               `json:"attemptsPerFault"`
	Keep      int               `json:"keepPerFault"`
	Generator map[string]string `json:"generator"` // sha256 of the sources that decide the bytes
	Counts    []Count           `json:"counts"`
	Files     []file            `json:"files"`
}

type result struct {
	recipe  lab.Recipe
	family  string
	outcome string
	rule    string
	safe    string
}

func class(s review.Side) string {
	switch f := s.Failure(); {
	case f != nil:
		return "failing"
	case s.Evidence.Status == "incompatible":
		return "an input did not apply"
	case s.Contract.Contract != "legal":
		return "inconclusive"
	case s.Progress.Status != "satisfied":
		return "unfinished, and no client can show it"
	case s.Problem() != "":
		return "wrong inside, invisible to clients"
	}
	return "nothing went wrong"
}

func try(s set, pair, attempt int) result {
	r, family := draw(s, pair, attempt)
	out := result{recipe: r, family: family}
	if err := r.Validate(); err != nil {
		log.Fatal(err)
	}
	safe, err := lab.Run(r, lab.Safe{})
	if err != nil {
		log.Fatal(err)
	}
	out.safe = class(review.Judge(review.Build{}, safe))
	who := teaching.All[pairs[pair].Fault]
	t, err := lab.Run(r, who)
	if err != nil {
		out.outcome = "engine error"
		return out
	}
	side := review.Judge(review.Build{}, t)
	if out.outcome = class(side); out.outcome != "failing" {
		return out
	}
	out.rule = side.Failure().Rule
	if d := review.Compare(r, review.InProcess{Who: who}, review.InProcess{Who: lab.Safe{}}).Decision; d != review.Fixed {
		out.outcome = "failing, not usable: " + d
	}
	return out
}

func build(name string) (manifest, map[string][]byte) {
	s := sets[name]
	m := manifest{Schema: "ackfork.corpus/v2", Set: name, Stream: s.stream, PerPair: s.attempts, Keep: s.keep, Generator: map[string]string{}}
	for _, f := range []string{"scripts/corpus/main.go", "lab/families.go", "lab/scenarios.go", "teaching/teaching.go", "teaching/mechanisms.go"} {
		b, err := os.ReadFile(f)
		check(err)
		m.Generator[f] = sum(b)
	}
	all := make([][]result, len(pairs))
	var wg sync.WaitGroup
	slots := make(chan bool, runtime.NumCPU()/2+1)
	for p := range pairs {
		all[p] = make([]result, s.attempts)
		for a := range s.attempts {
			wg.Add(1)
			slots <- true
			go func() {
				defer wg.Done()
				all[p][a] = try(s, p, a)
				<-slots
			}()
		}
	}
	wg.Wait()
	files, seen := map[string][]byte{}, map[string]bool{}
	for p, rs := range all {
		c := Count{Fault: pairs[p].Fault, Attempts: s.attempts, Outcomes: map[string]int{}, Rules: map[string]int{}, Safe: map[string]int{}}
		kept := 0
		for a, x := range rs {
			c.Safe[x.safe]++
			if x.rule != "" {
				c.Rules[x.rule]++
			}
			if x.outcome == "failing" {
				same := x.recipe
				same.Name = ""
				k, _ := json.Marshal(same)
				switch {
				case seen[string(k)]:
					x.outcome = "failing, a duplicate"
				case kept == s.keep:
					x.outcome = "failing, over the limit"
				default:
					seen[string(k)] = true
					kept++
					x.outcome = "kept"
					b, err := json.MarshalIndent(map[string]any{"baseline": pairs[p].Fault, "family": x.family, "recipe": x.recipe}, "", " ")
					check(err)
					b = append(b, '\n')
					f := file{fmt.Sprintf("%03d.json", len(m.Files)+1), sum(b), pairs[p].Fault, x.family, a, x.rule, len(x.recipe.Actions)}
					m.Files = append(m.Files, f)
					files[f.Name] = b
				}
			}
			c.Outcomes[x.outcome]++
		}
		m.Counts = append(m.Counts, c)
	}
	b, err := json.MarshalIndent(m, "", " ")
	check(err)
	files["MANIFEST.json"] = append(b, '\n')
	return m, files
}

func main() {
	name := flag.String("set", "dev", "dev or eval")
	out := flag.String("out", "", "empty directory to write")
	again := flag.String("check", "", "directory with both frozen sets")
	flag.Parse()
	log.SetFlags(0)
	if *again != "" {
		for _, name := range []string{"dev", "eval"} {
			dir := filepath.Join(*again, name)
			cases, hash, err := bench.LoadCorpus(dir)
			check(err)
			_, files := build(name)
			for f, b := range files {
				old, err := os.ReadFile(filepath.Join(dir, f))
				check(err)
				if !bytes.Equal(bytes.ReplaceAll(old, []byte("\r\n"), []byte("\n")), b) {
					log.Fatalf("%s/%s differs from what this source draws", name, f)
				}
			}
			fmt.Printf("%s: %d cases, manifest %s, drawn again with the same bytes\n", name, len(cases), hash)
		}
		return
	}
	if _, ok := sets[*name]; !ok || *out == "" {
		flag.Usage()
		os.Exit(3)
	}
	check(os.MkdirAll(*out, 0o755))
	if have, err := os.ReadDir(*out); err != nil || len(have) > 0 {
		log.Fatalf("%s is not empty", *out)
	}
	m, files := build(*name)
	for f, b := range files {
		check(os.WriteFile(filepath.Join(*out, f), b, 0o644))
	}
	for _, c := range m.Counts {
		fmt.Printf("%-14s %d attempts\n", c.Fault, c.Attempts)
		for _, group := range []struct {
			name string
			m    map[string]int
		}{{"outcome", c.Outcomes}, {"rule", c.Rules}, {"safe", c.Safe}} {
			var ks []string
			for k := range group.m {
				ks = append(ks, k)
			}
			slices.Sort(ks)
			for _, k := range ks {
				fmt.Printf("   %-8s %5d  %s\n", group.name, group.m[k], k)
			}
		}
	}
	fmt.Printf("%d cases\n", len(m.Files))
}

func sum(b []byte) string {
	h := sha256.Sum256(bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")))
	return hex.EncodeToString(h[:])
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
