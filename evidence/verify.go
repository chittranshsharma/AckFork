package evidence

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"ackfork/external"
	"ackfork/lab"
	"ackfork/review"
	"ackfork/teaching"
)

// Names of the levels, in the order they are shown.
const (
	Integrity = "integrity" // are these the records that were sealed, and do they agree with each other
	Replay    = "replay"    // does running the recipes again here give the same events
	Reduction = "reduction" // does reducing again here take the same steps
	Rebuild   = "rebuild"   // does the source here give the same binaries
	Rerun     = "rerun"     // does an outside service behave the same way today
	Publisher = "publisher" // did the holder of a key you chose sign it
)

// Statuses of a level.
const (
	Intact     = "intact"
	Unreadable = "unreadable" // not a result at all, or one of another version
	Unsealed   = "unsealed"   // the records agree with each other, and no manifest binds them
	Altered    = "altered"

	Agreed   = "agreed"
	Mismatch = "mismatch"
	NotRun   = "not-run"
	None     = "not-applicable"
	Missing  = "unavailable"  // this machine cannot do it
	Unproven = "unverifiable" // it was tried, and the inputs here are not the sealed ones

	Unsigned      = "unsigned"
	UnknownSigner = "unknown-signer"    // signed, and no trusted key was given
	WrongSigner   = "wrong-signer"      // signed by another key than the trusted one
	BadSignature  = "invalid-signature" // names the trusted key and does not match it
	Authenticated = "authenticated"
)

// Level is one claim and what was found out about it.
type Level struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Text   string `json:"text"`
}

// Good reports whether the claim was checked and holds.
func (l Level) Good() bool {
	return l.Status == Intact || l.Status == Agreed || l.Status == Authenticated
}

// Bad reports whether the check found a contradiction.
func (l Level) Bad() bool {
	return slices.Contains([]string{Altered, Unreadable, Mismatch, WrongSigner, BadSignature}, l.Status)
}

// Assurance is everything that is known about one file. There is no overall
// status on purpose.
type Assurance struct {
	review.Verification
	External *external.Verdict `json:"external,omitempty"`
	Levels   []Level           `json:"levels"`
	Manifest *Manifest         `json:"manifest,omitempty"`
	Signer   string            `json:"signer,omitempty"` // key ID, once it is authenticated
}

func (a *Assurance) set(name, status, format string, args ...any) {
	a.Levels = append(a.Levels, Level{name, status, fmt.Sprintf(format, args...)})
}

// Level returns a level by name.
func (a *Assurance) Level(name string) Level {
	for _, l := range a.Levels {
		if l.Name == name {
			return l
		}
	}
	return Level{Name: name, Status: NotRun}
}

// Options say what to check. Everything here comes from the person who verifies,
// and nothing from the file.
type Options struct {
	Checkpoints *lab.Store        // interactive replay only, never used as a verdict source
	Trust       ed25519.PublicKey // nil when no key was chosen
	Replay      bool              // run the recipes and the reduction again
	Root        string            // module root to rebuild from, empty to skip that
}

// Check reads a sealed or a bare result. It runs only the engine it is part of,
// and, with Root, the source tree of the person who verifies.
func Check(b []byte, o Options) Assurance { return CheckContext(context.Background(), b, o) }

func CheckContext(ctx context.Context, b []byte, o Options) (a Assurance) {
	subject := b
	var sealed *Sealed
	var body []byte
	var changes []string
	fail := func(err error) Assurance {
		a.Verification = review.Verification{Status: "invalid", Discrepancies: []string{err.Error()}, Notes: []string{}}
		if errors.As(err, new(*Unsupported)) {
			a.Status = "unsupported"
		}
		a.set(Integrity, Unreadable, "This is not a case or evidence file that this program can read: %v.", err)
		return a
	}
	if len(b) > MaxSealed {
		return fail(fmt.Errorf("larger than %d bytes", MaxSealed))
	}
	if IsSealed(b) {
		var err error
		if sealed, a.Manifest, body, err = Open(b); err != nil {
			return fail(err)
		}
		subject = sealed.Subject
		if changes, err = a.Manifest.changed(subject); err != nil {
			return fail(err)
		}
	}
	var c *review.Case
	if external.Is(subject) {
		a.Verification = review.Verification{Status: "verified", Consistent: true, Discrepancies: []string{}, Notes: []string{"File digests and version names are statements by the author. Nothing here checks them."}}
		e, err := external.Decode(subject)
		if err != nil {
			a.Status, a.Consistent = "mismatch", false
			a.Discrepancies = append(a.Discrepancies, err.Error())
		} else {
			a.External = &e.Verdict
			changes = append(changes, a.swapped(nil)...)
		}
	} else {
		a.Verification = review.VerifyCase(subject, false)
		if a.Consistent || a.Status == "mismatch" {
			if decoded, err := review.DecodeCase(subject); err == nil {
				changes = append(changes, a.swapped(decoded)...)
				if a.Consistent {
					c = decoded
				}
			}
		}
	}
	a.Discrepancies = append(a.Discrepancies, changes...)
	if len(changes) > 0 && a.Consistent {
		a.Status, a.Consistent = "mismatch", false
	}
	switch {
	case a.Status == "invalid" || a.Status == "unsupported":
		a.set(Integrity, Unreadable, "This is not a case or evidence file that this program can read: %s.", strings.Join(a.Discrepancies, "; "))
	case !a.Consistent:
		a.set(Integrity, Altered, "The records do not match: %s.", strings.TrimSuffix(strings.Join(a.Discrepancies, "; "), "."))
	case sealed == nil:
		a.set(Integrity, Unsealed, "The records agree with each other. No manifest binds them, so a change made with care would not show.")
	default:
		a.set(Integrity, Intact, "All %d parts are the ones in the manifest, and they agree with each other.", len(a.Manifest.Stable.Members))
	}
	a.replay(ctx, subject, c, o)
	a.rebuild(c, o)
	a.publisher(sealed, body, o.Trust)
	return a
}

// maxRecheck keeps an imported file from ordering hours of work.
const maxRecheck = 10_000

// swapped compares the builds that a review names with the sealed binaries.
func (a *Assurance) swapped(c *review.Case) (out []string) {
	if a.Manifest == nil {
		return nil
	}
	used, reviews := map[string]string{}, []*review.Review{}
	if c != nil { // an outside service and a client history use no builds of this project
		reviews = append(reviews, c.Review, c.ReducedReview)
	}
	for _, v := range reviews {
		if v == nil {
			continue
		}
		for _, s := range []*review.Side{v.Baseline, v.Candidate} {
			if s != nil && s.Build.Separate {
				if old, ok := used[s.Build.ID]; ok && old != s.Build.SHA256 {
					out = append(out, "build "+s.Build.ID+" is two different binaries")
				}
				used[s.Build.ID] = s.Build.SHA256
			}
		}
	}
	if len(out) == 0 && !maps.Equal(used, a.Manifest.Stable.Artifacts) {
		out = append(out, "the builds that ran are not the binaries in the manifest")
	}
	return out
}

func (a *Assurance) replay(ctx context.Context, subject []byte, c *review.Case, o Options) {
	switch {
	case a.External != nil:
		a.set(Replay, None, "An outside service has its own threads and clock. Its records can be judged again, and the runs cannot be repeated exactly.")
		return
	case c != nil && c.Full == nil:
		a.set(Replay, None, "A client history has no recipe to run.")
		return
	case !a.Consistent || c == nil:
		a.set(Replay, NotRun, "Not run, because the records do not match.")
		return
	case !o.Replay:
		a.set(Replay, NotRun, "Not run. The recorded events were judged again, and not produced again.")
		if c.Reduction != nil {
			a.set(Reduction, NotRun, "Not run. The reduction log is a statement by the author.")
		}
		return
	}
	for _, p := range []*review.Pair{c.Full, c.Reduced} {
		if p == nil {
			continue
		}
		for _, t := range []*lab.Trace{p.Baseline, p.Candidate} {
			if t.Engine != lab.Engine || teaching.All[t.Policy] == nil {
				a.set(Replay, Missing, "Recorded by %q on engine %q. This is engine %q and has no such version.", t.Policy, t.Engine, lab.Engine)
				if c.Reduction != nil {
					a.set(Reduction, Missing, "It needs the same engine and versions as the replay.")
				}
				return
			}
		}
	}
	v := review.VerifyWithCheckpoints(ctx, subject, true, o.Checkpoints)
	a.Verification = v
	if !v.Consistent {
		a.set(Replay, Mismatch, "Running it again gave something else: %s.", strings.Join(v.Discrepancies, "; "))
	} else {
		a.set(Replay, Agreed, "%d runs gave the same events, one by one, with the versions built into this program. The control runs were repeated too.", v.Replayed)
	}
	if d := c.Reduction; d != nil {
		if d.Error != "" {
			a.set(Reduction, None, "Nothing was reduced.")
			return
		}
		status, text := Mismatch, ""
		again, still := false, []string(nil)
		if d.Limits.Calls <= maxRecheck {
			again, still = review.Recheck(*d, review.InProcess{Who: teaching.All[c.Full.Baseline.Policy]}, review.InProcess{Who: teaching.All[c.Full.Candidate.Policy]})
		}
		switch {
		case d.Limits.Calls > maxRecheck:
			status, text = Unproven, fmt.Sprintf("It allows %d engine runs, and this program repeats at most %d.", d.Limits.Calls, maxRecheck)
		case d.Limits.Wall > 0:
			status, text = Unproven, "The reduction stopped at a time limit, so its steps cannot be repeated."
		case !again:
			text = "Reducing again here took other steps, so the log is only a statement by the author."
		case d.OneMinimal && len(still) > 0:
			text = "It claims that no input can go, and these can: " + strings.Join(still, ", ") + "."
		case d.OneMinimal:
			status, text = Agreed, fmt.Sprintf("All %d recorded attempts were run again with the same result. Then each remaining input was removed once more, and none can go.", len(d.Attempts))
		default:
			status, text = Agreed, fmt.Sprintf("All %d recorded attempts were run again with the same result. It does not claim to be minimal.", len(d.Attempts))
		}
		if status == Mismatch {
			a.Discrepancies = append(a.Discrepancies, "the reduction log does not hold up")
			a.Status, a.Consistent = "mismatch", false
		}
		a.set(Reduction, status, "%s", text)
	}
}

func (a *Assurance) publisher(s *Sealed, body []byte, trust ed25519.PublicKey) {
	if s == nil || len(s.Envelope.Signatures) == 0 {
		a.set(Publisher, Unsigned, "Nobody signed this. Whoever made the records also made the digests.")
		return
	}
	if trust == nil {
		a.set(Publisher, UnknownSigner, "Signed by a key that calls itself %.23s…. No trusted key was given, so this shows nothing about who made it.", s.Envelope.Signatures[0].KeyID)
		return
	}
	id, named := KeyID(trust), false
	for _, g := range s.Envelope.Signatures {
		sig, err := base64.StdEncoding.DecodeString(g.Sig)
		if err == nil && len(sig) == ed25519.SignatureSize && ed25519.Verify(trust, pae(body), sig) {
			a.Signer = id
			text := "The holder of the key you trust signed this manifest."
			if !a.Level(Integrity).Good() {
				text += " The records in this file are not the ones it describes."
			}
			a.set(Publisher, Authenticated, "%s", text)
			return
		}
		named = named || g.KeyID == id
	}
	if named {
		a.set(Publisher, BadSignature, "It names the key you trust, and the signature does not match. The manifest or the signature was changed.")
		return
	}
	a.set(Publisher, WrongSigner, "Signed, and not by the key you trust.")
}

// Again runs the experiment of an outside service once more, with programs that
// the person who verifies configured. The answer is separate from the recorded
// runs: agreeing today does not make an old record genuine, and the other way round.
func Again(ctx context.Context, e *external.Evidence, programs map[string]*external.Program, repeat int) Level {
	give := func(status, format string, args ...any) Level {
		return Level{Rerun, status, fmt.Sprintf(format, args...)}
	}
	b, c := programs[e.Baseline.ID], programs[e.Candidate.ID]
	if b == nil || c == nil {
		return give(Missing, "The targets file here does not name %s and %s.", e.Baseline.ID, e.Candidate.ID)
	}
	now, err := external.Compare(ctx, e.Experiment, b, c, repeat, nil)
	if err != nil {
		return give(Missing, "The services did not run here: %v.", err)
	}
	if !maps.Equal(now.Baseline.Files, e.Baseline.Files) || !maps.Equal(now.Candidate.Files, e.Candidate.Files) {
		return give(Unproven, "The files behind the versions here are not the recorded ones. A fresh set of runs gives %s, and that says nothing about the record.", now.Verdict.Status)
	}
	if now.Verdict.Status != e.Verdict.Status {
		return give(Mismatch, "The same files give %s in %d fresh runs per version and mode. The record says %s.", now.Verdict.Status, repeat, e.Verdict.Status)
	}
	return give(Agreed, "The same files give the same verdict in %d fresh runs per version and mode. The threads may have run in another order.", repeat)
}
