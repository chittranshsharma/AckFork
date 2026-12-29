package lab

import (
	"encoding/json"
	"math/rand"
	"reflect"
	"sync"
	"testing"

	"ackfork/raft"
)

// anyAction draws one valid action of a kind.
func anyAction(r *rand.Rand, id, kind string, at, nodes int) Action {
	n := 1 + r.Intn(nodes)
	a := Action{ID: id, At: at, Kind: kind}
	switch kind {
	case "request":
		a.Node, a.Client, a.Request, a.Op = n, id, id, "read"
		if r.Intn(2) == 0 {
			a.Op, a.Buyer = "reserve", id
		}
	case "partition":
		a.Groups = [][]int{{}, {}}
		for i := 1; i <= nodes; i++ {
			g := r.Intn(2)
			a.Groups[g] = append(a.Groups[g], i)
		}
	case "lose":
		a.From, a.To, a.Nth = n, n%nodes+1, 1+r.Intn(60)
	case "crash":
		a.Node, a.Point = n, []string{"", "before-flush", "after-flush", "after-apply", "before-snapshot-flush", "after-snapshot-flush"}[r.Intn(6)]
	case "restart", "campaign", "compact":
		a.Node = n
	case "drop-replies":
		a.Node, a.Duration = n, 1+r.Intn(500)
	case "degrade":
		a.From, a.To, a.Duration, a.Loss, a.Dup, a.Extra = r.Intn(nodes+1), r.Intn(nodes+1), 1+r.Intn(900), r.Intn(500), r.Intn(500), r.Intn(200)
	}
	return a
}

var allKinds = []string{"request", "partition", "heal", "lose", "crash", "restart", "campaign", "compact", "drop-replies", "degrade"}

func anyRecipe(r *rand.Rand, seed int64) Recipe {
	c := base("any", "", seed)
	c.Nodes, c.Horizon = 3+2*r.Intn(2), 1500
	c.Flush, c.Apply, c.SnapshotEvery, c.MinDelay = r.Intn(3)*r.Intn(60), r.Intn(3)*r.Intn(60), r.Intn(4), 1
	c.MaxDelay = 1 + r.Intn(60)
	c.Retry = Retry{Timeout: 50 + r.Intn(900), Backoff: r.Intn(50), MaxAttempts: 1 + r.Intn(8)}
	c.Expect = Expect{Deadline: 1400, Resolve: []string{}}
	for i := 0; i < 4+r.Intn(20); i++ {
		c.Actions = append(c.Actions, anyAction(r, "p"+string(rune('a'+i)), allKinds[r.Intn(len(allKinds))], r.Intn(1500), c.Nodes))
	}
	return c
}

func TestForkKeepsThePrefixForEveryAction(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	bad, viol := 0, 0
	for seed := int64(1); seed <= 600; seed++ {
		c := anyRecipe(r, seed)
		parent, err := Run(c, Safe{})
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		if len(parent.Violations) > 0 {
			if viol++; viol < 4 {
				b, _ := json.Marshal(c)
				t.Errorf("seed %d false violation %+v\n%s", seed, parent.Violations, b)
			}
		}
		at := r.Intn(c.Horizon - 1)
		child, err := Fork(parent, at, []Action{anyAction(r, "future", allKinds[int(seed)%len(allKinds)], at+1+r.Intn(c.Horizon-at-1), c.Nodes)})
		if err != nil {
			t.Fatal(err)
		}
		got, err := Run(child, Safe{})
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < len(parent.Events) && parent.Events[i].At <= at; i++ {
			if i >= len(got.Events) || !reflect.DeepEqual(parent.Events[i], got.Events[i]) {
				if bad++; bad < 4 {
					t.Errorf("seed %d fork at %d with %s: parent event %d %s at %d is not in the child", seed, at, child.Actions[len(child.Actions)-1].Kind, i+1, parent.Events[i].Kind, parent.Events[i].At)
				}
				break
			}
		}
	}
	t.Logf("%d broken prefixes, %d with violations", bad, viol)
}

func TestClonesAreIndependent(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	for seed := int64(1); seed <= 400; seed++ {
		c := anyRecipe(r, seed)
		want, _ := Run(c, Safe{})
		s, _ := NewSim(c, Safe{}, Options{})
		stop := r.Intn(200)
		for i := 0; i < stop && s.Step(); i++ {
		}
		var wg sync.WaitGroup
		for k := 0; k < 4; k++ {
			x := s.Clone()
			if k > 1 { // a clone with a different future must not leak into the others
				x.r.Seed += int64(k)
				x.hosts[1].raft, _ = raft.Step(x.hosts[1].raft, raft.Input{Kind: "campaign"})
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				got, err := x.Finish()
				if k <= 1 && (err != nil || got.Digest != want.Digest) {
					t.Errorf("seed %d clone %d differs", seed, k)
				}
			}()
		}
		wg.Wait()
		if got, _ := s.Finish(); got.Digest != want.Digest {
			t.Errorf("seed %d original differs", seed)
		}
	}
}

// A call still open when recording stops is reported at the tick of the last
// event, not at the horizon, so it lands inside the prefix of a later fork.
func TestForkAfterTheLastEventKeepsThePrefix(t *testing.T) {
	c, _ := Scenario("no-fault")
	c.Retry.Timeout = 5000
	c.Actions = []Action{{ID: "c1", At: 300, Kind: "crash", Node: 1}, {ID: "c2", At: 300, Kind: "crash", Node: 2}, {ID: "c3", At: 300, Kind: "crash", Node: 3}, claim(310, "asha", 1)}
	c.Expect = Expect{Deadline: 1900, Resolve: []string{"req-asha"}}
	parent, err := Run(c, Safe{})
	if err != nil {
		t.Fatal(err)
	}
	child, err := Fork(parent, 1000, []Action{{ID: "r1", At: 1100, Kind: "restart", Node: 1}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := Run(child, Safe{})
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range parent.Events {
		if e.At <= 1000 && !reflect.DeepEqual(e, got.Events[i]) {
			t.Fatalf("event %d: parent %s at %d, child %s at %d", i+1, e.Kind, e.At, got.Events[i].Kind, got.Events[i].At)
		}
	}
}
