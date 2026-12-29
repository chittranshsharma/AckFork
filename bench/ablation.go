package bench

import (
	"ackfork/history"
	"ackfork/lab"
	"ackfork/review"
	"ackfork/teaching"
)

// The labels of the two swapped-bug cases were "sign off" until an audit on 30
// December 2026. The review ignored evidence that was in its own trace, so both
// the labels and the review were corrected.

// Verdict is one method's answer to "may this change be signed off as a fix?"
type Verdict struct {
	Case     string `json:"case"`
	Baseline string `json:"baseline"`
	Current  string `json:"candidate"`
	Truth    bool   `json:"truth"` // set by hand from the construction of the case
	Final    bool   `json:"finalState"`
	Output   bool   `json:"outputDiff"`
	Checker  bool   `json:"checkerOnly"`
	Full     bool   `json:"full"`
	Decision string `json:"decision"`
	Why      string `json:"why"`
}

type corpusCase struct {
	name, scenario, base, cur string
	truth                     bool
	why                       string
}

var corpus = []corpusCase{
	{"early confirmation, corrected", "last-seat", "early", "safe", true, "The contradiction goes away and everyone is answered."},
	{"stale read, corrected", "stale-read", "stale", "safe", true, "The old leader no longer answers alone."},
	{"stress case, corrected", "needs-heal", "early", "safe", true, "Works once the network heals."},
	{"both versions double-confirm", "last-seat", "early", "early", false, "Same bug, same output."},
	{"candidate goes silent", "last-seat", "early", "silent", false, "No contradiction because nobody is answered."},
	{"candidate refuses everyone", "last-seat", "early", "refuse", false, "A free seat was refused."},
	{"candidate fixes the wrong bug", "last-seat", "early", "stale", false, "Clients see nothing wrong in this schedule. The trace shows an answer with no commit behind it."},
	{"candidate introduces the bug", "last-seat", "safe", "early", false, "A regression."},
	{"nothing was broken", "no-fault", "early", "safe", false, "A healthy run demonstrates no fix."},
	{"stale read, silent candidate", "stale-read", "stale", "silent", false, "The claim is never answered."},
	{"wrong symptom removed", "stale-read", "stale", "early", false, "Early confirmation does no harm in this schedule. The trace shows it all the same."},
	{"crash case, silent candidate", "crash-before-reply", "early", "silent", false, "The baseline is legal here and the candidate stalls."},
}

// Classify answers each case with four methods. Each asks a different question,
// so a wrong sign-off is a limit of the question, not a bug in a product.
func Classify() ([]Verdict, error) {
	var out []Verdict
	for _, c := range corpus {
		r, _ := lab.Scenario(c.scenario)
		b := review.InProcess{Who: teaching.All[c.base], Label: c.base}
		n := review.InProcess{Who: teaching.All[c.cur], Label: c.cur}
		bt, err := b.Run(r)
		if err != nil {
			return nil, err
		}
		nt, err := n.Run(r)
		if err != nil {
			return nil, err
		}
		v := Verdict{Case: c.name, Baseline: c.base, Current: c.cur, Truth: c.truth, Why: c.why}
		// Final state: the candidate's replicas agree on one owner at the end.
		v.Final = nt.Converged && nt.AgreedAt() > 0
		// Output comparison: the visible answers changed.
		v.Output = answers(bt) != answers(nt)
		// Checker only: the baseline history is illegal and the candidate's is not.
		v.Checker = history.Audit(&bt.History).Contract == history.Violated && history.Audit(&nt.History).Contract == history.Legal
		full := review.Compare(r, b, n)
		v.Decision, v.Full = full.Decision, full.Decision == review.Fixed
		out = append(out, v)
	}
	return out, nil
}

func answers(t *lab.Trace) (s string) {
	for _, r := range t.Replies() {
		s += r.Request + " " + r.Result + " " + r.Owner + "\n"
	}
	return
}
