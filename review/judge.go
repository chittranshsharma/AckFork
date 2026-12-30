package review

import (
	"fmt"
	"slices"
	"strings"

	"ackfork/history"
	"ackfork/lab"
)

// Check is one obligation and whether it was met.
type Check struct {
	Name string `json:"name"`
	OK   bool   `json:"ok"`
	Text string `json:"text"`
}

type Progress struct {
	Status  string  `json:"status"` // satisfied | failed | unknown
	Checks  []Check `json:"checks"`
	Resumed int     `json:"resumed"` // ticks from the last heal to the last required answer, 0 if not applicable

	// Stranded is set when a request missed its deadline although the service
	// answered someone who asked later. Clients can see that by themselves.
	Stranded *history.Finding `json:"stranded,omitempty"`
}

type Status struct {
	Status string   `json:"status"`
	Notes  []string `json:"notes"`
}

// Landmarks are three separate facts about a run, as event numbers. 0 is none.
type Landmarks struct {
	Unsupported   int `json:"unsupported"`   // first definitive answer sent without a commit behind it
	Contradiction int `json:"contradiction"` // first moment clients held evidence of a broken contract
	Agreed        int `json:"agreed"`        // replicas agree on one owner from here on
}

// Side is one version's result in four independent dimensions.
type Side struct {
	Build      Build          `json:"build"`
	Contract   history.Report `json:"contract"`
	Progress   Progress       `json:"progress"`
	Invariants Status         `json:"invariants"` // passed | violation | unknown
	Evidence   Status         `json:"evidence"`   // complete | partial | incompatible
	Landmarks  Landmarks      `json:"landmarks"`
	Replies    []lab.Reply    `json:"replies"`
	Events     int            `json:"events"`
	Digest     string         `json:"digest"`
}

// Judge evaluates a trace. It never reads the policy label or a stored verdict.
func Judge(b Build, t *lab.Trace) Side {
	s := Side{Build: b, Contract: history.Audit(&t.History), Events: len(t.Events), Digest: t.Digest, Replies: t.Replies()}
	s.Progress = progress(t, s.Contract)
	s.Invariants = Status{Status: "passed", Notes: []string{}}
	for _, v := range t.Violations {
		s.Invariants.Status = "violation"
		s.Invariants.Notes = append(s.Invariants.Notes, v.Invariant+": "+v.Text)
	}
	s.Evidence = Status{Status: s.Contract.Evidence, Notes: []string{}}
	for _, g := range s.Contract.Gaps {
		s.Evidence.Notes = append(s.Evidence.Notes, g.Text)
	}
	if t.Truncated {
		s.Evidence.Status = "partial"
		s.Evidence.Notes = append(s.Evidence.Notes, "The run stopped at an event limit.")
		if s.Invariants.Status == "passed" {
			s.Invariants.Status = "unknown"
		}
	}
	if len(t.Skipped) > 0 {
		s.Evidence.Status = "incompatible"
		s.Evidence.Notes = append(s.Evidence.Notes, t.Skipped...)
	}

	for _, r := range s.Replies {
		if !r.Supported {
			s.Landmarks.Unsupported = r.Seen
			break
		}
	}
	if f := s.breaking(); f != nil {
		for _, id := range f.Records {
			var seq int
			if _, err := fmt.Sscanf(id, "e%d", &seq); err == nil {
				s.Landmarks.Contradiction = max(s.Landmarks.Contradiction, seq)
			}
		}
	}
	s.Landmarks.Agreed = t.AgreedAt()
	return s
}

// Problem says why this side is not a working version, or nothing if it is one.
// The exported tests print it.
func (s *Side) Problem() string {
	switch f := s.breaking(); {
	case f != nil:
		return "contract violated [" + f.Rule + "]: " + f.Text
	case s.Evidence.Status != "complete" || s.Contract.Contract != history.Legal:
		return "no verdict: " + strings.Join(s.Evidence.Notes, "; ")
	case s.Progress.Status != "satisfied":
		if s.Progress.Stranded != nil {
			return "progress failed [" + s.Progress.Stranded.Rule + "]: " + s.Progress.Stranded.Text
		}
		return "progress failed: " + s.Progress.firstFailure()
	case len(s.Contract.Unresolved) > 0:
		return "never answered: " + strings.Join(s.Contract.Unresolved, ", ")
	case s.Invariants.Status != "passed":
		return "protocol invariant broken: " + strings.Join(s.Invariants.Notes, "; ")
	}
	return s.unsupported()
}

func (s *Side) unsupported() string {
	if s.Landmarks.Unsupported == 0 {
		return ""
	}
	return fmt.Sprintf("event %d is an answer that left with no commit behind it", s.Landmarks.Unsupported)
}

func (s *Side) breaking() *history.Finding {
	for i := range s.Contract.Findings {
		if s.Contract.Findings[i].Breaks {
			return &s.Contract.Findings[i]
		}
	}
	return nil
}

// Failure is what clients of this version can show against it: a broken promise,
// or else a request left behind.
func (s *Side) Failure() *history.Finding {
	if f := s.breaking(); f != nil {
		return f
	}
	return s.Progress.Stranded
}

// stranded looks for unanswered requests that a later request overtook. late
// says whether a request missed the deadline, by request ID. It uses only what
// clients sent and saw, and when.
func stranded(rows []history.Row, at map[string]int, deadline int, late map[string]bool) *history.Finding {
	asked := map[string]int{} // place of the first call in the recording
	var by *history.Row       // the last request answered in time
	for i := range rows {
		r := &rows[i]
		if _, ok := asked[r.Request]; !ok && r.Type == "invoke" {
			asked[r.Request] = i
		}
		if r.Type == "observe" && settles(r.Result) && at[r.ID] <= deadline && (by == nil || asked[r.Request] > asked[by.Request]) {
			by = r
		}
	}
	f := &history.Finding{Rule: Stranded, Breaks: true, Records: []string{}, Requests: []string{}}
	for _, r := range rows {
		if by == nil || !late[r.Request] || asked[r.Request] >= asked[by.Request] {
			continue
		}
		f.Records = append(f.Records, r.ID)
		if !slices.Contains(f.Requests, r.Request) {
			f.Requests = append(f.Requests, r.Request)
		}
	}
	if len(f.Requests) == 0 {
		return nil
	}
	f.Records = append(f.Records, by.ID)
	f.Text = fmt.Sprintf("%s had no answer by %d, although %s was asked later and answered.", strings.Join(f.Requests, " and "), deadline, by.Request)
	f.Assumes = "The recording covers the time up to the deadline."
	return f
}

// Stranded is the one rule about progress that a client can prove alone.
const Stranded = "stranded-request"

func settles(result string) bool {
	switch result {
	case "timeout", "retry", "queued", "pending":
		return false
	}
	return true
}

func progress(t *lab.Trace, audit history.Report) Progress {
	x := t.Recipe.Expect
	p := Progress{Status: "satisfied", Checks: []Check{}}
	if t.Truncated || audit.Error != "" {
		p.Status = "unknown"
		return p
	}
	at := make(map[string]int, len(t.Events))
	healed := 0
	for _, e := range t.Events {
		if e.Kind == "reply-received" {
			at[fmt.Sprintf("e%d", e.Seq)] = e.At
		}
		if e.Kind == "heal" {
			healed = e.At
		}
	}
	type answer struct {
		at            int
		result, owner string
	}
	first := map[string]answer{}    // first definitive answer per request
	claims := map[string][]string{} // buyers behind each request, in call order
	buyer := map[string]string{}    // by attempt
	mine := map[string]answer{}     // first definitive answer per request and buyer
	for _, r := range t.History.Rows {
		if r.Type != "observe" {
			if buyer[r.Attempt] = r.Buyer; !slices.Contains(claims[r.Request], r.Buyer) {
				claims[r.Request] = append(claims[r.Request], r.Buyer)
			}
			continue
		}
		if !settles(r.Result) {
			continue
		}
		if _, ok := first[r.Request]; !ok {
			first[r.Request] = answer{at[r.ID], r.Result, r.Owner}
		}
		if k := r.Request + "\x00" + buyer[r.Attempt]; mine[k].result == "" {
			mine[k] = answer{at[r.ID], r.Result, r.Owner}
		}
	}
	check := func(name string, ok bool, text string) {
		p.Checks = append(p.Checks, Check{name, ok, text})
		if !ok {
			p.Status = "failed"
		}
	}
	winners, last, late := []string{}, 0, map[string]bool{}
	for _, q := range x.Resolve {
		who := claims[q]
		if len(who) == 0 {
			who = []string{""} // never asked
		}
		for _, b := range who {
			name := q
			if len(who) > 1 {
				name += " from " + b
			}
			a := mine[q+"\x00"+b]
			late[q] = late[q] || a.result == "" || a.at > x.Deadline
			if a.result == "" {
				check(name+" answered", false, fmt.Sprintf("%s never got a definitive answer.", name))
				continue
			}
			last = max(last, a.at)
			check(name+" answered", a.at <= x.Deadline, fmt.Sprintf("%s: %s at %d, deadline %d.", name, a.result, a.at, x.Deadline))
			if a.result == "confirmed" {
				winners = append(winners, a.owner)
			}
		}
	}
	for _, o := range audit.Operations {
		if o.Kind == "reserve" && o.Result == "unresolved" {
			late[o.Request] = true
			check(o.ID+" settled", false, fmt.Sprintf("%s's claim %s never got a definitive answer.", o.Buyer, o.Request))
		}
	}
	if x.Confirmed > 0 {
		check("a claim succeeds", len(winners) >= x.Confirmed, fmt.Sprintf("%d confirmed, at least %d expected.", len(winners), x.Confirmed))
	}
	if x.FinalRead != "" {
		a := first[x.FinalRead]
		ok := false
		for _, w := range winners {
			ok = ok || a.result == "owned" && a.owner == w
		}
		check("final read names a winner", ok, fmt.Sprintf("Final read: %s. Confirmed: %s.", strings.TrimSpace(a.result+" "+a.owner), strings.Join(winners, ", ")))
	}
	if x.Converge {
		text := "Every running replica ended with the same state."
		if !t.Converged {
			text = "The running replicas ended with different states."
		}
		check("replicas agree", t.Converged, text)
	}
	p.Stranded = stranded(t.History.Rows, at, x.Deadline, late)
	if healed > 0 && last > healed {
		p.Resumed = last - healed
	}
	return p
}
