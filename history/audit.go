package history

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// enumerateLimit keeps the exhaustive cross-check cheap. Porcupine covers the rest.
const (
	enumerateLimit = 9
	budget         = 400_000
)

// AuditBytes parses and audits. Rejected input becomes a report, not a verdict.
func AuditBytes(b []byte) Report {
	f, err := Parse(bytes.NewReader(b))
	if err != nil {
		return rejected(err)
	}
	return Audit(f)
}

func rejected(err error) Report {
	r := newReport()
	r.Status, r.Evidence, r.Error = "tool-error", "invalid", err.Error()
	var ie *InputError
	if errors.As(err, &ie) {
		r.Status, r.Evidence = ie.Code, ie.Code
	}
	return r
}

func newReport() Report {
	return Report{Schema: ReportSchema, Contract: Inconclusive, Completion: "unresolved",
		Findings: []Finding{}, Gaps: []Gap{}, Unresolved: []string{}, Attempts: []Attempt{}, Operations: []Operation{}}
}

// claim collects every reply to one logical operation.
type claim struct {
	op    Operation
	key   string // who and what, never a name made up for the report
	calls []Row
	ends  []Row // terminal replies, in recorded order
	loose bool  // a call is missing, so nothing is known to precede this claim
}

// Audit judges a history against its contract. It reads only client records.
func Audit(f *File) Report {
	if err := f.Validate(); err != nil {
		return rejected(err)
	}
	r := newReport()
	r.Experiment, r.Resource = f.Envelope.Experiment, f.Envelope.Contract.Resource

	claims := collect(f, &r)
	recordGaps(f, &r)
	before := f.precedes()

	narrowRules(claims, before, &r)
	broken := false
	for _, x := range r.Findings {
		broken = broken || x.Breaks
	}
	r.Checker.Operations = len(claims)
	switch {
	case broken:
		r.Contract = Violated
		r.Checker.Engines = []string{"direct contradiction"}
	case len(claims) == 0:
		r.Gaps = append(r.Gaps, Gap{Text: "No operation was recorded, so nothing was tested."})
	default:
		search(f, claims, before, &r)
	}

	r.Evidence = "complete"
	if len(r.Gaps) > 0 {
		r.Evidence = "partial"
	}
	if len(claims) > 0 && len(r.Unresolved) == 0 {
		r.Completion = "resolved"
	}
	switch {
	case r.Status != "":
	case r.Contract == Violated:
		r.Status = "violation"
	case r.Contract == Legal && r.Completion == "resolved":
		r.Status = "legal"
	default:
		r.Status = "inconclusive"
	}
	return r
}

// collect builds the attempt table and groups attempts into logical operations.
// A reserve is one operation per request ID and buyer. Each read attempt stands
// alone, because a service may answer a repeated read afresh.
func collect(f *File, r *Report) []*claim {
	call, at := map[string]Row{}, map[string]int{}
	for _, row := range f.Rows {
		if row.Type == "invoke" {
			call[row.Attempt] = row
		}
	}
	var claims []*claim
	index := map[string]*claim{}
	taken := map[string]bool{}            // display names in use
	answers := map[string]int{}           // different answers so far per read attempt
	rows := append([]Row(nil), f.Rows...) // a reply may be written above its call
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Type == "invoke" && rows[j].Type != "invoke" })
	for _, row := range rows {
		c, known := call[row.Attempt]
		i, seen := at[row.Attempt]
		if !seen {
			i = len(r.Attempts)
			at[row.Attempt] = i
			r.Attempts = append(r.Attempts, Attempt{ID: row.Attempt, InvocationOrdinal: c.Ord, Client: c.Client, Request: row.Request, Op: c.Op, Buyer: c.Buyer, Invoked: c.ID, Observed: []string{}, Results: []string{}})
		}
		if row.Type == "observe" {
			r.Attempts[i].Observed = append(r.Attempts[i].Observed, row.ID)
			r.Attempts[i].Results = append(r.Attempts[i].Results, row.Result)
		}
		kind, buyer := c.Op, c.Buyer
		if !known {
			// Only a receipt says enough to stand without its call.
			if row.Result != "confirmed" {
				continue
			}
			kind, buyer = "reserve", row.Owner
		}
		key, id := "read\x00"+row.Attempt, row.Attempt
		if kind == "reserve" {
			key, id = "reserve\x00"+row.Request+"\x00"+buyer, row.Request
		}
		k := index[key]
		if k != nil && kind == "read" && terminal(row.Result) && len(k.ends) > 0 && (k.op.Result != row.Result || k.op.Owner != row.Owner) {
			// A call delivered twice may be answered twice. Each answer has to be
			// true at some moment of its own, so it is checked as its own read.
			answers[key]++
			calls := k.calls
			k = &claim{op: Operation{ID: fmt.Sprintf("%s, answer %d", id, answers[key]+1), Kind: kind, Request: row.Request, Result: "unresolved", Call: k.op.Call, Attempts: k.op.Attempts}, key: key, calls: calls}
			claims = append(claims, k)
		} else if k == nil {
			for _, more := range []string{" (" + buyer + ")", " (" + kind + ")", " (" + row.ID + ")"} {
				if taken[id] {
					id = row.Request + more
				}
			}
			for i, base := 2, id; taken[id]; i++ {
				id = fmt.Sprintf("%s #%d", base, i)
			}
			taken[id] = true
			k = &claim{op: Operation{ID: id, Kind: kind, Request: row.Request, Buyer: buyer, Result: "unresolved"}, key: key}
			index[key] = k
			claims = append(claims, k)
		}
		k.loose = k.loose || !known
		if row.Type == "invoke" {
			k.calls = append(k.calls, row)
			k.op.Attempts = append(k.op.Attempts, row.Attempt)
			if k.op.Call == 0 || row.Ord < k.op.Call {
				k.op.Call = row.Ord
			}
		} else if terminal(row.Result) {
			k.ends = append(k.ends, row)
			if k.op.Result == "unresolved" || row.Ord < k.op.Return {
				k.op.Result, k.op.Owner, k.op.Receipt, k.op.Return = row.Result, row.Owner, row.Receipt, row.Ord
			}
		}
	}
	// Reads share an outcome per request. A claim settles only itself.
	settled, listed := map[string]bool{}, map[string]bool{}
	name := func(k *claim) (key, shown string) {
		if k.op.Kind == "read" {
			return "read\x00" + k.op.Request, k.op.Request
		}
		return k.key, k.op.ID
	}
	for _, k := range claims {
		r.Operations = append(r.Operations, k.op)
		n, _ := name(k)
		settled[n] = settled[n] || len(k.ends) > 0
	}
	for _, k := range claims {
		if n, shown := name(k); !settled[n] && !listed[n] {
			listed[n] = true
			r.Unresolved = append(r.Unresolved, shown)
		}
	}
	return claims
}

func recordGaps(f *File, r *Report) {
	gap := func(text string, records ...string) { r.Gaps = append(r.Gaps, Gap{Records: records, Text: text}) }
	if !f.Envelope.Window.Complete {
		gap("The recording declares a partial window. Calls outside it are unknown.")
	}
	if !f.Envelope.Window.ClosedWorld {
		gap("Other clients may have claimed this item without being recorded.")
	}
	if !f.Ended {
		gap("The end record is missing, so the file may be cut short.")
	} else if f.EndCount != len(f.Rows) {
		gap(fmt.Sprintf("The end record counts %d records, the file has %d.", f.EndCount, len(f.Rows)))
	}
	for _, a := range r.Attempts {
		if a.Invoked == "" {
			gap("The call for attempt "+a.ID+" was not recorded.", a.Observed...)
		}
		if len(a.Observed) == 0 {
			gap("No outcome was recorded for attempt "+a.ID+", not even a timeout.", a.Invoked)
		}
	}
}

// narrowRules finds contradictions that no missing record could explain away
// under a permanent, exclusive, never-released contract.
func narrowRules(claims []*claim, before func(a, b Row) bool, r *Report) {
	more, broken := 0, false
	add := func(x Finding) {
		if len(r.Findings) < maxFindings || x.Breaks && !broken {
			broken = broken || x.Breaks
			r.Findings = append(r.Findings, x)
		} else {
			more++
		}
	}
	defer func() {
		if more > 0 {
			r.Findings = append(r.Findings, Finding{Rule: "list-cut", Records: []string{}, Requests: []string{}, Text: fmt.Sprintf("%d more findings are not listed.", more)})
		}
	}()
	var won []*claim
	firstUse := map[string]*claim{}
	for _, k := range claims {
		if k.op.Kind != "reserve" {
			continue
		}
		if prev := firstUse[k.op.Request]; prev != nil {
			add(Finding{Rule: "request-id-reuse", Records: append(ids(prev.calls), ids(k.calls)...), Requests: []string{k.op.Request},
				Text: fmt.Sprintf("Request %s was used by %s and by %s. The second use must be refused.", k.op.Request, prev.op.Buyer, k.op.Buyer)})
		} else {
			firstUse[k.op.Request] = k
		}
		var ok *Row
		owner := ""
		for i := range k.ends {
			e := &k.ends[i]
			if e.Result == "confirmed" {
				if ok == nil {
					ok = e
				}
				if e.Owner != k.op.Buyer {
					add(Finding{Rule: "receipt-wrong-buyer", Breaks: true, Records: append(ids(k.calls), e.ID), Requests: []string{k.op.Request},
						Text: fmt.Sprintf("%s asked for the item. The receipt names %s.", k.op.Buyer, e.Owner)})
				}
			}
			if owner == "" {
				owner = e.Owner
			}
			if a := k.ends[0]; a.Result != e.Result || a.Receipt != e.Receipt || (e.Owner != "" && owner != e.Owner) {
				add(Finding{Rule: "conflicting-replies", Breaks: true, Records: []string{a.ID, e.ID}, Requests: []string{k.op.Request},
					Text: fmt.Sprintf("%s was told %s, then %s, for the same request.", k.op.Buyer, says(a), says(*e))})
			}
		}
		if ok != nil {
			for _, w := range won {
				first, second := w.first("confirmed"), *ok
				if before(second, first) {
					first, second = second, first
				}
				add(Finding{Rule: "double-confirmation", Breaks: true, Records: []string{first.ID, second.ID}, Requests: []string{first.Request, second.Request},
					Text:    fmt.Sprintf("%s and %s both hold a receipt for one seat that is never released.", first.Owner, second.Owner),
					Assumes: "The contract allows no release, transfer or expiry, and both records are genuine client observations."})
			}
			won = append(won, k)
		}
	}
	for _, q := range claims {
		if q.op.Kind != "read" || q.op.Result != "free" || len(q.calls) == 0 {
			continue
		}
		for _, k := range claims {
			for _, e := range k.ends {
				if (e.Result == "confirmed" || e.Result == "owned" || e.Result == "occupied") && before(e, q.calls[0]) {
					add(Finding{Rule: "stale-read", Breaks: true, Records: []string{e.ID, q.calls[0].ID, q.ends[0].ID}, Requests: []string{e.Request, q.op.Request},
						Text:    fmt.Sprintf("%s read the seat as free after %s had already been told it was %s.", q.calls[0].Client, k.who(), says(e)),
						Assumes: "The declared order of these records is trusted."})
					goto next
				}
			}
		}
	next:
	}
}

func (k *claim) first(result string) Row {
	for _, e := range k.ends {
		if e.Result == result {
			return e
		}
	}
	return Row{}
}

func (k *claim) who() string {
	if len(k.calls) > 0 {
		return k.calls[0].Client
	}
	return k.op.Buyer
}

func says(r Row) string {
	switch {
	case r.Result == "confirmed":
		return "confirmed (" + r.Receipt + ")"
	case r.Owner != "":
		return r.Result + " by " + r.Owner
	}
	return r.Result
}

func ids(rows []Row) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.ID
	}
	return out
}

// search looks for a sequential order that explains every reply.
func search(f *File, claims []*claim, before func(a, b Row) bool, r *Report) {
	ops := make([]op, 0, len(claims))
	kept := make([]*claim, 0, len(claims))
	pending := false
	for _, k := range claims {
		o := op{id: k.op.ID, kind: k.op.Kind, request: k.op.Request, buyer: k.op.Buyer, result: k.op.Result, owner: k.op.Owner, call: k.op.Call, ret: k.op.Return}
		for _, e := range k.ends {
			if o.owner == "" {
				o.owner = e.Owner // a later copy of the same answer may say more
			}
		}
		if k.loose {
			o.call = 0
		}
		if o.result == "unresolved" {
			if o.kind == "read" {
				continue // an unanswered read has no effect and no claim to check
			}
			o.result, o.ret, pending = "", forever, true
		}
		ops, kept = append(ops, o), append(kept, k)
	}
	opBefore := func(i, j int) bool {
		if kept[j].loose || len(kept[j].calls) == 0 {
			return false
		}
		for _, e := range kept[i].ends {
			all := true
			for _, c := range kept[j].calls {
				all = all && before(e, c)
			}
			if all {
				return true
			}
		}
		return false
	}

	recorder := f.Envelope.Ordering.Source == OrderRecorder
	var v Verdict
	if recorder {
		v = porcupineCheck(ops)
		r.Checker.Engines = []string{"porcupine v1.3.1"}
	}
	if !recorder || len(ops) <= enumerateLimit {
		w, order := enumerate(ops, opBefore, budget)
		r.Checker.Engines = append(r.Checker.Engines, "exhaustive enumerator")
		if recorder && w != Inconclusive && v != Inconclusive && w != v {
			r.Status, r.Error = "tool-error", fmt.Sprintf("checkers disagree: porcupine %s, enumerator %s", v, w)
			return
		}
		if w != Inconclusive {
			v, r.Witness = w, order
		}
	}

	// Operation order alone loses information about forced overlaps. For
	// small complete recordings, quantify over actual recorder orders.
	uncertain := !recorder && v == Legal && len(r.Gaps) == 0 && (pending || !everyOrderLegal(ops, opBefore, budget))
	if uncertain && len(f.Rows) <= 10 && len(ops) <= 8 {
		r.Checker.Engines = append(r.Checker.Engines, "recorder order enumeration")
		switch recorderOrders(f.Rows, kept, ops, before, budget) {
		case Legal:
			uncertain = pending
		case Violated:
			v, r.Witness = Violated, nil
		}
	}
	switch {
	case v == Inconclusive || v == "":
		r.Gaps = append(r.Gaps, Gap{Text: "The search budget ran out before a verdict."})
	case v == Violated && len(r.Gaps) > 0:
		r.Gaps = append(r.Gaps, Gap{Text: "The recorded replies do not fit together, but missing records could explain that."})
	case v == Violated:
		r.Contract = Violated
		var recs, reqs []string
		for _, k := range kept {
			recs, reqs = append(recs, ids(k.ends)...), append(reqs, k.op.Request)
		}
		r.Findings = append(r.Findings, Finding{Rule: "not-linearizable", Breaks: true, Records: recs, Requests: reqs, Text: explain(kept)})
	case len(r.Gaps) > 0:
		r.Checker.Note = "What was recorded fits the contract. That is not a legal verdict while records are missing."
	case uncertain:
		r.Gaps = append(r.Gaps, Gap{Text: "The order of these calls matters here, and no trusted source gives it."})
	default:
		r.Contract = Legal
	}
}

func explain(claims []*claim) string {
	possible, refused := false, []string{}
	for _, k := range claims {
		if k.op.Kind == "reserve" {
			if k.op.Result == "confirmed" || k.op.Result == "unresolved" {
				possible = true
			} else {
				refused = append(refused, k.op.Buyer)
			}
		}
	}
	if !possible && len(refused) > 0 {
		return fmt.Sprintf("The seat started free and nobody won it, yet %s refused.", strings.Join(refused, " and ")+was(len(refused)))
	}
	return fmt.Sprintf("No order of these %d operations explains every reply.", len(claims))
}

func was(n int) string {
	if n == 1 {
		return " was"
	}
	return " were"
}
