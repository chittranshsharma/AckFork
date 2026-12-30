// Package evidence says what a result file is made of and how much of that was
// checked. It never sums the answers up into one word: intact records, a replay
// that agrees, a binary that can be rebuilt and a known publisher are separate
// claims, and each can be missing while the others hold.
package evidence

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"ackfork/external"
	"ackfork/history"
	"ackfork/review"
)

const (
	SealedSchema   = "ackfork.sealed/v1"
	ManifestSchema = "ackfork.manifest/v1"
	payloadType    = "application/vnd.ackfork.manifest.v1+json"

	MaxSealed = review.MaxCase + 1<<20
)

// Sealed is one file that holds a result and the manifest that describes it. The
// envelope is a DSSE envelope, the format of in-toto and Sigstore, so other tools
// can check the signature.
type Sealed struct {
	Schema   string          `json:"schema"`
	Subject  json.RawMessage `json:"subject"`
	Envelope Envelope        `json:"envelope"`
}

type Envelope struct {
	PayloadType string      `json:"payloadType"`
	Payload     string      `json:"payload"` // base64 of the manifest, byte for byte as signed
	Signatures  []Signature `json:"signatures"`
}

// Signature names a key. The name is a hint for people and proves nothing.
type Signature struct {
	KeyID string `json:"keyid"`
	Sig   string `json:"sig"`
}

// Manifest binds every part of a result. Sealing the same result again on the
// same source gives the same Stable part, byte for byte.
type Manifest struct {
	Schema string `json:"schema"`
	Stable Stable `json:"stable"`
	// Volatile holds measured times. They are bound like the rest, and nobody
	// can reproduce them.
	Volatile map[string]json.Number `json:"volatile"`
}

type Stable struct {
	Subject   string            `json:"subject"`   // schema of the result
	Digest    string            `json:"digest"`    // SHA-256 of its canonical form without the volatile values
	Members   map[string]string `json:"members"`   // the same for each part, so a change can be named
	Engine    string            `json:"engine"`    // lab engine, empty for outside services
	Source    Source            `json:"source"`    // what the tools were built from
	Toolchain string            `json:"toolchain"` // of the builds
	Target    string            `json:"target"`    // os/arch of the builds
	Flags     []string          `json:"flags"`     // of the builds
	Locks     map[string]string `json:"locks"`     // SHA-256 of each dependency lock file
	Artifacts map[string]string `json:"artifacts"` // SHA-256 of each separate build that ran, by ID
	Exports   map[string]string `json:"exports"`   // SHA-256 of each exported test file, by path
}

// Source identifies the files behind a build, uncommitted ones included.
type Source struct {
	Revision string `json:"revision"` // a Git commit, or "unknown"
	State    string `json:"state"`    // clean | dirty | unknown
	Files    int    `json:"files"`
	Tree     string `json:"tree"` // Go's directory hash (h1) over every public file
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// canonical writes one JSON value in one way: keys sorted by code point, no
// spaces, numbers as they were written. Repeated keys are refused, because two
// readers could pick different ones.
func canonical(b []byte) ([]byte, any, error) {
	if err := history.CheckShape(b, 64); err != nil {
		return nil, nil, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, nil, err
	}
	out, err := write(v)
	return out, v, err
}

func write(v any) ([]byte, error) {
	var out bytes.Buffer
	e := json.NewEncoder(&out)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

// members splits a result into the parts that a manifest names, and takes the
// measured times out.
func members(b []byte) (s Stable, volatile map[string]json.Number, err error) {
	_, v, err := canonical(b)
	if err != nil {
		return s, nil, err
	}
	top, ok := v.(map[string]any)
	if !ok {
		return s, nil, errors.New("a result must be a JSON object")
	}
	volatile = map[string]json.Number{}
	take := func(from any, key, name string) {
		if m, ok := from.(map[string]any); ok {
			if n, ok := m[key].(json.Number); ok {
				volatile[name] = n
				delete(m, key)
			}
		}
	}
	s.Subject, _ = top["schema"].(string)
	s.Engine, _ = top["engine"].(string)
	at := func(path ...string) any {
		var v any = top
		for _, k := range path {
			m, ok := v.(map[string]any)
			if !ok {
				return nil
			}
			v = m[k]
		}
		return v
	}
	parts := map[string]any{}
	if external.Is(b) {
		runs, _ := top["runs"].([]any)
		for i, r := range runs {
			take(r, "micros", fmt.Sprintf("runs/%d/micros", i))
		}
		for name, key := range map[string]string{"experiment": "experiment", "baseline": "baseline", "candidate": "candidate", "observations": "runs", "verdict": "verdict"} {
			parts[name] = at(key)
		}
	} else {
		take(top["reduction"], "millis", "reduction/millis")
		parts = map[string]any{
			"recipe":                         at("review", "recipe"),
			"recipe/reduced":                 at("reduction", "reduced"),
			"policy/baseline":                at("review", "baseline", "build"),
			"policy/candidate":               at("review", "candidate", "build"),
			"controls":                       at("review", "controls"),
			"controls/reduced":               at("reducedReview", "controls"),
			"observations/baseline":          at("full", "baseline"),
			"observations/candidate":         at("full", "candidate"),
			"observations/reduced/baseline":  at("reduced", "baseline"),
			"observations/reduced/candidate": at("reduced", "candidate"),
			"observations/import":            at("import"),
			"verdict":                        at("review"),
			"verdict/reduced":                at("reducedReview"),
			"verdict/import":                 at("audit"),
			"sign-off":                       at("signoff"),
			"reduction":                      at("reduction"),
		}
	}
	s.Members = map[string]string{}
	for name, part := range parts {
		if part == nil {
			continue
		}
		c, err := write(part)
		if err != nil {
			return s, nil, err
		}
		s.Members[name] = sum(c)
	}
	all, err := write(top)
	s.Digest = sum(all)
	return s, volatile, err
}

// changed names the parts of a result that are not the ones in the manifest.
func (m *Manifest) changed(b []byte) ([]string, error) {
	got, volatile, err := members(b)
	if err != nil {
		return nil, err
	}
	var out []string
	want := m.Stable
	for _, k := range slices.Sorted(maps.Keys(want.Members)) {
		switch have, ok := got.Members[k]; {
		case !ok:
			out = append(out, k+" is missing")
		case have != want.Members[k]:
			out = append(out, k+" was changed")
		}
	}
	for _, k := range slices.Sorted(maps.Keys(got.Members)) {
		if _, ok := want.Members[k]; !ok {
			out = append(out, k+" was added")
		}
	}
	if !maps.Equal(volatile, m.Volatile) {
		out = append(out, "measured times were changed")
	}
	if len(out) == 0 && (got.Digest != want.Digest || got.Subject != want.Subject || got.Engine != want.Engine) {
		out = append(out, "something outside the named parts was changed")
	}
	return out, nil
}

// pae is the DSSE pre-authentication encoding. Lengths in front of both fields
// leave one way to read the signed bytes.
func pae(body []byte) []byte {
	return fmt.Appendf(nil, "DSSEv1 %d %s %d %s", len(payloadType), payloadType, len(body), body)
}

// Wrap puts a result and its manifest into one file. A nil key leaves it unsigned.
func Wrap(subject []byte, m Manifest, key ed25519.PrivateKey) (*Sealed, error) {
	c, _, err := canonical(subject)
	if err != nil {
		return nil, err
	}
	body, err := write(m)
	if err != nil {
		return nil, err
	}
	s := &Sealed{SealedSchema, c, Envelope{payloadType, base64.StdEncoding.EncodeToString(body), []Signature{}}}
	if key != nil {
		id := KeyID(key.Public().(ed25519.PublicKey))
		s.Envelope.Signatures = append(s.Envelope.Signatures, Signature{id, base64.StdEncoding.EncodeToString(ed25519.Sign(key, pae(body)))})
	}
	return s, nil
}

// IsSealed reports whether a file claims to be sealed, in any version.
func IsSealed(b []byte) bool {
	var head struct {
		Schema string `json:"schema"`
	}
	return json.Unmarshal(b, &head) == nil && strings.HasPrefix(head.Schema, "ackfork.sealed/")
}

// Subject returns the result inside a sealed file, or the file itself.
func Subject(b []byte) []byte {
	var s Sealed
	if IsSealed(b) && json.Unmarshal(b, &s) == nil {
		return s.Subject
	}
	return b
}

// Open splits a sealed file. It checks the form only.
func Open(b []byte) (*Sealed, *Manifest, []byte, error) {
	var s Sealed
	if err := strict(b, &s, SealedSchema); err != nil {
		return nil, nil, nil, err
	}
	if s.Envelope.PayloadType != payloadType {
		return nil, nil, nil, fmt.Errorf("payload type %.80q, this build reads %q", s.Envelope.PayloadType, payloadType)
	}
	body, err := base64.StdEncoding.DecodeString(s.Envelope.Payload)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("manifest: %w", err)
	}
	var m Manifest
	if err := strict(body, &m, ManifestSchema); err != nil {
		return nil, nil, nil, fmt.Errorf("manifest: %w", err)
	}
	return &s, &m, body, nil
}

func strict(b []byte, v any, schema string) error {
	var head struct {
		Schema string `json:"schema"`
	}
	if err := json.Unmarshal(b, &head); err != nil {
		return err
	}
	if head.Schema != schema {
		return &Unsupported{head.Schema, schema}
	}
	if err := history.CheckShape(b, 64); err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("trailing data")
	}
	return nil
}

// Unsupported is a file of another version.
type Unsupported struct{ got, want string }

func (u *Unsupported) Error() string {
	return fmt.Sprintf("schema %.80q, this build reads %q", u.got, u.want)
}

// The fixed bytes in front of an Ed25519 public key in a standard PEM file (RFC 8410).
var spki = []byte{0x30, 0x2a, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x70, 0x03, 0x21, 0x00}

// PublicKey reads a key that the person who verifies chose to trust.
func PublicKey(text []byte) (ed25519.PublicKey, error) {
	p, rest := pem.Decode(text)
	if p == nil || p.Type != "PUBLIC KEY" || len(bytes.TrimSpace(rest)) > 0 || len(p.Bytes) != len(spki)+ed25519.PublicKeySize || !bytes.HasPrefix(p.Bytes, spki) {
		return nil, errors.New("not one Ed25519 public key in PEM form")
	}
	return ed25519.PublicKey(p.Bytes[len(spki):]), nil
}

// KeyID is a short name for a key.
func KeyID(k ed25519.PublicKey) string { return "sha256:" + sum(append(bytes.Clone(spki), k...)) }
