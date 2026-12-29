// Command heldout writes a corpus of failing recipes that was designed without
// sight of any reducer. The same source always writes the same bytes.
//
//	go run ./scripts/heldout -out DIR     generate into an empty directory
//	go run ./scripts/heldout -check DIR   verify hashes, recipes and verdicts
//
// A schedule is drawn in three independent layers: a site (cluster size, link
// speed, disk, client patience), a set of incidents given by the family, and a
// crowd of clients. The crowd is not aimed at the incidents, except for the polling
// screens of the two reader families, and no run is inspected while drawing. A schedule is kept when
// review.Compare answers "fixed-on-this-case", and for no other reason.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"sort"

	"ackfork/lab"
	"ackfork/review"
	"ackfork/teaching"
)

const (
	seed        = 20261230
	perFamily   = 9   // cases kept at most
	maxAttempts = 600 // schedules drawn at most
	minActions  = 6
	maxActions  = 25
	outOfSize   = "out-of-size" // drawn with too few or too many actions, never run
)

// family is a kind of bad day. stale is the percentage of schedules judged
// against the stale baseline. The rest use early.
type family struct {
	name  string
	about string
	stale int
	draw  func(*plan)
}

var families = []family{
	{"split-twice", "two or three partitions with different groupings, sometimes regrouped without a heal", 25, func(p *plan) {
		p.cuts(p.in(2, 3))
	}},
	{"rolling-restarts", "every node is stopped and started in turn, with gaps or overlaps", 25, func(p *plan) {
		at, stride := p.t0, p.in(150, 500)
		for _, n := range p.r.Perm(p.rec.Nodes) {
			p.outage(n+1, at, p.in(120, 600), "")
			at += stride
		}
	}},
	{"durable-crash", "nodes die at a disk or apply boundary", 25, func(p *plan) {
		if p.odds(50) {
			p.rec.SnapshotEvery = p.in(2, 6)
		}
		points := []string{"before-flush", "after-flush", "after-apply"}
		if p.rec.SnapshotEvery > 0 {
			points = append(points, "before-snapshot-flush", "after-snapshot-flush")
		}
		for range p.in(2, 4) {
			p.outage(p.node(), p.when(), p.in(250, 900), points[p.r.IntN(len(points))])
		}
	}},
	{"one-way-loss", "one node, or one link, loses most traffic in a single direction", 25, func(p *plan) {
		for range p.in(1, 3) {
			from, to := p.node(), 0
			switch p.in(0, 2) {
			case 0:
				from, to = 0, from
			case 1:
				to = p.other(from)
			}
			p.degrade(from, to, p.when(), p.in(400, 1500), p.in(500, 1000), 0, 0)
		}
		if p.odds(50) {
			p.outage(p.node(), p.when(), p.in(200, 800), "")
		}
	}},
	{"slow-duplicating-links", "directional delay, duplication and reordering around a handover", 25, func(p *plan) {
		for range p.in(2, 3) {
			from := p.node()
			p.degrade(from, p.in(0, 1)*p.other(from), p.when(), p.in(500, 1800), p.in(0, 200), p.in(100, 600), p.in(40, 260))
		}
		for range p.in(1, 2) {
			p.handover(p.node(), p.when())
		}
	}},
	{"five-node", "a five-node cluster with a partition and separate crashes", 25, func(p *plan) {
		p.cuts(p.in(1, 2))
		for range p.in(1, 2) {
			p.outage(p.node(), p.when(), p.in(250, 1000), "")
		}
	}},
	{"stale-reader", "dashboards poll their own nodes while the cluster is cut", 100, func(p *plan) {
		p.cuts(p.in(1, 2))
		p.dashboards(p.in(2, 3))
	}},
	{"cut-off-branch", "the first leader is cut off with a minority, and the screens beside it keep asking it", 100, func(p *plan) {
		var rest []int
		branch := []int{p.first}
		for _, i := range p.r.Perm(p.rec.Nodes) {
			switch n := i + 1; {
			case n == p.first:
			case p.rec.Nodes == 5 && len(branch) == 1 && p.odds(50):
				branch = append(branch, n)
			default:
				rest = append(rest, n)
			}
		}
		sort.Ints(branch)
		sort.Ints(rest)
		length := p.in(600, 1600)
		p.add("cut", p.t0, lab.Action{At: p.t0, Kind: "partition", Groups: [][]int{branch, rest}})
		p.add("join", p.t0+length, lab.Action{At: p.t0 + length, Kind: "heal"})
		for i := range p.in(1, 2) {
			at, pace := p.t0+p.in(50, 500), p.in(120, 500)
			for range p.in(2, 4) {
				p.request("look", []string{"gate-screen", "kiosk"}[i], at, p.first, "")
				at += pace
			}
		}
		if p.odds(50) {
			p.outage(p.node(), p.when(), p.in(200, 700), "")
		}
	}},
	{"snapshot-churn", "frequent and forced snapshots while nodes come and go", 25, func(p *plan) {
		p.rec.SnapshotEvery = p.in(1, 4)
		for range p.in(1, 3) {
			p.compact(p.node(), p.when())
		}
		p.outage(p.node(), p.when(), p.in(500, 1500), "")
		if p.odds(60) {
			p.cuts(1)
		}
	}},
	{"lost-answers", "nodes process requests but their replies vanish, and leadership moves", 25, func(p *plan) {
		for range p.in(1, 3) {
			p.mute(p.node(), p.when(), p.in(200, 1200))
		}
		p.outage(p.node(), p.when(), p.in(200, 900), "")
		if p.odds(50) {
			p.handover(p.node(), p.when())
		}
	}},
	{"forced-handover", "an operator keeps moving leadership over uneven links", 25, func(p *plan) {
		for range p.in(3, 5) {
			p.handover(p.node(), p.when())
		}
		p.degrade(p.node(), 0, p.when(), p.in(400, 1400), p.in(0, 400), 0, p.in(0, 150))
	}},
	{"picked-off-messages", "single messages disappear around a crash", 25, func(p *plan) {
		for range p.in(3, 7) {
			from := p.node()
			p.lose(from, p.other(from), p.in(4, 45))
		}
		p.outage(p.node(), p.when(), p.in(200, 900), "")
	}},
	{"pile-up", "a partition, a crash, a lossy direction and lost replies overlap", 25, func(p *plan) {
		p.rec.SnapshotEvery = p.in(0, 1) * p.in(2, 8)
		p.cuts(p.in(1, 2))
		p.outage(p.node(), p.when(), p.in(300, 1000), []string{"", "before-flush", "after-flush", "after-apply"}[p.in(0, 3)])
		p.degrade(p.node(), 0, p.when(), p.in(300, 1200), p.in(100, 700), p.in(0, 300), p.in(0, 120))
		p.mute(p.node(), p.when(), p.in(200, 800))
	}},
}

type window struct{ node, from, to int }

// plan is one schedule being drawn. Incidents start between t0 and t1.
type plan struct {
	r      *rand.Rand
	rec    lab.Recipe
	first  int // node asked to lead at the start, and the address some clients know
	t0, t1 int
	uncut  int      // the network is whole from here on
	busy   []window // when a node may be down, or must be up
	end    int      // the last fault is over
	serial int
}

func (p *plan) in(lo, hi int) int { return lo + p.r.IntN(hi-lo+1) }
func (p *plan) odds(pct int) bool { return p.r.IntN(100) < pct }
func (p *plan) node() int         { return p.in(1, p.rec.Nodes) }
func (p *plan) when() int         { return p.in(p.t0, p.t1) }
func (p *plan) other(n int) int   { return (n-1+p.in(1, p.rec.Nodes-1))%p.rec.Nodes + 1 }

func (p *plan) add(prefix string, until int, a lab.Action) {
	p.serial++
	a.ID = fmt.Sprintf("%s-%d", prefix, p.serial)
	p.rec.Actions = append(p.rec.Actions, a)
	p.end = max(p.end, until)
}

// claimNode reserves a node for a span, so that no action meets a node in the
// wrong state. A clash drops the incident.
func (p *plan) claimNode(n, from, to int) bool {
	for _, w := range p.busy {
		if w.node == n && from <= w.to+20 && w.from <= to+20 {
			return false
		}
	}
	p.busy = append(p.busy, window{n, from, to})
	return true
}

func (p *plan) outage(n, at, length int, point string) {
	if p.claimNode(n, at, at+length) {
		p.add("stop", at, lab.Action{At: at, Kind: "crash", Node: n, Point: point})
		p.add("start", at+length, lab.Action{At: at + length, Kind: "restart", Node: n})
	}
}

func (p *plan) handover(n, at int) {
	if p.claimNode(n, at, at) {
		p.add("handover", at, lab.Action{At: at, Kind: "campaign", Node: n})
	}
}

func (p *plan) compact(n, at int) {
	if p.claimNode(n, at, at) {
		p.add("snapshot", at, lab.Action{At: at, Kind: "compact", Node: n})
	}
}

func (p *plan) mute(n, at, length int) {
	p.add("mute", at+length, lab.Action{At: at, Kind: "drop-replies", Node: n, Duration: length})
}

func (p *plan) degrade(from, to, at, length, loss, dup, extra int) {
	p.add("link", at+length, lab.Action{At: at, Kind: "degrade", From: from, To: to, Duration: length, Loss: loss, Dup: dup, Extra: extra})
}

func (p *plan) lose(from, to, nth int) {
	p.add("lose", 0, lab.Action{At: 0, Kind: "lose", From: from, To: to, Nth: nth})
}

// cuts places partitions one after another. Neighbors never repeat a grouping.
func (p *plan) cuts(count int) {
	at := max(p.uncut, p.in(p.t0, (p.t0+p.t1)/2))
	var before [][]int
	for i := range count {
		groups := p.grouping()
		for reflect.DeepEqual(groups, before) {
			groups = p.grouping()
		}
		before = groups
		p.add("cut", at, lab.Action{At: at, Kind: "partition", Groups: groups})
		at += p.in(300, 1100)
		if i == count-1 || p.odds(65) {
			p.add("join", at, lab.Action{At: at, Kind: "heal"})
			at += p.in(40, 500)
		}
	}
	p.uncut = at
}

func (p *plan) grouping() [][]int {
	shapes := [][]int{{1, 2}, {1, 2}, {1, 2}, {1, 2}, {1, 1, 1}}
	if p.rec.Nodes == 5 {
		shapes = [][]int{{1, 4}, {2, 3}, {2, 3}, {1, 1, 3}, {1, 2, 2}}
	}
	order := p.r.Perm(p.rec.Nodes)
	var out [][]int
	for _, size := range shapes[p.r.IntN(len(shapes))] {
		var g []int
		for _, n := range order[:size] {
			g = append(g, n+1)
		}
		sort.Ints(g)
		order, out = order[size:], append(out, g)
	}
	return out
}

// dashboards adds clients that each poll one node at a steady pace.
func (p *plan) dashboards(count int) {
	names := []string{"gate-screen", "web-shop", "call-desk"}
	for i := range count {
		n, at, pace := p.node(), p.when(), p.in(90, 450)
		for range p.in(1, 3) {
			p.request("look", names[i], at, n, "")
			at += pace
		}
	}
}

func (p *plan) request(prefix, client string, at, n int, buyer string) string {
	a := lab.Action{At: at, Kind: "request", Node: n, Client: client, Op: "read", Buyer: buyer}
	if buyer != "" {
		a.Op = "reserve"
	}
	p.add(prefix, 0, a)
	last := &p.rec.Actions[len(p.rec.Actions)-1]
	last.Request = last.ID
	return last.Request
}

// site draws everything that is not a timeline.
func (p *plan) site() {
	p.rec = lab.Recipe{Schema: lab.RecipeSchema, Seed: int64(p.in(1, 1_000_000)), Nodes: 3,
		Resource: []string{"flight-882/12C", "hall-2/row-F/seat-9", "clinic/slot-0915", "bike-41"}[p.in(0, 3)]}
	if p.odds(35) {
		p.rec.Nodes = 5
	}
	links := [][2]int{{1, 4}, {2, 12}, {5, 25}, {12, 45}}[p.in(0, 3)]
	p.rec.MinDelay, p.rec.MaxDelay = links[0], links[1]
	p.rec.Flush = []int{0, 1, 3, 8, 20}[p.in(0, 4)]
	p.rec.Apply = []int{0, 1, 4, 12}[p.in(0, 3)]
	if p.odds(30) {
		p.rec.SnapshotEvery = p.in(2, 10)
	}
	p.rec.Retry = []lab.Retry{{Timeout: 180, Backoff: 60, MaxAttempts: 50}, {Timeout: 350, Backoff: 90, MaxAttempts: 40},
		{Timeout: 500, Backoff: 150, MaxAttempts: 30}, {Timeout: 900, Backoff: 60, MaxAttempts: 50}}[p.in(0, 3)]
}

// crowd draws the buyers and a few onlookers.
func (p *plan) crowd() []string {
	names := []string{"noor", "tomas", "ines", "wei"}
	count := []int{2, 2, 2, 3, 3, 4}[p.in(0, 5)]
	rush, start := p.odds(40), p.when()
	var claims []string
	for _, who := range names[:count] {
		at, n := p.when(), p.node()
		if rush {
			at = start + p.in(0, 150)
		}
		if p.odds(35) {
			n = p.first
		}
		claims = append(claims, p.request("claim", who, at, n, who))
	}
	for i := range p.in(0, 3) {
		p.request("peek", []string{"olga", "sam", "bo"}[i], p.when(), p.node(), "")
	}
	return claims
}

// draw builds one schedule. Every attempt has its own stream, so no attempt
// depends on whether an earlier one was kept.
func draw(index, attempt int) (lab.Recipe, string) {
	f := families[index]
	p := &plan{r: rand.New(rand.NewPCG(seed, uint64(index)<<32|uint64(attempt)))}
	baseline := "early"
	if p.odds(f.stale) {
		baseline = "stale"
	}
	p.site()
	if f.name == "five-node" {
		p.rec.Nodes = 5
	}
	p.first = p.node()
	p.t0 = p.in(350, 650)
	p.t1 = p.t0 + p.in(600, 2000)
	if p.odds(75) { // otherwise the cluster elects on its own
		p.handover(p.first, p.in(5, 80))
	}
	f.draw(p)
	if p.odds(30) { // an unrelated nuisance
		switch p.in(0, 3) {
		case 0:
			p.degrade(0, 0, p.when(), p.in(200, 800), p.in(20, 120), p.in(0, 100), p.in(0, 40))
		case 1:
			p.mute(p.node(), p.when(), p.in(50, 400))
		case 2:
			p.compact(p.node(), p.when())
		case 3:
			p.outage(p.node(), p.when(), p.in(100, 500), "")
		}
	}
	claims := p.crowd()
	calm := p.end
	for _, a := range p.rec.Actions {
		calm = max(calm, a.At)
	}
	patience := 2 * p.rec.Retry.Timeout
	last := calm + patience + p.in(500, 1200)
	final := p.request("closing", "auditor", last, p.node(), "")
	deadline := last + patience + p.in(600, 1200)
	p.rec.Horizon = deadline + p.in(100, 400)
	p.rec.Expect = lab.Expect{Deadline: deadline, Resolve: append(claims, final), Confirmed: 1, FinalRead: final, Converge: true}
	sort.SliceStable(p.rec.Actions, func(i, j int) bool { return p.rec.Actions[i].At < p.rec.Actions[j].At })
	return p.rec, baseline
}

// Case is one corpus file.
type Case struct {
	Baseline string     `json:"baseline"`
	Family   string     `json:"family"`
	Recipe   lab.Recipe `json:"recipe"`
}

type Count struct {
	Decision string `json:"decision"`
	Count    int    `json:"count"`
}

type Tally struct {
	Family         string  `json:"family"`
	About          string  `json:"about"`
	StalePercent   int     `json:"stalePercent"` // chance that an attempt used the stale baseline
	Attempted      int     `json:"attempted"`
	AttemptedStale int     `json:"attemptedStale"`
	Accepted       int     `json:"accepted"`
	AcceptedEarly  int     `json:"acceptedEarly"`
	AcceptedStale  int     `json:"acceptedStale"`
	Rejected       []Count `json:"rejected"`
}

type File struct {
	Name    string `json:"name"`
	Attempt int    `json:"attempt"` // position in the family's stream, from 0
	SHA256  string `json:"sha256"`
}

type Manifest struct {
	Schema      string  `json:"schema"`
	Seed        int     `json:"seed"`
	PerFamily   int     `json:"perFamily"`
	MaxAttempts int     `json:"maxAttempts"`
	Selection   string  `json:"selection"`
	Total       int     `json:"total"`
	Families    []Tally `json:"families"`
	Files       []File  `json:"files"`
}

func decide(r lab.Recipe, baseline string) string {
	return review.Compare(r, review.InProcess{Who: teaching.All[baseline]}, review.InProcess{Who: lab.Safe{}}).Decision
}

func encode(v any) []byte {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	return append(b, '\n')
}

func generate(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if old, err := os.ReadDir(dir); err != nil || len(old) > 0 {
		return fmt.Errorf("%s must be an empty directory (%v)", dir, err)
	}
	m := Manifest{Schema: "ackfork.heldout/v1", Seed: seed, PerFamily: perFamily, MaxAttempts: maxAttempts,
		Selection: "The first schedules of each family, in generation order, that review.Compare calls " + review.Fixed + "."}
	for index, f := range families {
		t := Tally{Family: f.name, About: f.about, StalePercent: f.stale}
		for _, d := range []string{outOfSize, review.BothLegal, review.StillFailing, review.Different, review.Regressed, review.Stalled,
			review.ControlFailed, review.Inconclusive, review.NotComparable, review.Infrastructure} {
			t.Rejected = append(t.Rejected, Count{Decision: d})
		}
		for ; t.Attempted < maxAttempts && t.Accepted < perFamily; t.Attempted++ {
			r, baseline := draw(index, t.Attempted)
			r.Name = fmt.Sprintf("%s %d", f.name, t.Accepted+1)
			if err := r.Validate(); err != nil {
				return fmt.Errorf("%s attempt %d: %w", f.name, t.Attempted, err)
			}
			if baseline == "stale" {
				t.AttemptedStale++
			}
			decision := outOfSize
			if n := len(r.Actions); n >= minActions && n <= maxActions {
				decision = decide(r, baseline)
			}
			if decision != review.Fixed {
				for i := range t.Rejected {
					if t.Rejected[i].Decision == decision {
						t.Rejected[i].Count++
					}
				}
				continue
			}
			t.Accepted++
			if baseline == "stale" {
				t.AcceptedStale++
			} else {
				t.AcceptedEarly++
			}
			m.Total++
			b := encode(Case{baseline, f.name, r})
			name := fmt.Sprintf("%03d.json", m.Total)
			if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
				return err
			}
			m.Files = append(m.Files, File{name, t.Attempted, fmt.Sprintf("%x", sha256.Sum256(b))})
		}
		m.Families = append(m.Families, t)
	}
	return os.WriteFile(filepath.Join(dir, "MANIFEST.json"), encode(m), 0o644)
}

// check verifies a corpus on disk without drawing anything.
func check(dir string) error {
	b, err := os.ReadFile(filepath.Join(dir, "MANIFEST.json"))
	if err != nil {
		return err
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	onDisk, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(onDisk) != len(m.Files)+1 || m.Total != len(m.Files) {
		return fmt.Errorf("the manifest lists %d files, total %d, and the directory holds %d besides it", len(m.Files), m.Total, len(onDisk)-1)
	}
	var sizes []int
	for _, f := range m.Files {
		b, err := os.ReadFile(filepath.Join(dir, f.Name))
		if err != nil {
			return err
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(b)); got != f.SHA256 {
			return fmt.Errorf("%s: sha256 %s, manifest says %s", f.Name, got, f.SHA256)
		}
		var c Case
		d := json.NewDecoder(bytes.NewReader(b))
		d.DisallowUnknownFields()
		if err := d.Decode(&c); err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
		if err := c.Recipe.Validate(); err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
		if c.Baseline != "early" && c.Baseline != "stale" {
			return fmt.Errorf("%s: unknown baseline %q", f.Name, c.Baseline)
		}
		if got := decide(c.Recipe, c.Baseline); got != review.Fixed {
			return fmt.Errorf("%s: %s", f.Name, got)
		}
		sizes = append(sizes, len(c.Recipe.Actions))
	}
	if len(sizes) == 0 {
		return fmt.Errorf("the corpus is empty")
	}
	sort.Ints(sizes)
	n := len(sizes)
	fmt.Printf("%d cases ok. Actions: min %d, median %g, max %d\n", n, sizes[0], float64(sizes[(n-1)/2]+sizes[n/2])/2, sizes[n-1])
	return nil
}

func main() {
	log.SetFlags(0)
	out := flag.String("out", "", "empty directory to generate into")
	verify := flag.String("check", "", "existing corpus to verify")
	flag.Parse()
	var err error
	switch {
	case *out != "" && *verify == "":
		err = generate(*out)
	case *verify != "" && *out == "":
		err = check(*verify)
	default:
		err = fmt.Errorf("give either -out DIR or -check DIR")
	}
	if err != nil {
		log.Fatal(err)
	}
}
