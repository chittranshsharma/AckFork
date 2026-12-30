package lab

import (
	"slices"
	"sort"
	"strconv"

	"ackfork/raft"
)

func faultScenarios() []Recipe {
	rolling := func(from int) []Action {
		var out []Action
		for i, n := range []string{"a", "b", "c"} {
			out = append(out, Action{ID: "stop-" + n, At: from + 100*i, Kind: "crash", Node: i + 1},
				Action{ID: "start-" + n, At: from + 100*i + 60, Kind: "restart", Node: i + 1})
		}
		return out
	}
	retry := base("retry-after-restart", "The answer is lost, all nodes restart from snapshots, and the client asks again under the same request ID.", 5)
	retry.SnapshotEvery = 2
	retry.Actions = append([]Action{
		{ID: "elect-a", At: 10, Kind: "campaign", Node: 1},
		{ID: "drop-a", At: 200, Kind: "drop-replies", Node: 1, Duration: 60},
		claim(210, "asha", 1),
	}, rolling(300)...)
	retry.Actions = append(retry.Actions, read(1500, "final-read", "asha", 2))
	retry.Expect = Expect{Deadline: 1900, Resolve: []string{"req-asha", "final-read"}, Confirmed: 1, FinalRead: "final-read", Converge: true}

	late := retry
	late.Schema, late.Name, late.Note = RecipeSchema2, "late-answer", "The first answer is slow. The client retries, and both answers arrive."
	late.Actions = append([]Action(nil), retry.Actions...)
	late.Actions[1] = Action{ID: "slow-a", At: 200, Kind: "slow-replies", Node: 1, Duration: 60, Extra: 900}

	second := base("second-buyer", "Kabir asks for the seat after Asha bought it from the same node.", 7)
	second.Actions = []Action{{ID: "elect-a", At: 10, Kind: "campaign", Node: 1}, claim(200, "asha", 1), claim(400, "kabir", 1), read(1500, "final-read", "kabir", 1)}
	second.Expect = bothClaims(1900)

	lag := base("lagging-replica", "C is down while the seat is sold, catches up from a snapshot, and becomes leader.", 3)
	lag.SnapshotEvery = 2
	lag.Actions = []Action{
		{ID: "elect-a", At: 10, Kind: "campaign", Node: 1},
		{ID: "stop-c", At: 120, Kind: "crash", Node: 3},
		claim(200, "asha", 1),
		read(300, "look-1", "mira", 1),
		{ID: "start-c", At: 500, Kind: "restart", Node: 3},
		{ID: "elect-c", At: 900, Kind: "campaign", Node: 3},
		claim(1100, "kabir", 3),
	}
	lag.Expect = Expect{Deadline: 1900, Resolve: []string{"req-asha", "req-kabir"}, Confirmed: 1}

	disk := base("disk-failure", "B's disk refuses the write that a majority depended on. Then A goes away.", 3)
	disk.Schema = RecipeSchema2
	disk.Actions = []Action{
		{ID: "elect-a", At: 10, Kind: "campaign", Node: 1},
		{ID: "stop-c", At: 150, Kind: "crash", Node: 3},
		{ID: "disk-b", At: 180, Kind: "fail-disk", Node: 2},
		claim(200, "asha", 1),
		{ID: "stop-a", At: 420, Kind: "crash", Node: 1},
		{ID: "reboot-b", At: 450, Kind: "reboot", Node: 2}, // a correct node stopped itself by now
		{ID: "start-c", At: 460, Kind: "restart", Node: 3},
		claim(1000, "kabir", 2),
		{ID: "start-a", At: 1300, Kind: "restart", Node: 1},
	}
	disk.Expect = Expect{Deadline: 1950, Resolve: []string{"req-asha", "req-kabir"}, Confirmed: 1}

	change := base("leader-change", "Every node is alone for a while. A claim arrives at one that knows no leader.", 7)
	change.Actions = []Action{
		{ID: "elect-a", At: 10, Kind: "campaign", Node: 1},
		{ID: "split-all", At: 200, Kind: "partition", Groups: [][]int{{1}, {2}, {3}}},
		claim(600, "asha", 2),
		{ID: "heal", At: 700, Kind: "heal"},
		claim(1100, "kabir", 3),
		read(1500, "final-read", "mira", 1),
	}
	change.Expect = bothClaims(1900)
	return []Recipe{retry, late, second, lag, disk, change}
}

// Families are the generated schedules of version 2. Each one leads towards one
// root cause and often misses it. They are kept apart from Profiles, whose
// numbers were published before.
var Families = []string{"rolling-restart", "second-buyer", "lagging-replica", "disk-failure", "leader-change"}

// Generates reports whether Generate knows a name.
func Generates(name string) bool {
	return slices.Contains(Profiles, name) || slices.Contains(Families, name)
}

func generateFamily(family string, seed int64) Recipe {
	r := base(family+" "+strconv.FormatInt(seed, 10), "", seed)
	r.Horizon, r.Retry = 3400, Retry{Timeout: 600, Backoff: 40, MaxAttempts: 50}
	state := uint64(seed)*0x9e3779b97f4a7c15 + 0xacf0
	for _, c := range family {
		state = state*31 + uint64(c)
	}
	pick := func(lo, hi int) int {
		var v uint64
		state, v = raft.Draw(state)
		return lo + int(v%uint64(hi-lo+1))
	}
	add := func(as ...Action) { r.Actions = append(r.Actions, as...) }
	down := func(node, at, length int) {
		add(Action{ID: "stop-" + strconv.Itoa(node), At: at, Kind: "crash", Node: node}, Action{ID: "start-" + strconv.Itoa(node), At: at + length, Kind: "restart", Node: node})
	}
	first := pick(1, 3)
	second, third := first%3+1, (first+1)%3+1
	add(Action{ID: "elect", At: pick(5, 40), Kind: "campaign", Node: first})
	from := pick(180, 320)
	looks := func(n, lo, hi int) {
		for i := 0; i < n; i++ {
			add(read(from+pick(lo, hi), "look-"+strconv.Itoa(i+1), "mira", pick(1, 3)))
		}
	}
	switch family {
	case "rolling-restart":
		r.SnapshotEvery = pick(1, 4)
		add(claim(from+10, "asha", first))
		if pick(0, 1) == 0 {
			add(Action{ID: "drop", At: from, Kind: "drop-replies", Node: first, Duration: pick(10, 120)})
		} else {
			r.Schema = RecipeSchema2
			add(Action{ID: "slow", At: from, Kind: "slow-replies", Node: first, Duration: pick(10, 120), Extra: pick(300, 1200)})
		}
		at := from + pick(60, 200)
		for n := 1; n <= 3; n++ {
			if pick(0, 3) > 0 {
				down(n, at, pick(30, 90))
			}
			at += pick(80, 160)
		}
		looks(pick(0, 3), 20, 300)
		if pick(0, 1) == 1 {
			add(claim(from+pick(900, 1800), "kabir", pick(1, 3)))
		}
	case "second-buyer":
		add(claim(from+pick(0, 300), "asha", pick(1, 3)))
		if pick(0, 3) > 0 {
			add(claim(from+pick(0, 900), "kabir", pick(1, 3)))
		}
		looks(pick(0, 2), 0, 900)
		if pick(0, 1) == 1 {
			down(second, from+pick(0, 500), pick(100, 600))
		}
	case "lagging-replica":
		r.SnapshotEvery = pick(1, 4)
		down(third, from-pick(20, 60), pick(300, 900))
		add(claim(from+pick(0, 200), "asha", first))
		looks(pick(0, 4), 50, 500)
		add(Action{ID: "elect-late", At: from + pick(900, 1300), Kind: "campaign", Node: []int{second, third}[pick(0, 1)]})
		add(claim(from+pick(1300, 1700), "kabir", pick(1, 3)))
	case "disk-failure":
		r.Schema = RecipeSchema2
		if pick(0, 3) > 0 {
			down(third, from-pick(20, 60), pick(400, 700))
		}
		add(Action{ID: "disk", At: from + pick(-10, 60), Kind: "fail-disk", Node: second})
		add(claim(from+pick(20, 80), "asha", first))
		add(Action{ID: "reboot", At: from + pick(200, 380), Kind: "reboot", Node: second})
		if pick(0, 3) > 0 {
			down(first, from+pick(240, 380), pick(600, 1100))
		}
		looks(pick(0, 2), 100, 900)
		add(claim(from+pick(900, 1500), "kabir", pick(1, 3)))
	case "leader-change":
		add(Action{ID: "split-all", At: from, Kind: "partition", Groups: [][]int{{1}, {2}, {3}}}, Action{ID: "heal", At: from + pick(300, 900), Kind: "heal"})
		add(claim(from+pick(0, 900), "asha", pick(1, 3)))
		add(claim(from+pick(0, 1500), "kabir", pick(1, 3)))
		looks(pick(0, 2), 0, 1200)
	}
	add(read(2600, "final-read", "mira", pick(1, 3)))
	r.Expect = Expect{Deadline: 3300, Resolve: []string{"req-asha", "final-read"}, Confirmed: 1, FinalRead: "final-read", Converge: true}
	for _, a := range r.Actions {
		if a.ID == "claim-kabir" {
			r.Expect = bothClaims(3300)
		}
	}
	sort.SliceStable(r.Actions, func(i, j int) bool { return r.Actions[i].At < r.Actions[j].At })
	return r
}
