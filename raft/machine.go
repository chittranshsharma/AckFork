package raft

import (
	"fmt"
	"hash/fnv"
	"strings"
)

// Saved is the remembered answer to one request ID.
type Saved struct {
	Resource string  `json:"resource"`
	Buyer    string  `json:"buyer"`
	Out      Outcome `json:"out"`
}

// Machine is the replicated reservation store. Seats never become free again.
type Machine struct {
	Seats map[string]string `json:"seats"`
	Done  map[string]Saved  `json:"done"`
}

func (m Machine) clone() Machine {
	c := Machine{Seats: make(map[string]string, len(m.Seats)), Done: make(map[string]Saved, len(m.Done))}
	for k, v := range m.Seats {
		c.Seats[k] = v
	}
	for k, v := range m.Done {
		c.Done[k] = v
	}
	return c
}

// Receipt derives a stable receipt ID, so every replica names the same one.
func Receipt(c Command) string {
	h := fnv.New32a()
	fmt.Fprintf(h, "%q %q %q", c.Resource, c.Request, c.Buyer)
	return fmt.Sprintf("%s-%06X", c.Resource[strings.LastIndex(c.Resource, "/")+1:], h.Sum32()&0xffffff)
}

func (m *Machine) apply(c Command) Outcome {
	switch c.Kind {
	case "read":
		if o := m.Seats[c.Resource]; o != "" {
			return Outcome{Result: "owned", Owner: o}
		}
		return Outcome{Result: "free"}
	case "reserve":
		if d, ok := m.Done[c.Request]; ok {
			if d.Buyer != c.Buyer || d.Resource != c.Resource {
				return Outcome{Result: "conflict"}
			}
			return d.Out
		}
		out := Outcome{Result: "occupied", Owner: m.Seats[c.Resource]}
		if out.Owner == "" {
			m.Seats[c.Resource] = c.Buyer
			out = Outcome{Result: "confirmed", Owner: c.Buyer, Receipt: Receipt(c)}
		}
		m.Done[c.Request] = Saved{c.Resource, c.Buyer, out}
		return out
	}
	return Outcome{}
}
