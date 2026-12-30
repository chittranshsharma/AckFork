package history

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Parse reads a JSONL history: one envelope, then invoke, observe and edge
// records, then an optional end record. Input is untrusted.
func Parse(r io.Reader) (*File, error) {
	f := &File{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 4096), MaxLine)
	n := 0
	fail := func(code, format string, a ...any) error {
		return &InputError{Line: n, Code: code, Msg: fmt.Sprintf(format, a...)}
	}
	for sc.Scan() {
		n++
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if f.Ended {
			return nil, fail("invalid", "records after the end record")
		}
		if err := CheckShape(line, 4); err != nil {
			return nil, fail("invalid", "%v", err)
		}
		var head struct {
			Type   string `json:"type"`
			Schema string `json:"schema"`
		}
		if err := json.Unmarshal(line, &head); err != nil {
			return nil, fail("invalid", "%v", err)
		}
		if f.Envelope.Type == "" {
			if head.Type != "envelope" {
				return nil, fail("invalid", "first record must be the envelope")
			}
			if head.Schema != Schema {
				return nil, fail("unsupported", "schema %q, this build reads %q", head.Schema, Schema)
			}
			f.Envelope.Contract.Capacity = 1 // a file may leave it out
			if err := strict(line, &f.Envelope); err != nil {
				return nil, fail("invalid", "%v", err)
			}
			if e := f.Envelope.check(); e != nil {
				return nil, fail(e.Code, "%s", e.Msg)
			}
			continue
		}
		switch head.Type {
		case "invoke", "observe":
			var row Row
			if err := strict(line, &row); err != nil {
				return nil, fail("invalid", "%v", err)
			}
			if len(f.Rows) >= MaxRows {
				return nil, fail("unsupported", "more than %d records", MaxRows)
			}
			f.Rows = append(f.Rows, row)
		case "edge":
			var e struct {
				Type string `json:"type"`
				Edge
			}
			if err := strict(line, &e); err != nil {
				return nil, fail("invalid", "%v", err)
			}
			if len(f.Edges) >= MaxRows {
				return nil, fail("unsupported", "more than %d edges", MaxRows)
			}
			f.Edges = append(f.Edges, e.Edge)
		case "end":
			var e struct {
				Type  string `json:"type"`
				Count int    `json:"count"`
			}
			if err := strict(line, &e); err != nil {
				return nil, fail("invalid", "%v", err)
			}
			f.Ended, f.EndCount = true, e.Count
		default:
			return nil, fail("invalid", "unknown record type %q", head.Type)
		}
	}
	if err := sc.Err(); err != nil {
		n++
		if errors.Is(err, bufio.ErrTooLong) {
			return nil, fail("invalid", "line longer than %d bytes", MaxLine)
		}
		return nil, err
	}
	if f.Envelope.Type == "" {
		return nil, fail("invalid", "no envelope")
	}
	if e := f.Validate(); e != nil {
		return nil, e
	}
	return f, nil
}

// Encode writes the canonical JSONL form.
func Encode(w io.Writer, f *File) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(f.Envelope); err != nil {
		return err
	}
	for _, r := range f.Rows {
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	for _, e := range f.Edges {
		if err := enc.Encode(struct {
			Type string `json:"type"`
			Edge
		}{"edge", e}); err != nil {
			return err
		}
	}
	if !f.Ended {
		return nil
	}
	return enc.Encode(struct {
		Type  string `json:"type"`
		Count int    `json:"count"`
	}{"end", f.EndCount})
}

func strict(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(v)
}

// half finds an escaped surrogate without its partner. encoding/json reads it as
// the replacement character, so two different files would give one value.
func half(b []byte) bool {
	unit := func(i int) uint64 {
		if i+6 > len(b) || b[i] != '\\' || b[i+1] != 'u' {
			return 0
		}
		n, _ := strconv.ParseUint(string(b[i+2:i+6]), 16, 16)
		return n
	}
	for i := 0; i < len(b); i++ {
		if b[i] != '\\' {
			continue
		}
		switch n := unit(i); {
		case n >= 0xd800 && n < 0xdc00:
			if m := unit(i + 6); m < 0xdc00 || m > 0xdfff {
				return true
			}
			i += 11
		case n >= 0xdc00 && n < 0xe000:
			return true
		default:
			i++ // the escaped character
		}
	}
	return false
}

// CheckShape rejects what encoding/json would silently accept: invalid UTF-8,
// duplicate keys, trailing values and nesting deeper than the format needs.
func CheckShape(b []byte, depth int) error {
	if !utf8.Valid(b) {
		return errors.New("not valid UTF-8")
	}
	if half(b) {
		return errors.New("half of a surrogate pair")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	type frame struct {
		keys map[string]bool // nil inside an array
		key  bool            // the next token is a key
	}
	var st []frame
	for {
		t, err := d.Token()
		if err == io.EOF {
			if len(st) > 0 {
				return io.ErrUnexpectedEOF
			}
			return nil
		}
		if err != nil {
			return err
		}
		top := len(st) - 1
		if s, ok := t.(string); ok && top >= 0 && st[top].key {
			// encoding/json matches field names in any case, so "Owner" would replace "owner".
			fold := strings.ToLower(s)
			if st[top].keys[fold] || strings.ContainsFunc(s, func(r rune) bool { return r > unicode.MaxASCII }) {
				return fmt.Errorf("duplicate or unreadable key %q", s)
			}
			st[top].keys[fold], st[top].key = true, false
			continue
		}
		switch t {
		case json.Delim('{'), json.Delim('['):
			if len(st) >= depth {
				return errors.New("nested too deeply")
			}
			if t == json.Delim('{') {
				st = append(st, frame{keys: map[string]bool{}, key: true})
			} else {
				st = append(st, frame{})
			}
			continue
		case json.Delim('}'), json.Delim(']'):
			st = st[:top]
			top--
		}
		if top >= 0 && st[top].keys != nil {
			st[top].key = true
		}
		if top < 0 && d.More() {
			return errors.New("more than one value on the line")
		}
	}
}

func (e *Envelope) check() *InputError {
	bad := func(code, format string, a ...any) *InputError {
		return &InputError{Line: 1, Code: code, Msg: fmt.Sprintf(format, a...)}
	}
	c := e.Contract
	switch {
	case e.Type != "envelope":
		return bad("invalid", "missing envelope")
	case e.Schema != Schema:
		return bad("unsupported", "schema %q, this build reads %q", e.Schema, Schema)
	case c.ID != ContractID:
		return bad("unsupported", "contract %q, this build judges %q", c.ID, ContractID)
	case c.Release || c.Transfer || c.Expiry:
		return bad("unsupported", "release, transfer and expiry are outside %s", ContractID)
	case c.Capacity != 1:
		return bad("unsupported", "capacity %d is outside %s", c.Capacity, ContractID)
	case c.Initial != "free":
		return bad("unsupported", "initial state must be declared free")
	case !name(c.Resource):
		return bad("invalid", "contract needs a resource name")
	case !name(e.Experiment):
		return bad("invalid", "envelope needs an experiment ID")
	case e.Provenance.Kind != "synthetic" && e.Provenance.Kind != "test-recording" && e.Provenance.Kind != "lab":
		return bad("invalid", "provenance kind must be synthetic, test-recording or lab")
	case e.Ordering.Source != OrderRecorder && e.Ordering.Source != OrderEdges && e.Ordering.Source != OrderNone:
		return bad("unsupported", "ordering source %q", e.Ordering.Source)
	}
	return nil
}

func name(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

func terminal(result string) bool {
	switch result {
	case "confirmed", "occupied", "conflict", "free", "owned":
		return true
	}
	return false
}

// Validate checks record shape and identity. Missing records are not an error
// here. Audit reports those as gaps.
func (f *File) Validate() error {
	if e := f.Envelope.check(); e != nil {
		return e
	}
	bad := func(i int, code, format string, a ...any) error {
		return &InputError{Line: i + 2, Code: code, Msg: fmt.Sprintf(format, a...)}
	}
	recorder := f.Envelope.Ordering.Source == OrderRecorder
	ids, ords, inv := map[string]bool{}, map[int64]bool{}, map[string]Row{}
	for i, r := range f.Rows {
		if !name(r.ID) || !name(r.Request) || !name(r.Attempt) {
			return bad(i, "invalid", "record needs printable id, request and attempt")
		}
		if ids[r.ID] {
			return bad(i, "invalid", "record ID %q used twice", r.ID)
		}
		ids[r.ID] = true
		if recorder {
			if r.Ord <= 0 || ords[r.Ord] {
				return bad(i, "invalid", "recorder ordinal %d is missing or repeated", r.Ord)
			}
			ords[r.Ord] = true
		}
		switch r.Type {
		case "invoke":
			switch {
			case !name(r.Client) || !name(r.Resource):
				return bad(i, "invalid", "invocation needs a client and a resource")
			case r.Resource != f.Envelope.Contract.Resource:
				return bad(i, "unsupported", "one resource per case, got %q", r.Resource)
			case r.Op != "reserve" && r.Op != "read":
				return bad(i, "unsupported", "operation %q", r.Op)
			case r.Op == "reserve" && !name(r.Buyer):
				return bad(i, "invalid", "reserve needs a buyer")
			case r.Op == "read" && r.Buyer != "":
				return bad(i, "invalid", "read carries a buyer")
			case r.Result != "" || r.Owner != "" || r.Receipt != "":
				return bad(i, "invalid", "invocation carries a result")
			}
			if _, dup := inv[r.Attempt]; dup {
				return bad(i, "invalid", "attempt %q invoked twice", r.Attempt)
			}
			inv[r.Attempt] = r
		case "observe":
			if r.Op != "" || r.Resource != "" || r.Buyer != "" {
				return bad(i, "invalid", "observation repeats invocation fields")
			}
			switch r.Result {
			case "confirmed":
				if !name(r.Owner) || !name(r.Receipt) {
					return bad(i, "invalid", "confirmed needs an owner and a receipt")
				}
			case "owned":
				if !name(r.Owner) {
					return bad(i, "invalid", "owned needs an owner")
				}
			case "occupied", "conflict", "free", "timeout", "retry", "queued", "pending":
			default:
				return bad(i, "invalid", "unknown result %q", r.Result)
			}
			if r.Receipt != "" && r.Result != "confirmed" {
				return bad(i, "invalid", "only confirmed carries a receipt")
			}
			if r.Owner != "" && (r.Result == "free" || !terminal(r.Result) || r.Result == "conflict") {
				return bad(i, "invalid", "%s carries an owner", r.Result)
			}
		default:
			return bad(i, "invalid", "unknown record type %q", r.Type)
		}
	}
	for i, r := range f.Rows {
		c, ok := inv[r.Attempt]
		if r.Type != "observe" || !ok {
			continue
		}
		readResult := r.Result == "free" || r.Result == "owned"
		switch {
		case c.Request != r.Request:
			return bad(i, "invalid", "observation of %q names request %q, the call was %q", r.Attempt, r.Request, c.Request)
		case recorder && r.Ord < c.Ord:
			return bad(i, "invalid", "observation %q precedes its invocation", r.ID)
		case terminal(r.Result) && readResult != (c.Op == "read"):
			return bad(i, "invalid", "%s is not an answer to %s", r.Result, c.Op)
		}
	}
	if len(f.Edges) > 0 && f.Envelope.Ordering.Source != OrderEdges {
		return bad(len(f.Rows), "invalid", "edges need ordering source %q", OrderEdges)
	}
	for i, e := range f.Edges {
		if !ids[e.Before] || !ids[e.After] || e.Before == e.After {
			return bad(len(f.Rows)+i, "invalid", "edge names an unknown record")
		}
	}
	if f.Envelope.Ordering.Source == OrderEdges && f.cyclic() {
		return bad(len(f.Rows), "invalid", "declared edges form a cycle")
	}
	return nil
}
