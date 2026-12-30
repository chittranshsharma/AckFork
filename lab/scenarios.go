package lab

import (
	"slices"
	"sort"
	"strconv"

	"ackfork/raft"
)

const Seat = "show-01/A17"

func base(name, note string, seed int64) Recipe {
	return Recipe{Schema: RecipeSchema, Name: name, Note: note, Seed: seed, Nodes: 3, Resource: Seat, Horizon: 2000,
		MinDelay: 4, MaxDelay: 14, Flush: 2, Apply: 2, Retry: Retry{Timeout: 600, Backoff: 20, MaxAttempts: 8}}
}

func claim(at int, buyer string, node int) Action {
	return Action{ID: "claim-" + buyer, At: at, Kind: "request", Node: node, Client: buyer, Op: "reserve", Buyer: buyer, Request: "req-" + buyer}
}

func read(at int, id, client string, node int) Action {
	return Action{ID: id, At: at, Kind: "request", Node: node, Client: client, Op: "read", Request: id}
}

func split(at int, groups ...[]int) Action {
	return Action{ID: "split", At: at, Kind: "partition", Groups: groups}
}

func bothClaims(deadline int) Expect {
	return Expect{Deadline: deadline, Resolve: []string{"req-asha", "req-kabir", "final-read"}, Confirmed: 1, FinalRead: "final-read", Converge: true}
}

// Scenarios returns the named recipes that ship with the lab.
func Scenarios() []Recipe {
	last := base("last-seat", "The leader is cut off from the majority while clients can still reach it.", 7)
	last.Actions = []Action{
		{ID: "elect-a", At: 10, Kind: "campaign", Node: 1},
		split(200, []int{1}, []int{2, 3}),
		claim(230, "asha", 1),
		claim(700, "kabir", 2),
		{ID: "heal", At: 1100, Kind: "heal"},
		read(1500, "final-read", "kabir", 2),
	}
	last.Expect = bothClaims(1900)

	calm := last
	calm.Name, calm.Note = "no-fault", "The same claims with a healthy network."
	calm.Actions = without(last.Actions, "split", "heal")

	stale := base("stale-read", "A cut-off former leader is asked who owns the seat after the majority sold it.", 11)
	stale.Actions = []Action{
		{ID: "elect-a", At: 10, Kind: "campaign", Node: 1},
		split(200, []int{1}, []int{2, 3}),
		claim(700, "kabir", 2),
		read(1000, "asha-looks", "asha", 1),
		{ID: "heal", At: 1200, Kind: "heal"},
		read(1500, "final-read", "kabir", 2),
	}
	stale.Expect = Expect{Deadline: 1900, Resolve: []string{"req-kabir", "asha-looks", "final-read"}, Confirmed: 1, FinalRead: "final-read", Converge: true}

	heal := base("needs-heal", "Constructed stress case. The second split leaves no majority, so only healing lets a correct build answer.", 7)
	heal.Actions = []Action{
		{ID: "elect-a", At: 10, Kind: "campaign", Node: 1},
		split(200, []int{1}, []int{2, 3}),
		claim(230, "asha", 1),
		{ID: "elect-b", At: 300, Kind: "campaign", Node: 2},
		{ID: "split-all", At: 600, Kind: "partition", Groups: [][]int{{1}, {2}, {3}}},
		claim(640, "kabir", 2),
		{ID: "heal", At: 1100, Kind: "heal"},
		read(1500, "final-read", "kabir", 2),
	}
	heal.Expect = bothClaims(1950)

	restart := base("crash-before-reply", "The leader stores and applies a claim, then dies before answering.", 5)
	restart.Actions = []Action{
		{ID: "elect-a", At: 10, Kind: "campaign", Node: 1},
		{ID: "crash-a", At: 190, Kind: "crash", Node: 1, Point: "after-apply"},
		claim(200, "asha", 1),
		claim(900, "kabir", 2),
		{ID: "restart-a", At: 1100, Kind: "restart", Node: 1},
		read(1500, "final-read", "asha", 3),
	}
	restart.Expect = bothClaims(1900)

	catchUp := base("snapshot-catch-up", "A node misses enough history that only a snapshot can bring it back.", 3)
	catchUp.SnapshotEvery = 3
	catchUp.Actions = []Action{
		{ID: "elect-a", At: 10, Kind: "campaign", Node: 1},
		{ID: "crash-c", At: 150, Kind: "crash", Node: 3},
		claim(200, "asha", 1), claim(260, "kabir", 1),
		read(320, "look-1", "asha", 1), read(380, "look-2", "kabir", 1), read(440, "look-3", "asha", 1),
		{ID: "restart-c", At: 900, Kind: "restart", Node: 3},
		read(1500, "final-read", "kabir", 3),
	}
	catchUp.Expect = bothClaims(1900)
	return append([]Recipe{last, calm, stale, heal, restart, catchUp}, faultScenarios()...)
}

// Scenario finds a shipped recipe by name.
func Scenario(name string) (Recipe, bool) {
	for _, r := range Scenarios() {
		if r.Name == name {
			return r, true
		}
	}
	return Recipe{}, false
}

func without(as []Action, ids ...string) []Action {
	var out []Action
next:
	for _, a := range as {
		for _, id := range ids {
			if a.ID == id {
				continue next
			}
		}
		out = append(out, a)
	}
	return out
}

// Calm removes every fault and keeps the client inputs. It is the control run.
func Calm(r Recipe) Recipe {
	out := r
	out.Actions, out.Parent, out.Cuts, out.Schema = nil, nil, nil, RecipeSchema
	for _, a := range r.Actions {
		if a.Kind == "request" || a.Kind == "campaign" {
			out.Actions = append(out.Actions, a)
		}
	}
	return out
}

// Profiles are the generated fault families used by sweeps.
var Profiles = []string{"normal", "isolated-leader", "dropped-reply", "crash-replay", "reorder", "compaction", "mixed"}

// Generate draws a schedule from a profile and a seed. The same pair always
// gives the same recipe. Every fault ends by tick 1600, and answers are due by 3300.
func Generate(profile string, seed int64) Recipe {
	if slices.Contains(Families, profile) {
		return generateFamily(profile, seed)
	}
	r := base(profile, "", seed)
	r.Name, r.Horizon = profile+" "+strconv.FormatInt(seed, 10), 3400
	r.Retry = Retry{Timeout: 600, Backoff: 40, MaxAttempts: 50}
	state := uint64(seed)*0x9e3779b97f4a7c15 + uint64(len(profile))
	pick := func(lo, hi int) int {
		var v uint64
		state, v = raft.Draw(state)
		return lo + int(v%uint64(hi-lo+1))
	}
	add := func(a Action) { r.Actions = append(r.Actions, a) }
	first := pick(1, 3)
	add(Action{ID: "elect", At: pick(5, 40), Kind: "campaign", Node: first})
	from := pick(180, 320)
	add(claim(from+pick(20, 120), "asha", first))
	add(claim(from+pick(20, 900), "kabir", pick(1, 3)))
	for i := 0; i < pick(0, 3); i++ {
		add(read(from+pick(0, 1200), "look-"+strconv.Itoa(i+1), "mira", pick(1, 3)))
	}
	isolate := func() {
		groups := [][]int{{first}, others(first)}
		add(split(from, groups...))
		add(Action{ID: "heal", At: from + pick(500, 1200), Kind: "heal"})
	}
	crash := func(id string, node int) {
		points := []string{"", "before-flush", "after-flush", "after-apply"}
		at := from + pick(0, 300)
		add(Action{ID: "crash-" + id, At: at, Kind: "crash", Node: node, Point: points[pick(0, 3)]})
		add(Action{ID: "restart-" + id, At: at + pick(200, 700), Kind: "restart", Node: node})
	}
	degrade := func(loss, dup, extra int) {
		add(Action{ID: "degrade", At: pick(100, 600), Kind: "degrade", Duration: pick(300, 1000), Loss: loss, Dup: dup, Extra: extra})
	}
	switch profile {
	case "isolated-leader":
		isolate()
	case "dropped-reply":
		add(Action{ID: "drop", At: from, Kind: "drop-replies", Node: pick(1, 3), Duration: pick(100, 900)})
		add(Action{ID: "drop-first", At: from, Kind: "drop-replies", Node: first, Duration: pick(100, 900)})
	case "crash-replay":
		crash("x", first)
		if pick(0, 1) == 1 {
			crash("y", first%3+1)
		}
	case "reorder":
		degrade(pick(0, 150), pick(50, 300), pick(20, 120))
	case "compaction":
		r.SnapshotEvery = pick(2, 4)
		crash("x", first%3+1)
	case "mixed":
		r.SnapshotEvery = pick(0, 1) * pick(2, 5)
		isolate()
		degrade(pick(0, 80), pick(0, 200), pick(0, 60))
		crash("x", others(first)[pick(0, 1)])
		if pick(0, 1) == 1 {
			add(Action{ID: "drop", At: from + pick(0, 600), Kind: "drop-replies", Node: pick(1, 3), Duration: pick(50, 400)})
		}
	}
	add(read(2600, "final-read", "mira", pick(1, 3)))
	r.Expect = bothClaims(3300)
	sort.SliceStable(r.Actions, func(i, j int) bool { return r.Actions[i].At < r.Actions[j].At })
	return r
}

func others(n int) []int {
	var o []int
	for i := 1; i <= 3; i++ {
		if i != n {
			o = append(o, i)
		}
	}
	return o
}
