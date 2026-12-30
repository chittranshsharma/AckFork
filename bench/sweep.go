// Package bench measures the lab: seed sweeps, bounded exploration and
// ablations. It reports what ran and never drops an unresolved run.
package bench

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"sync"
	"time"

	"ackfork/history"
	"ackfork/lab"
	"ackfork/review"
	"ackfork/teaching"
)

// Row is one finished schedule.
type Row struct {
	Profile    string `json:"profile"`
	Seed       int64  `json:"seed"`
	Policy     string `json:"policy"`
	Status     string `json:"status"` // audit status, or engine-error
	Rule       string `json:"rule,omitempty"`
	Progress   string `json:"progress"`
	Invariants string `json:"invariants"`
	Skipped    int    `json:"skipped"`
	Operations int    `json:"operations"`
	Events     int    `json:"events"`
	Micros     int64  `json:"micros"`
	Error      string `json:"error,omitempty"`
}

func (r Row) key() string { return fmt.Sprintf("%s/%d/%s", r.Profile, r.Seed, r.Policy) }

// Total aggregates one profile and policy. Legal + Violations + Inconclusive +
// Errors equals Attempted.
type Total struct {
	Profile      string         `json:"profile"`
	Policy       string         `json:"policy"`
	Attempted    int            `json:"attempted"`
	Legal        int            `json:"legal"`
	Violations   int            `json:"violations"`
	Inconclusive int            `json:"inconclusive"`
	Errors       int            `json:"errors"`
	NoProgress   int            `json:"noProgress"`
	Invariants   int            `json:"invariantViolations"`
	Skipped      int            `json:"runsWithSkippedInputs"`
	Rules        map[string]int `json:"rules"`
	Operations   int            `json:"operations"`
	Events       int            `json:"events"`
	EngineMillis int64          `json:"engineMillis"`
}

type Summary struct {
	From       int64    `json:"from"`
	Seeds      int      `json:"seeds"`
	Policies   []string `json:"policies"`
	Totals     []Total  `json:"totals"`
	WallMillis int64    `json:"wallMillis"` // this invocation only
	Ran        int      `json:"ran"`        // schedules executed by this invocation
	Resumed    int      `json:"resumed"`    // rows read back from an earlier one
	Go         string   `json:"go"`
	CPUs       int      `json:"cpus"`
}

// Sweep runs the named profiles for a range of seeds and appends one line per
// finished run, so a stopped sweep continues where it left off.
func Sweep(path string, from int64, seeds int, policies, profiles []string) (*Summary, error) {
	start := time.Now()
	done := map[string]Row{}
	good := int64(0)
	if b, err := os.Open(path); err == nil {
		sc := bufio.NewScanner(b)
		for sc.Scan() {
			var r Row
			if json.Unmarshal(sc.Bytes(), &r) != nil {
				break // a half-written last line from an interrupted sweep
			}
			good += int64(len(sc.Bytes())) + 1
			done[r.key()] = r
		}
		b.Close()
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := f.Truncate(good); err != nil {
		return nil, err
	}
	if _, err := f.Seek(good, 0); err != nil {
		return nil, err
	}

	s := &Summary{From: from, Seeds: seeds, Policies: policies, Go: runtime.Version(), CPUs: runtime.NumCPU()}
	var want, todo []Row
	jobs := make(chan Row)
	results := make(chan Row)
	for _, policy := range policies {
		if teaching.All[policy] == nil {
			return nil, fmt.Errorf("unknown policy %q", policy)
		}
		for _, p := range profiles {
			for seed := from; seed < from+int64(seeds); seed++ {
				w := Row{Profile: p, Seed: seed, Policy: policy}
				want = append(want, w)
				if _, ok := done[w.key()]; !ok {
					todo = append(todo, w)
				}
			}
		}
	}
	var wg sync.WaitGroup
	for range runtime.NumCPU() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				results <- one(j)
			}
		}()
	}
	go func() {
		for _, w := range todo {
			jobs <- w
		}
		close(jobs)
		wg.Wait()
		close(results)
	}()
	var failed error
	for r := range results {
		b, _ := json.Marshal(r)
		if _, err := f.Write(append(b, '\n')); err != nil && failed == nil {
			failed = err
		}
		done[r.key()] = r
		s.Ran++
	}
	if failed != nil {
		return nil, failed
	}
	s.Resumed = len(want) - s.Ran
	s.Totals = totals(want, done)
	s.WallMillis = time.Since(start).Milliseconds()
	return s, nil
}

func one(r Row) Row {
	start := time.Now()
	t, err := lab.Run(lab.Generate(r.Profile, r.Seed), teaching.All[r.Policy])
	r.Micros = time.Since(start).Microseconds()
	if err != nil {
		r.Status, r.Error = "engine-error", err.Error()
		return r
	}
	s := review.Judge(review.Build{}, t)
	r.Status, r.Progress, r.Invariants, r.Skipped = s.Contract.Status, s.Progress.Status, s.Invariants.Status, len(t.Skipped)
	r.Operations, r.Events = len(s.Contract.Operations), len(t.Events)
	for _, f := range s.Contract.Findings {
		if f.Breaks {
			r.Rule = f.Rule
			break
		}
	}
	if r.Rule == "" && s.Progress.Stranded != nil {
		r.Rule = s.Progress.Stranded.Rule
	}
	return r
}

func totals(want []Row, done map[string]Row) []Total {
	by := map[string]*Total{}
	var order []string
	for _, w := range want {
		k := w.Policy + "/" + w.Profile
		t := by[k]
		if t == nil {
			t = &Total{Profile: w.Profile, Policy: w.Policy, Rules: map[string]int{}}
			by[k] = t
			order = append(order, k)
		}
		r := done[w.key()]
		t.Attempted++
		switch r.Status {
		case "legal":
			t.Legal++
		case "violation":
			t.Violations++
			t.Rules[r.Rule]++
		case "inconclusive":
			t.Inconclusive++
		default:
			t.Errors++
		}
		if r.Progress != "satisfied" {
			t.NoProgress++
			if r.Status != "violation" && r.Rule != "" {
				t.Rules[r.Rule]++
			}
		}
		if r.Invariants == "violation" {
			t.Invariants++
		}
		if r.Skipped > 0 {
			t.Skipped++
		}
		t.Operations += r.Operations
		t.Events += r.Events
		t.EngineMillis += r.Micros
	}
	var out []Total
	for _, k := range order {
		by[k].EngineMillis /= 1000
		out = append(out, *by[k])
	}
	return out
}

// Exploration is an exhaustive walk over losing any subset of a few messages.
type Exploration struct {
	Scenario   string         `json:"scenario"`
	Policy     string         `json:"policy"`
	From       int            `json:"from"`  // first tick considered
	Depth      int            `json:"depth"` // messages that may each be lost
	Runs       int            `json:"runs"`
	Distinct   int            `json:"distinct"` // different traces reached
	Status     map[string]int `json:"status"`
	Invariants int            `json:"invariantViolations"`
	Example    *lab.Recipe    `json:"example,omitempty"` // first violating schedule, replayable
	Limits     string         `json:"limits"`
}

// Explore tries all 2^depth choices of losing the first depth node messages sent
// from a tick on.
func Explore(name, policy string, from, depth int) (*Exploration, error) {
	r, ok := lab.Scenario(name)
	who := teaching.All[policy]
	if !ok || who == nil || depth < 1 || depth > 16 {
		return nil, fmt.Errorf("need a known scenario, a known policy and a depth from 1 to 16")
	}
	x := &Exploration{Scenario: name, Policy: policy, From: from, Depth: depth, Status: map[string]int{},
		Limits: "One seed, one timing. Only message loss varies, only for the first messages after the start tick. Delays, crashes and later losses are not explored. This is not a proof."}
	seen := map[string]bool{}
	for mask := uint64(0); mask < 1<<depth; mask++ {
		t, err := lab.RunWith(r, who, lab.Options{DropFrom: from, DropSends: mask})
		if err != nil {
			return nil, err
		}
		x.Runs++
		seen[t.Digest] = true
		a := history.Audit(&t.History)
		x.Status[a.Status]++
		if len(t.Violations) > 0 {
			x.Invariants++
		}
		if (a.Status == "violation" || len(t.Violations) > 0) && x.Example == nil {
			e := r
			e.Name, e.Note = name+" explored", "Found by bounded exploration of lost messages."
			e.Actions = nil
			for _, ev := range t.Events {
				if ev.Kind == "drop" && ev.Note == "lost by the network" {
					var f, to, nth int
					if _, err := fmt.Sscanf(ev.Msg.ID, "%d>%d#%d", &f, &to, &nth); err == nil {
						e.Actions = append(e.Actions, lab.Action{ID: fmt.Sprintf("lose-%d", ev.Seq), At: 0, Kind: "lose", From: f, To: to, Nth: nth})
					}
				}
			}
			e.Actions = append(e.Actions, r.Actions...)
			x.Example = &e
		}
	}
	x.Distinct = len(seen)
	return x, nil
}
