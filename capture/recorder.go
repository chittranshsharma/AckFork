// Package capture records what clients of your own service sent and saw.
//
// Use one Recorder per test process. Its mutex-guarded counter is the trusted
// order. Call Invoke just before sending and Observe just after a reply arrives
// (or after giving up), on the client side of the connection.
package capture

import (
	"fmt"
	"io"
	"sync"

	"ackfork/history"
)

type Recorder struct {
	mu       sync.Mutex
	f        history.File
	attempts map[string]int
}

func NewRecorder(experiment, resource, source string) *Recorder {
	return &Recorder{attempts: map[string]int{}, f: history.File{Envelope: history.Envelope{
		Type: "envelope", Schema: history.Schema, Experiment: experiment, Contract: history.OneShot(resource),
		Provenance: history.Provenance{Kind: "test-recording", Source: source},
		Ordering:   history.Ordering{Source: history.OrderRecorder},
		Window:     history.Window{Complete: true, ClosedWorld: true},
	}}}
}

// Call is one transport attempt waiting for its outcome.
type Call struct {
	r                *Recorder
	request, attempt string
}

func (r *Recorder) append(row history.Row) {
	row.Ord = int64(len(r.f.Rows) + 1)
	row.ID = fmt.Sprintf("o%d", row.Ord)
	r.f.Rows = append(r.f.Rows, row)
}

// Reserve records a claim leaving the client. Repeating a request ID records a retry.
func (r *Recorder) Reserve(client, buyer, request string) *Call {
	return r.invoke(history.Row{Type: "invoke", Client: client, Op: "reserve", Buyer: buyer, Request: request})
}

func (r *Recorder) Read(client, request string) *Call {
	return r.invoke(history.Row{Type: "invoke", Client: client, Op: "read", Request: request})
}

func (r *Recorder) invoke(row history.Row) *Call {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attempts[row.Request]++
	row.Resource = r.f.Envelope.Contract.Resource
	row.Attempt = fmt.Sprintf("%s#%d", row.Request, r.attempts[row.Request])
	r.append(row)
	return &Call{r, row.Request, row.Attempt}
}

// Observe records what reached the client. Result is one of confirmed, occupied,
// conflict, free, owned, retry, queued, timeout, or pending for a call still open
// when the recording ends.
func (c *Call) Observe(result, owner, receipt string) {
	c.r.mu.Lock()
	defer c.r.mu.Unlock()
	c.r.append(history.Row{Type: "observe", Request: c.request, Attempt: c.attempt, Result: result, Owner: owner, Receipt: receipt})
}

// File closes the recording and returns it.
func (r *Recorder) File() *history.File {
	r.mu.Lock()
	defer r.mu.Unlock()
	f := r.f
	f.Rows = append([]history.Row(nil), r.f.Rows...)
	f.Ended, f.EndCount = true, len(f.Rows)
	return &f
}

func (r *Recorder) Write(w io.Writer) error { return history.Encode(w, r.File()) }
