package bench

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"ackfork/history"
	"ackfork/lab"
	"ackfork/review"
	"ackfork/teaching"
)

// Failure is one case for the reduction experiment.
type Failure struct {
	Set      string     `json:"set"`
	Family   string     `json:"family"`
	Baseline string     `json:"baseline"` // the faulty policy
	Recipe   lab.Recipe `json:"recipe"`
}

// Supply says how many usable failures a family had to offer.
type Supply struct {
	Family    string `json:"family"`
	Baseline  string `json:"baseline"`
	Seeds     int    `json:"seeds"`
	Violating int    `json:"violating"`
	Usable    int    `json:"usable"` // the safe policy is a verified fix
	Taken     int    `json:"taken"`
}

// KeepSeed is the strategy of not reducing at all.
const KeepSeed = "keep-seed"

// Strategies in the order they are reported.
var Strategies = []string{KeepSeed, review.BaselineOnly, review.RecoveryAware, review.Paired}

// ShrinkRow is one strategy on one case. Search runs count against the limit.
// Verify runs happen afterwards, the same for every strategy.
type ShrinkRow struct {
	Set        string `json:"set"`
	Family     string `json:"family"`
	Case       string `json:"case"`
	Baseline   string `json:"baseline"`
	Strategy   string `json:"strategy"`
	Calls      int    `json:"callLimit"`
	WallMillis int64  `json:"wallLimitMillis"`
	Before     int    `json:"actionsBefore"`
	After      int    `json:"actionsAfter"`
	Search     int    `json:"searchRuns"`
	Verify     int    `json:"verifyRuns"`
	SameRule   bool   `json:"sameRule"`
	SameHarm   bool   `json:"sameCustomers"` // the same clients were told the same wrong things
	NewHarm    int    `json:"newHarm"`       // harm to clients that the original did not show
	ValidPair  bool   `json:"validPair"`     // and the candidate is still a verified fix
	OneMinimal bool   `json:"oneMinimal"`
	Decision   string `json:"decision"`
	Micros     int64  `json:"searchMicros"`
	Error      string `json:"error,omitempty"`
}

type counter struct {
	review.Runner
	n *int
}

func (c counter) Run(r lab.Recipe) (*lab.Trace, error) { *c.n++; return c.Runner.Run(r) }

func pair(baseline string, n *int) (review.Runner, review.Runner) {
	return counter{review.InProcess{Who: teaching.All[baseline]}, n}, counter{review.InProcess{Who: lab.Safe{}}, n}
}

// Failures collects up to perFamily usable cases from every generated family
// and every fault, in seed order.
func Failures(set string, from int64, seeds, perFamily int) ([]Failure, []Supply) {
	var out []Failure
	var supply []Supply
	for _, baseline := range []string{"early", "stale"} {
		for _, family := range lab.Profiles {
			s := Supply{Family: family, Baseline: baseline, Seeds: seeds}
			for seed := from; seed < from+int64(seeds); seed++ {
				n := 0
				b, c := pair(baseline, &n)
				r := lab.Generate(family, seed)
				t, err := b.Run(r)
				if err != nil || history.Audit(&t.History).Contract != history.Violated {
					continue
				}
				s.Violating++
				if review.Compare(r, b, c).Decision != review.Fixed {
					continue
				}
				if s.Usable++; s.Taken < perFamily {
					s.Taken++
					out = append(out, Failure{set, family, baseline, r})
				}
			}
			supply = append(supply, s)
		}
	}
	return out, supply
}

// Shrink runs one strategy on one failure and judges the result independently.
func Shrink(f Failure, strategy string, l review.Limits) ShrinkRow {
	row := ShrinkRow{Set: f.Set, Family: f.Family, Case: f.Recipe.Name, Baseline: f.Baseline, Strategy: strategy, Calls: l.Calls, WallMillis: l.Wall.Milliseconds(),
		Before: len(f.Recipe.Actions), After: len(f.Recipe.Actions)}
	small := f.Recipe
	if strategy != KeepSeed {
		b, c := pair(f.Baseline, &row.Search)
		start := time.Now()
		d := review.Reduce(f.Recipe, b, c, strategy, l)
		row.Micros = time.Since(start).Microseconds()
		if d.Error != "" {
			row.Error = d.Error
			return row
		}
		if d.Calls != row.Search {
			row.Error = fmt.Sprintf("reducer reported %d runs, %d happened", d.Calls, row.Search)
			return row
		}
		small, row.OneMinimal, row.After = d.Reduced, d.OneMinimal, len(d.Reduced.Actions)
	}
	b, c := pair(f.Baseline, &row.Verify)
	before, err := b.Run(f.Recipe)
	if err != nil {
		row.Error = err.Error()
		return row
	}
	v := review.Compare(small, b, c)
	row.Decision = v.Decision
	if v.Traces[0] == nil {
		row.Error = strings.Join(v.Reasons, " ")
		return row
	}
	row.SameRule = broke(before) != "" && broke(before) == broke(v.Traces[0])
	row.SameHarm = sameHarm(before.History, v.Traces[0].History)
	for _, h := range harms(v.Traces[0].History) {
		if !slices.ContainsFunc(harms(before.History), func(x harm) bool { return x.what == h.what }) {
			row.NewHarm++
		}
	}
	row.ValidPair = row.SameHarm && v.Decision == review.Fixed
	return row
}

func broke(t *lab.Trace) string {
	for _, f := range history.Audit(&t.History).Findings {
		if f.Breaks {
			return f.Rule
		}
	}
	return ""
}

// harm is one thing clients can hold against the service, read straight from
// their records. It does not use the auditor's findings.
type harm struct {
	what     string // names the clients, their requests and what they were told
	requests []string
}

func harms(h history.File) (out []harm) {
	call := map[string]history.Row{}
	var receipts []history.Row
	var owned []history.Row // answers that say the seat was taken
	answer := map[string]history.Row{}
	for _, r := range h.Rows {
		if r.Type == "invoke" {
			call[r.Attempt] = r
			continue
		}
		c := call[r.Attempt]
		if r.Result == "confirmed" {
			known := false
			for _, x := range receipts {
				if x.Request == r.Request && x.Owner == r.Owner && x.Receipt == r.Receipt {
					known = true
				} else if x.Owner != r.Owner || x.Request != r.Request {
					pair := []string{x.Owner + "/" + x.Request + "/" + x.Receipt, r.Owner + "/" + r.Request + "/" + r.Receipt}
					slices.Sort(pair)
					out = append(out, harm{"two receipts: " + strings.Join(pair, " and "), []string{x.Request, r.Request}})
				}
			}
			if !known {
				receipts = append(receipts, r)
			}
		}
		if r.Result == "free" {
			for _, x := range owned {
				if x.Ord < c.Ord {
					out = append(out, harm{"read free after it was taken: " + c.Client + "/" + c.Request, []string{r.Request}})
					break
				}
			}
		}
		if r.Result == "confirmed" || r.Result == "occupied" || r.Result == "conflict" {
			k := c.Buyer + "/" + r.Request
			if x, ok := answer[k]; ok && (x.Result != r.Result || x.Receipt != r.Receipt) {
				out = append(out, harm{"changed answer: " + k, []string{r.Request}})
			}
			answer[k] = r
		}
		if r.Result == "confirmed" || r.Result == "occupied" || r.Result == "owned" {
			owned = append(owned, r)
		}
	}
	return
}

// sameHarm reports whether the harm behind the auditor's first finding on the
// original is still there, for the same clients.
func sameHarm(before, after history.File) bool {
	var named []string
	for _, f := range history.Audit(&before).Findings {
		if f.Breaks {
			named = f.Requests
			break
		}
	}
	for _, h := range harms(before) {
		if slices.ContainsFunc(h.requests, func(q string) bool { return !slices.Contains(named, q) }) {
			continue
		}
		return slices.ContainsFunc(harms(after), func(x harm) bool { return x.what == h.what })
	}
	return false
}

// ShrinkTotal summarizes one strategy over a group of cases.
type ShrinkTotal struct {
	Group      string  `json:"group"`
	Strategy   string  `json:"strategy"`
	Limit      string  `json:"limit"`
	Cases      int     `json:"cases"`
	Errors     int     `json:"errors"`
	SameRule   int     `json:"sameRule"`
	SameHarm   int     `json:"sameCustomers"`
	NewHarm    int     `json:"casesWithNewHarm"`
	ValidPair  int     `json:"validPairs"`
	OneMinimal int     `json:"oneMinimal"`
	Before     int     `json:"actionsBefore"` // sums, so nothing is hidden in a median
	After      int     `json:"actionsAfter"`
	Search     int     `json:"searchRuns"`
	Verify     int     `json:"verifyRuns"`
	MedianRuns int     `json:"medianSearchRuns"`
	MedianSize int     `json:"medianActionsAfter"`
	Millis     float64 `json:"searchMillis"`
}

// Summarize groups rows in the order groups first appear.
func Summarize(rows []ShrinkRow, group func(ShrinkRow) string) []ShrinkTotal {
	at := map[string]int{}
	var out []ShrinkTotal
	var runs, sizes [][]int
	for _, r := range rows {
		limit := fmt.Sprintf("%d runs", r.Calls)
		if r.WallMillis > 0 {
			limit = fmt.Sprintf("%d ms", r.WallMillis)
		}
		k := group(r) + "\x00" + r.Strategy + "\x00" + limit
		i, ok := at[k]
		if !ok {
			i = len(out)
			at[k] = i
			out = append(out, ShrinkTotal{Group: group(r), Strategy: r.Strategy, Limit: limit})
			runs, sizes = append(runs, nil), append(sizes, nil)
		}
		t := &out[i]
		t.Cases++
		for _, x := range []struct {
			yes bool
			n   *int
		}{{r.Error != "", &t.Errors}, {r.SameRule, &t.SameRule}, {r.SameHarm, &t.SameHarm}, {r.NewHarm > 0, &t.NewHarm}, {r.ValidPair, &t.ValidPair}, {r.OneMinimal, &t.OneMinimal}} {
			if x.yes {
				*x.n++
			}
		}
		t.Before, t.After, t.Search, t.Verify = t.Before+r.Before, t.After+r.After, t.Search+r.Search, t.Verify+r.Verify
		t.Millis += float64(r.Micros) / 1000
		runs[i], sizes[i] = append(runs[i], r.Search), append(sizes[i], r.After)
	}
	for i := range out {
		slices.Sort(runs[i])
		slices.Sort(sizes[i])
		out[i].MedianRuns, out[i].MedianSize = runs[i][len(runs[i])/2], sizes[i][len(sizes[i])/2]
	}
	return out
}

// ShrinkAll runs every strategy under every limit.
func ShrinkAll(cases []Failure, limits []review.Limits) []ShrinkRow {
	var out []ShrinkRow
	for _, l := range limits {
		for _, s := range Strategies {
			for _, f := range cases {
				out = append(out, Shrink(f, s, l))
			}
		}
	}
	return out
}
