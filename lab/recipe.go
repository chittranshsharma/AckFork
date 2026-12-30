// Package lab runs the consensus engine under one deterministic scheduler with
// a simulated clock, network, disk and clients. A Recipe is the input. A Trace
// is what happened.
package lab

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"sort"
)

const (
	RecipeSchema = "ackfork.recipe/v1"
	// RecipeSchema2 adds branch points. A recipe without any stays at v1, so its
	// bytes and its digest are what they always were.
	RecipeSchema2 = "ackfork.recipe/v2"
	MaxCuts       = 16
	MaxEdits      = 32

	MaxHorizon = 20000
	MaxActions = 200
	MaxEvents  = 40000
	MaxCells   = 400000 // log cells over all recorded views
	MaxRecipe  = 256 << 10
)

// Recipe is the complete external input of a run. Ticks are virtual milliseconds.
type Recipe struct {
	Schema        string   `json:"schema"`
	Name          string   `json:"name"`
	Note          string   `json:"note,omitempty"`
	Seed          int64    `json:"seed"`
	Nodes         int      `json:"nodes"`
	Resource      string   `json:"resource"`
	Horizon       int      `json:"horizon"`
	MinDelay      int      `json:"minDelay"`
	MaxDelay      int      `json:"maxDelay"`
	Flush         int      `json:"flush"`                   // ticks for a disk flush
	Apply         int      `json:"apply"`                   // ticks between commit and apply
	SnapshotEvery int      `json:"snapshotEvery,omitempty"` // compact after this many applied entries
	Retry         Retry    `json:"retry"`
	Actions       []Action `json:"actions"`
	Expect        Expect   `json:"expect"`
	Cuts          []Cut    `json:"cuts,omitempty"`
	Parent        *Parent  `json:"parent,omitempty"`
}

// Retry is the fixed client policy: wait, then ask the next node, or the leader
// a node pointed to, with the same request ID.
type Retry struct {
	Timeout     int `json:"timeout"`
	Backoff     int `json:"backoff"`
	MaxAttempts int `json:"maxAttempts"`
}

// Action is one external input at an absolute tick.
type Action struct {
	ID       string  `json:"id"`
	At       int     `json:"at"`
	Kind     string  `json:"kind"`
	Node     int     `json:"node,omitempty"`     // request, crash, restart, campaign, compact, drop-replies
	Groups   [][]int `json:"groups,omitempty"`   // partition
	From     int     `json:"from,omitempty"`     // degrade: 0 is any
	To       int     `json:"to,omitempty"`       // degrade: 0 is any
	Duration int     `json:"duration,omitempty"` // degrade, drop-replies
	Loss     int     `json:"loss,omitempty"`     // degrade: per mille
	Dup      int     `json:"dup,omitempty"`      // degrade: per mille
	Extra    int     `json:"extra,omitempty"`    // degrade: up to this many extra ticks, which also reorders
	Nth      int     `json:"nth,omitempty"`      // lose: which message on the link, counted from the start
	Point    string  `json:"point,omitempty"`    // crash: wait for this durable boundary
	Client   string  `json:"client,omitempty"`   // request
	Op       string  `json:"op,omitempty"`       // request
	Buyer    string  `json:"buyer,omitempty"`    // request
	Request  string  `json:"request,omitempty"`  // request
}

// Expect lists what a useful service must finish. It names no winner.
type Expect struct {
	Deadline  int      `json:"deadline"`
	Resolve   []string `json:"resolve"`             // logical requests that need a definitive answer
	Confirmed int      `json:"confirmed"`           // how many of those must be confirmed
	FinalRead string   `json:"finalRead,omitempty"` // a read that must name the confirmed buyer
	Converge  bool     `json:"converge,omitempty"`  // live replicas must agree at the end
}

// Parent locates the event a forked recipe departs from.
type Parent struct {
	Digest string `json:"digest"`
	At     int    `json:"at"`
	Seq    int    `json:"seq,omitempty"`  // a branch between two events: the event chosen in the parent
	Side   string `json:"side,omitempty"` // before or after it
	Event  string `json:"event,omitempty"`
}

// Cut changes a run at one exact point. Unit counts the work done before it, so
// the point is found again without the parent. Events and Prefix describe what
// was recorded up to there. If they do not match, the cut is skipped and the run
// says so, because the change would mean something else.
type Cut struct {
	Unit   int      `json:"unit"`
	Events int      `json:"events"`
	Prefix string   `json:"prefix"`
	At     int      `json:"at"`
	Edits  []Edit   `json:"edits,omitempty"` // to work that is already under way
	Do     []Action `json:"do,omitempty"`    // inputs at this instant, after the edits
}

// Edit changes one pending item. Item is a Pending ID.
type Edit struct {
	Op    string `json:"op"` // now | hold | lose
	Item  string `json:"item"`
	Until int    `json:"until,omitempty"` // hold: the new tick
}

var crashPoints = map[string]bool{"": true, "before-flush": true, "after-flush": true, "after-apply": true, "before-snapshot-flush": true, "after-snapshot-flush": true}

// newKinds came with recipe schema 2.
var newKinds = map[string]bool{"fail-disk": true, "slow-replies": true, "reboot": true}

var hash = regexp.MustCompile(`^[0-9a-f]{32}$`)

var label = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._/#+-]{0,63}$`)

// DecodeRecipe reads an untrusted recipe strictly.
func DecodeRecipe(b []byte) (Recipe, error) {
	var r Recipe
	if len(b) > MaxRecipe {
		return r, fmt.Errorf("recipe larger than %d bytes", MaxRecipe)
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&r); err != nil {
		return r, fmt.Errorf("recipe: %w", err)
	}
	if _, err := d.Token(); err != io.EOF {
		return r, fmt.Errorf("recipe: trailing data")
	}
	if r.Actions == nil {
		r.Actions = []Action{} // readers of the JSON expect a list
	}
	return r, r.Validate()
}

func (r *Recipe) Validate() error {
	in := func(v, lo, hi int) bool { return v >= lo && v <= hi }
	switch {
	case r.Schema != RecipeSchema && r.Schema != RecipeSchema2:
		return fmt.Errorf("recipe schema %q, this build runs %q and %q", r.Schema, RecipeSchema, RecipeSchema2)
	case r.Schema == RecipeSchema && len(r.Cuts) > 0:
		return fmt.Errorf("branch points need recipe schema %q", RecipeSchema2)
	case r.Schema == RecipeSchema && slices.ContainsFunc(r.Actions, func(a Action) bool { return newKinds[a.Kind] }):
		return fmt.Errorf("fail-disk, slow-replies and reboot need recipe schema %q", RecipeSchema2)
	case len(r.Cuts) > MaxCuts:
		return fmt.Errorf("more than %d branch points", MaxCuts)
	case !label.MatchString(r.Name) || !label.MatchString(r.Resource):
		return fmt.Errorf("recipe needs a plain name and resource")
	case len(r.Note) > 500:
		return fmt.Errorf("note longer than 500 bytes")
	case r.Nodes != 3 && r.Nodes != 5:
		return fmt.Errorf("nodes must be 3 or 5")
	case r.Seed < 0 || r.Seed > 1<<53:
		return fmt.Errorf("seed out of range")
	case !in(r.Horizon, 1, MaxHorizon):
		return fmt.Errorf("horizon must be 1 to %d", MaxHorizon)
	case !in(r.MinDelay, 1, r.MaxDelay) || !in(r.MaxDelay, 1, 1000):
		return fmt.Errorf("network delay out of range")
	case !in(r.Flush, 0, 200) || !in(r.Apply, 0, 200) || !in(r.SnapshotEvery, 0, 1000):
		return fmt.Errorf("flush, apply or snapshotEvery out of range")
	case !in(r.Retry.Timeout, 1, MaxHorizon) || !in(r.Retry.Backoff, 0, MaxHorizon) || !in(r.Retry.MaxAttempts, 1, 50):
		return fmt.Errorf("retry policy out of range")
	case len(r.Actions) > MaxActions:
		return fmt.Errorf("more than %d actions", MaxActions)
	case !in(r.Expect.Deadline, 0, r.Horizon):
		return fmt.Errorf("deadline is beyond the horizon")
	}
	all := append([]Action(nil), r.Actions...)
	for i, c := range r.Cuts {
		bad := func(why string) error { return fmt.Errorf("branch point %d: %s", i+1, why) }
		if c.Unit < 0 || i > 0 && c.Unit <= r.Cuts[i-1].Unit || !in(c.Events, 1, 2*MaxEvents) || !in(c.At, 0, r.Horizon) || !hash.MatchString(c.Prefix) {
			return bad("position is out of range or out of order")
		}
		if len(c.Edits) > MaxEdits {
			return bad("too many edits")
		}
		for _, e := range c.Edits {
			if e.Item == "" || len(e.Item) > 160 || e.Op != "now" && e.Op != "hold" && e.Op != "lose" || (e.Op == "hold") != (e.Until != 0) || e.Op == "hold" && !in(e.Until, c.At+1, r.Horizon) {
				return bad("an edit is now, lose, or hold until a later tick, on a named item")
			}
		}
		for _, a := range c.Do {
			if a.At != c.At {
				return bad("inputs here happen at tick " + fmt.Sprint(c.At))
			}
		}
		all = append(all, c.Do...)
	}
	if len(all) > MaxActions {
		return fmt.Errorf("more than %d actions", MaxActions)
	}
	ids, reqs := map[string]bool{}, map[string]bool{}
	for _, a := range all {
		bad := func(why string) error { return fmt.Errorf("action %q: %s", a.ID, why) }
		if !label.MatchString(a.ID) || ids[a.ID] {
			return bad("needs a unique plain ID")
		}
		ids[a.ID] = true
		if !in(a.At, 0, r.Horizon) {
			return bad("tick out of range")
		}
		node := in(a.Node, 1, r.Nodes)
		switch a.Kind {
		case "request":
			if !node || !label.MatchString(a.Client) || !label.MatchString(a.Request) || reqs[a.Request+"\x00"+a.Buyer] {
				return bad("request needs a node, a client and a request ID used once per buyer")
			}
			reqs[a.Request+"\x00"+a.Buyer] = true
			if a.Op == "reserve" && !label.MatchString(a.Buyer) || a.Op == "read" && a.Buyer != "" || a.Op != "reserve" && a.Op != "read" {
				return bad("op must be reserve with a buyer, or read without one")
			}
		case "partition":
			seen := 0
			for _, g := range a.Groups {
				for _, n := range g {
					if !in(n, 1, r.Nodes) || seen&(1<<n) != 0 {
						return bad("each node belongs to exactly one group")
					}
					seen |= 1 << n
				}
			}
			if len(a.Groups) < 2 || seen != 1<<(r.Nodes+1)-2 {
				return bad("groups must cover every node")
			}
		case "heal":
		case "lose":
			if !in(a.From, 1, r.Nodes) || !in(a.To, 1, r.Nodes) || a.From == a.To || !in(a.Nth, 1, MaxEvents) {
				return bad("needs a link and a message number")
			}
		case "crash":
			if !node || !crashPoints[a.Point] {
				return bad("crash needs a node and a known point")
			}
		case "restart", "campaign", "compact", "fail-disk", "reboot":
			if !node {
				return bad("needs a node")
			}
		case "drop-replies":
			if !node || !in(a.Duration, 1, MaxHorizon) {
				return bad("needs a node and a duration")
			}
		case "slow-replies":
			if !node || !in(a.Duration, 1, MaxHorizon) || !in(a.Extra, 1, MaxHorizon) {
				return bad("needs a node, a duration and extra ticks")
			}
		case "degrade":
			if !in(a.From, 0, r.Nodes) || !in(a.To, 0, r.Nodes) || !in(a.Duration, 1, MaxHorizon) || !in(a.Loss, 0, 1000) || !in(a.Dup, 0, 1000) || !in(a.Extra, 0, 2000) {
				return bad("degrade values out of range")
			}
		default:
			return bad(fmt.Sprintf("unknown kind %q", a.Kind))
		}
	}
	return nil
}

// ordered returns actions by tick, keeping the written order within a tick.
func (r *Recipe) ordered() []Action {
	as := append([]Action(nil), r.Actions...)
	sort.SliceStable(as, func(i, j int) bool { return as[i].At < as[j].At })
	return as
}

// Fork replaces everything the recipe does after a tick. The parent is not changed.
func Fork(parent *Trace, at int, future []Action) (Recipe, error) {
	r := parent.Recipe
	if len(r.Cuts) > 0 {
		return r, fmt.Errorf("this run already has a branch point between events. Branch it from an event instead")
	}
	if at < 0 || at >= r.Horizon {
		return r, fmt.Errorf("fork tick out of range")
	}
	r.Actions = []Action{}
	for _, a := range parent.Recipe.ordered() {
		if a.At <= at {
			r.Actions = append(r.Actions, a)
		}
	}
	for _, a := range future {
		if a.At <= at {
			return r, fmt.Errorf("action %q is not after the fork at tick %d", a.ID, at)
		}
		r.Actions = append(r.Actions, a)
		if newKinds[a.Kind] {
			r.Schema = RecipeSchema2
		}
	}
	r.Parent = &Parent{Digest: parent.Digest, At: at}
	return r, r.Validate()
}
