package history

// Independent reference oracle, written from docs/history-format.md only.
// It replays records one by one and tracks every server state that could exist,
// at the level of single transport attempts. It shares no code with audit.go.
//
//	ORACLE_N=300000 ORACLE_SEED=1 go test ./history -run TestOracleFuzz -v

import (
	"bytes"
	"fmt"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// oState is one possible server. Names are small numbers so states compare and
// hash cheaply. 0 means nobody, nothing.
type oState struct {
	owner uint8
	buyer [8]uint8 // by request ID: who used it first
	won   uint8    // bit per request ID: that first use was confirmed
	done  uint16   // bit per reserve attempt that reached the server
	free  uint16   // bit per read attempt that could have read "free"
	owned uint16   // bit per read attempt that could have read the owner
}

func (s oState) claim(req, buyer uint8) oState {
	if s.buyer[req] != 0 {
		return s
	}
	s.buyer[req] = buyer
	if s.owner == 0 {
		s.owner = buyer
		s.won |= 1 << req
	}
	return s
}

func (s oState) answer(req, buyer uint8) string {
	switch {
	case s.buyer[req] != buyer:
		return "conflict"
	case s.won&(1<<req) != 0:
		return "confirmed"
	}
	return "occupied"
}

type oStates map[oState]bool

type oCall struct {
	read       bool
	req, buyer uint8
	bit        uint16
	open       bool // its answer is in the file. Others need no bookkeeping.
}

type oracle struct {
	call   map[string]oCall
	hidden bool // unrecorded claims may exist
	names  map[string]uint8
	who    map[uint8]map[uint8]bool // unrecorded claims worth trying, by request ID
}

func (o *oracle) name(s string) uint8 {
	if s == "" {
		return 0
	}
	if o.names[s] == 0 {
		o.names[s] = uint8(len(o.names) + 1)
	}
	return o.names[s]
}

// settle adds every state reachable by letting sent claims, and hidden ones, take effect.
func (o *oracle) settle(in oStates, sent map[string]bool) oStates {
	out := oStates{}
	var todo []oState
	var reads uint16
	for a := range sent {
		if c := o.call[a]; c.read && c.open {
			reads |= c.bit
		}
	}
	push := func(s oState) {
		if s.owner != 0 {
			s.owned |= reads
		} else {
			s.free |= reads
		}
		if !out[s] {
			out[s] = true
			todo = append(todo, s)
		}
	}
	for s := range in {
		push(s)
	}
	for len(todo) > 0 {
		s := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for a := range sent {
			c := o.call[a]
			if c.read {
				continue
			}
			n := s.claim(c.req, c.buyer)
			if c.open {
				n.done |= c.bit
			}
			push(n)
		}
		if o.hidden {
			for q, bs := range o.who {
				for b := range bs {
					push(s.claim(q, b))
				}
			}
		}
	}
	return out
}

func (o *oracle) feed(in oStates, sent map[string]bool, r Row) oStates {
	if r.Type == "invoke" {
		next := map[string]bool{r.Attempt: true}
		for k := range sent {
			next[k] = true
		}
		return o.settle(in, next)
	}
	if !oTerminal[r.Result] {
		return in
	}
	c, known := o.call[r.Attempt]
	owner, out := o.name(r.Owner), oStates{}
	req := o.name("req " + r.Request)
	for s := range in {
		ok := false
		switch {
		case !known:
			switch r.Result {
			case "confirmed":
				ok = s.buyer[req] == owner && s.answer(req, owner) == "confirmed"
			case "occupied":
				ok = s.buyer[req] != 0 && s.won&(1<<req) == 0 && (owner == 0 || owner == s.owner)
			case "conflict":
				ok = s.buyer[req] != 0
			case "free":
				ok = true
			case "owned":
				ok = s.owner == owner
			}
		case c.read:
			ok = r.Result == "free" && s.free&c.bit != 0 || r.Result == "owned" && s.owned&c.bit != 0 && s.owner == owner
		default:
			ok = s.done&c.bit != 0 && s.answer(c.req, c.buyer) == r.Result
			if r.Result == "confirmed" {
				ok = ok && owner == c.buyer
			}
			if r.Result == "occupied" && owner != 0 {
				ok = ok && owner == s.owner
			}
		}
		if ok {
			out[s] = true
		}
	}
	return out
}

var oTerminal = map[string]bool{"confirmed": true, "occupied": true, "conflict": true, "free": true, "owned": true}

// judge returns whether some, and whether every, admissible order is explainable.
func (o *oracle) judge(f *File, hidden bool) (some, every bool) {
	o.call, o.hidden, o.names, o.who = map[string]oCall{}, hidden, map[string]uint8{}, map[uint8]map[uint8]bool{}
	for _, r := range f.Rows { // request IDs first, they index an array of 8
		o.name("req " + r.Request)
	}
	fresh, ghost := o.name("req hidden"), o.name("hidden buyer")
	o.who[fresh] = map[uint8]bool{ghost: true}
	if fresh > 7 {
		panic("too many request IDs for the oracle")
	}
	note := func(q, b uint8) {
		if o.who[q] == nil {
			o.who[q] = map[uint8]bool{ghost: true}
		}
		if b != 0 {
			o.who[q][b], o.who[fresh][b] = true, true
		}
	}
	receipt := map[string]string{}
	for _, r := range f.Rows {
		q := o.name("req " + r.Request)
		if r.Type == "invoke" {
			o.call[r.Attempt] = oCall{read: r.Op == "read", req: q, buyer: o.name(r.Buyer), bit: 1 << len(o.call)}
			if r.Op == "reserve" {
				note(q, o.name(r.Buyer))
			}
		}
		if r.Owner != "" {
			o.who[fresh][o.name(r.Owner)] = true
		}
		switch r.Result {
		case "confirmed":
			note(q, o.name(r.Owner))
			k := r.Request + "/" + r.Owner
			if p, ok := receipt[k]; ok && p != r.Receipt {
				return false, false // one claim, two answers
			}
			receipt[k] = r.Receipt
		case "occupied", "conflict":
			note(q, 0)
		}
	}
	for _, r := range f.Rows {
		if c, ok := o.call[r.Attempt]; ok && oTerminal[r.Result] {
			c.open = true
			o.call[r.Attempt] = c
		}
	}
	init := o.settle(oStates{oState{}: true}, nil)

	n := len(f.Rows)
	pre := make([]uint, n)
	at := map[string]int{}
	for i, r := range f.Rows {
		at[r.ID] = i
	}
	for i, r := range f.Rows {
		for j, p := range f.Rows {
			if f.Envelope.Ordering.Source == "single-monotonic-recorder" && p.Ord < r.Ord ||
				r.Type == "observe" && p.Type == "invoke" && p.Attempt == r.Attempt {
				pre[i] |= 1 << j
			}
		}
	}
	for _, e := range f.Edges {
		pre[at[e.After]] |= 1 << at[e.Before]
	}
	// Order matters only through the set of states, so walk placed-sets and keep
	// each distinct state set once.
	some, every = false, true
	seen := map[string]bool{}
	var walk func(mask uint, st oStates)
	walk = func(mask uint, st oStates) {
		if len(st) == 0 {
			every = false
			return
		}
		if mask == 1<<n-1 {
			some = true
			return
		}
		if f.Envelope.Ordering.Source != "single-monotonic-recorder" {
			ks := make([]string, 0, len(st))
			for s := range st {
				ks = append(ks, fmt.Sprint(s))
			}
			sort.Strings(ks)
			key := strconv.Itoa(int(mask)) + "#" + strings.Join(ks, ";")
			if seen[key] {
				return
			}
			seen[key] = true
		}
		sent := map[string]bool{}
		for i, r := range f.Rows {
			if mask&(1<<i) != 0 && r.Type == "invoke" {
				sent[r.Attempt] = true
			}
		}
		for i, r := range f.Rows {
			if mask&(1<<i) == 0 && pre[i]&^mask == 0 {
				walk(mask|1<<i, o.feed(st, sent, r))
			}
		}
	}
	walk(0, init)
	return some, every
}

// oServer answers honestly while a history is generated.
type oServer struct {
	owner string
	table map[string][2]string
}

func (s *oServer) claim(req, buyer string) {
	if _, used := s.table[req]; used {
		return
	}
	s.table[req] = [2]string{buyer, "occupied"}
	if s.owner == "" {
		s.owner, s.table[req] = buyer, [2]string{buyer, "confirmed"}
	}
}

func (s *oServer) answer(req, buyer string) string {
	if e := s.table[req]; e[0] == buyer {
		return e[1]
	}
	return "conflict"
}

func oracleHistory(rng *rand.Rand) *File {
	pick := func(xs ...string) string { return xs[rng.Intn(len(xs))] }
	src := pick("single-monotonic-recorder", "single-monotonic-recorder", "single-monotonic-recorder", "declared-edges", "none")
	f := &File{Envelope: Envelope{Type: "envelope", Schema: "ackfork.history/v1", Experiment: "fuzz",
		Contract:   Contract{ID: "one-shot-claim/v1", Resource: "s/1", Initial: "free", Capacity: 1},
		Provenance: Provenance{Kind: "synthetic"}, Ordering: Ordering{Source: src}, Window: Window{Complete: true, ClosedWorld: true}}}
	max := 5
	if src != "single-monotonic-recorder" {
		max = 3
	}
	honest := rng.Intn(3) > 0
	type att struct {
		row         Row
		sent, ran   bool
		seen        []string
		last        string
		left, quiet int
	}
	var as []*att
	type lc struct{ q, b string }
	var logical []lc
	reads := 0
	for i := 0; i < 1+rng.Intn(max); i++ {
		a := &att{left: 1 + rng.Intn(3)}
		if rng.Intn(4) == 0 {
			q := fmt.Sprintf("q%d", reads)
			if reads == 0 || rng.Intn(3) > 0 {
				reads++
				q = fmt.Sprintf("q%d", reads)
			}
			a.row = Row{Type: "invoke", Op: "read", Request: q}
		} else {
			l := lc{pick("r1", "r2", "r3"), pick("a", "b", "c")}
			if len(logical) > 0 && rng.Intn(3) == 0 {
				l = logical[rng.Intn(len(logical))] // a retry
			}
			logical = append(logical, l)
			a.row = Row{Type: "invoke", Op: "reserve", Request: l.q, Buyer: l.b}
		}
		a.row.Attempt, a.row.Client, a.row.Resource = fmt.Sprintf("t%d", i), pick("c1", "c2"), "s/1"
		as = append(as, a)
	}
	var ord int64
	if rng.Intn(10) == 0 {
		ord = 1_798_600_000_000_000_000 // a nanosecond counter
	}
	add := func(r Row) {
		ord += 1 + int64(rng.Intn(3))
		if src == "single-monotonic-recorder" {
			r.Ord = ord
		}
		r.ID = fmt.Sprintf("o%d", len(f.Rows)+1)
		f.Rows = append(f.Rows, r)
	}
	st := oServer{table: map[string][2]string{}}
	for step := 0; step < 40 && len(f.Rows) < 11; step++ {
		a := as[rng.Intn(len(as))]
		if !a.sent {
			a.sent = true
			add(a.row)
			continue
		}
		if a.left == 0 {
			continue
		}
		o := Row{Type: "observe", Request: a.row.Request, Attempt: a.row.Attempt}
		switch {
		case rng.Intn(4) == 0:
			o.Result = pick("timeout", "timeout", "retry", "queued", "pending")
		case honest && a.row.Op == "read":
			if o.Result = "free"; st.owner != "" {
				o.Result, o.Owner = "owned", st.owner
			}
		case honest:
			if !a.ran {
				a.ran = true
				st.claim(a.row.Request, a.row.Buyer)
				if rng.Intn(2) == 0 {
					continue // took effect, reply still travelling
				}
			}
			o.Result = st.answer(a.row.Request, a.row.Buyer)
		case a.row.Op == "read":
			o.Result = pick("free", "owned")
		default:
			o.Result = pick("confirmed", "occupied", "conflict")
		}
		switch o.Result {
		case "owned":
			if o.Owner == "" {
				o.Owner = pick("a", "b", "c")
			}
		case "confirmed":
			o.Owner, o.Receipt = a.row.Buyer, "R-"+a.row.Request+a.row.Buyer
			if !honest && rng.Intn(12) == 0 {
				o.Owner = pick("a", "b", "c")
			}
			if !honest && rng.Intn(12) == 0 {
				o.Receipt = "R-other"
			}
		case "occupied":
			if rng.Intn(2) == 0 {
				if o.Owner = st.owner; !honest || o.Owner == "" {
					o.Owner = pick("a", "b", "c")
				}
			}
		}
		a.left--
		add(o)
	}
	if honest && rng.Intn(3) == 0 && len(f.Rows) > 1 { // one lie
		r := &f.Rows[rng.Intn(len(f.Rows))]
		if r.Result == "free" {
			r.Result, r.Owner = "owned", pick("a", "b", "c")
		} else if r.Result == "owned" {
			r.Result, r.Owner = "free", ""
		} else if oTerminal[r.Result] {
			r.Result, r.Owner, r.Receipt = pick("occupied", "conflict"), "", ""
		}
	}
	if src == "declared-edges" {
		for i := 0; i < rng.Intn(5) && len(f.Rows) > 1; i++ {
			x, y := rng.Intn(len(f.Rows)), rng.Intn(len(f.Rows))
			if x > y {
				x, y = y, x
			}
			if x != y {
				f.Edges = append(f.Edges, Edge{Before: f.Rows[x].ID, After: f.Rows[y].ID})
			}
		}
	}
	f.Ended, f.EndCount = true, len(f.Rows)
	switch rng.Intn(12) {
	case 0:
		f.Envelope.Window.Complete = false
	case 1:
		f.Envelope.Window.ClosedWorld = false
	case 2:
		f.Ended, f.EndCount = false, 0
	case 3, 4:
		if len(f.Rows) > 1 { // a lost record
			i := rng.Intn(len(f.Rows))
			gone := f.Rows[i].ID
			f.Rows = append(append([]Row{}, f.Rows[:i]...), f.Rows[i+1:]...)
			var es []Edge
			for _, e := range f.Edges {
				if e.Before != gone && e.After != gone {
					es = append(es, e)
				}
			}
			f.Edges = es
		}
	}
	if rng.Intn(3) == 0 { // ord carries the order, the line position does not
		rng.Shuffle(len(f.Rows), func(i, j int) { f.Rows[i], f.Rows[j] = f.Rows[j], f.Rows[i] })
	}
	return f
}

func oracleSettled(f *File) bool {
	op, ans := map[string]string{}, map[string]bool{}
	key := map[string]string{}
	for _, r := range f.Rows {
		if r.Type == "invoke" {
			k := r.Op + "/" + r.Request + "/" + r.Buyer
			op[k], key[r.Attempt] = r.Op, k
		}
	}
	for _, r := range f.Rows {
		if oTerminal[r.Result] {
			ans[key[r.Attempt]] = true
		}
	}
	for k := range op {
		if !ans[k] {
			return false
		}
	}
	return len(op) > 0
}

func oracleGaps(f *File) bool {
	if !f.Envelope.Window.Complete || !f.Envelope.Window.ClosedWorld || !f.Ended || f.EndCount != len(f.Rows) {
		return true
	}
	inv, obs := map[string]bool{}, map[string]bool{}
	for _, r := range f.Rows {
		if r.Type == "invoke" {
			inv[r.Attempt] = true
		} else {
			obs[r.Attempt] = true
		}
	}
	for a := range inv {
		if !obs[a] {
			return true
		}
	}
	for a := range obs {
		if !inv[a] {
			return true
		}
	}
	return false
}

func TestOracleFuzz(t *testing.T) {
	n, seed := 3000, int64(1)
	if v, err := strconv.Atoi(os.Getenv("ORACLE_N")); err == nil {
		n = v
	}
	if v, err := strconv.ParseInt(os.Getenv("ORACLE_SEED"), 10, 64); err == nil {
		seed = v
	}
	rng := rand.New(rand.NewSource(seed))
	count, bad := map[string]int{}, map[string]int{}
	for i := 0; i < n; i++ {
		f := oracleHistory(rng)
		var b bytes.Buffer
		if err := Encode(&b, f); err != nil {
			t.Fatal(err)
		}
		r := AuditBytes(b.Bytes())
		src := f.Envelope.Ordering.Source
		gaps := oracleGaps(f)
		var o oracle
		some, every := o.judge(f, gaps)
		fail := func(kind string) {
			bad[kind+" "+src]++
			if bad[kind+" "+src] <= 2 {
				t.Errorf("%s (some=%v every=%v): status %s contract %s findings %+v gaps %+v error %s\n%s", kind, some, every, r.Status, r.Contract, r.Findings, r.Gaps, r.Error, b.String())
			}
		}
		count[fmt.Sprintf("%-26s gaps=%-5v some=%-5v every=%-5v -> %s", src, gaps, some, every, r.Status)]++
		switch r.Status {
		case "invalid", "unsupported", "tool-error":
			fail(r.Status)
			continue
		case "violation":
			if some {
				fail("false violation")
			}
		case "legal":
			if gaps || !every || !oracleSettled(f) {
				fail("false legal")
			}
		}
		if r.Contract == Violated != (r.Status == "violation") {
			fail("status and contract differ")
		}
		if !gaps {
			if r.Contract == Legal && !every {
				fail("false contract legal")
			}
			if src == "single-monotonic-recorder" {
				if !some && r.Status != "violation" {
					fail("missed violation")
				}
				if some && oracleSettled(f) && r.Status != "legal" {
					fail("missed legal")
				}
				if (r.Completion == "resolved") != oracleSettled(f) {
					fail("completion")
				}
			}
		}
	}
	var ks []string
	for k := range count {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	for _, k := range ks {
		t.Logf("%8d  %s", count[k], k)
	}
	t.Logf("failures: %v", bad)
}

// The recordings of the new mechanisms, judged by the oracle and by the auditor.
// Only the abandoned claim leaves a history that some correct service could have
// produced.
func TestOracleOnMechanismRecordings(t *testing.T) {
	explainable := map[string]bool{"leader-change": true}
	for _, name := range []string{"retry-after-restart", "late-answer", "second-buyer", "lagging-replica", "disk-failure", "leader-change"} {
		b, err := os.ReadFile("../docs/evidence/v2/mechanisms/" + name + ".jsonl")
		if err != nil {
			t.Fatal(err)
		}
		f, err := Parse(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		var o oracle
		some, _ := o.judge(f, oracleGaps(f))
		if some != explainable[name] {
			t.Errorf("%s: oracle says explainable=%v", name, some)
		}
		if got := AuditBytes(b).Status == "violation"; got == some {
			t.Errorf("%s: auditor and oracle disagree", name)
		}
	}
}
