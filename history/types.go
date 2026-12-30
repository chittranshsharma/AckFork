// Package history judges client-visible one-shot claim histories.
//
// It imports nothing from the consensus engine or the simulator. Its only inputs
// are what clients sent and what clients saw.
package history

import "fmt"

const (
	Schema        = "ackfork.history/v1"
	ReportSchema  = "ackfork.audit/v1"
	ContractID    = "one-shot-claim/v1"
	OrderRecorder = "single-monotonic-recorder"
	OrderEdges    = "declared-edges"
	OrderNone     = "none"

	MaxLine = 16 << 10
	MaxRows = 5000
)

// Contract describes the only semantics v1 supports: one item, initially free,
// permanently owned by the first successful claim.
type Contract struct {
	ID       string `json:"id"`
	Resource string `json:"resource"`
	Initial  string `json:"initial"`
	Release  bool   `json:"release,omitempty"`
	Transfer bool   `json:"transfer,omitempty"`
	Expiry   bool   `json:"expiry,omitempty"`
	Capacity int    `json:"capacity,omitempty"`
}

// OneShot returns the v1 contract for a resource.
func OneShot(resource string) Contract {
	return Contract{ID: ContractID, Resource: resource, Initial: "free", Capacity: 1}
}

type Provenance struct {
	Kind   string `json:"kind"` // synthetic | test-recording | lab
	Source string `json:"source"`
}

type Ordering struct {
	Source string `json:"source"`
}

type Window struct {
	Complete    bool `json:"complete"`
	ClosedWorld bool `json:"closedWorld"`
}

type Envelope struct {
	Type       string     `json:"type"`
	Schema     string     `json:"schema"`
	Experiment string     `json:"experiment"`
	Contract   Contract   `json:"contract"`
	Provenance Provenance `json:"provenance"`
	Ordering   Ordering   `json:"ordering"`
	Window     Window     `json:"window"`
}

// Row is one client-side record: an invocation leaving the client, or an
// observation arriving at it.
type Row struct {
	Type     string `json:"type"`
	ID       string `json:"id"`
	Ord      int64  `json:"ord,omitempty"`
	Client   string `json:"client,omitempty"`
	Op       string `json:"op,omitempty"`
	Resource string `json:"resource,omitempty"`
	Buyer    string `json:"buyer,omitempty"`
	Request  string `json:"request"`
	Attempt  string `json:"attempt"`
	Result   string `json:"result,omitempty"`
	Owner    string `json:"owner,omitempty"`
	Receipt  string `json:"receipt,omitempty"`
}

// Edge is a declared causal fact: record Before happened before record After.
type Edge struct {
	Before string `json:"before"`
	After  string `json:"after"`
}

type File struct {
	Envelope Envelope `json:"envelope"`
	Rows     []Row    `json:"rows"`
	Edges    []Edge   `json:"edges,omitempty"`
	Ended    bool     `json:"ended"`
	EndCount int      `json:"endCount"`
}

type Verdict string

const (
	Legal        Verdict = "legal"
	Violated     Verdict = "violated"
	Inconclusive Verdict = "inconclusive"
)

type Finding struct {
	Rule     string   `json:"rule"`
	Breaks   bool     `json:"breaks"` // false for a flag that does not break the contract
	Records  []string `json:"records"`
	Requests []string `json:"requests,omitempty"`
	Text     string   `json:"text"`
	Assumes  string   `json:"assumes,omitempty"`
}

type Gap struct {
	Records []string `json:"records,omitempty"`
	Text    string   `json:"text"`
}

// Attempt is one transport attempt. Conflicting replies stay visible here even
// after attempts are grouped into a logical operation.
type Attempt struct {
	InvocationOrdinal int64    `json:"-"` // sort external recordings independently of line order
	Client            string   `json:"-"` // from the invocation, used to cross-check external schedules
	ID                string   `json:"id"`
	Request           string   `json:"request"`
	Op                string   `json:"op"`
	Buyer             string   `json:"buyer,omitempty"`
	Invoked           string   `json:"invoked,omitempty"`
	Observed          []string `json:"observed"`
	Results           []string `json:"results"`
}

type Operation struct {
	ID       string   `json:"id"`
	Kind     string   `json:"kind"`
	Request  string   `json:"request"`
	Buyer    string   `json:"buyer,omitempty"`
	Result   string   `json:"result"` // "unresolved" while no terminal reply was seen
	Owner    string   `json:"owner,omitempty"`
	Receipt  string   `json:"receipt,omitempty"`
	Attempts []string `json:"attempts"`
	Call     int64    `json:"call,omitempty"`
	Return   int64    `json:"return,omitempty"`
}

type CheckerInfo struct {
	Engines    []string `json:"engines"`
	Operations int      `json:"operations"`
	Note       string   `json:"note,omitempty"`
}

type Report struct {
	Schema     string      `json:"schema"`
	Status     string      `json:"status"` // legal | violation | inconclusive | invalid | unsupported | tool-error
	Experiment string      `json:"experiment,omitempty"`
	Resource   string      `json:"resource,omitempty"`
	Contract   Verdict     `json:"contract"`
	Completion string      `json:"completion"` // resolved | unresolved
	Evidence   string      `json:"evidence"`   // complete | partial | invalid | unsupported
	Findings   []Finding   `json:"findings"`
	Gaps       []Gap       `json:"gaps"`
	Unresolved []string    `json:"unresolved"`
	Attempts   []Attempt   `json:"attempts"`
	Operations []Operation `json:"operations"`
	Witness    []string    `json:"witness,omitempty"` // a legal order of operation IDs
	Checker    CheckerInfo `json:"checker"`
	Error      string      `json:"error,omitempty"`
}

// InputError reports a rejected file. Code is "invalid" or "unsupported".
type InputError struct {
	Line int
	Code string
	Msg  string
}

func (e *InputError) Error() string { return fmt.Sprintf("line %d: %s: %s", e.Line, e.Code, e.Msg) }
