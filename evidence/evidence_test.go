package evidence

import (
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ackfork/lab"
	"ackfork/review"
	"ackfork/teaching"
)

func root(t *testing.T) string {
	t.Helper()
	r, err := review.ModuleRoot()
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func in(id string) review.Runner { return review.InProcess{Who: teaching.All[id]} }

// packed reviews and reduces a scenario and returns the case file.
func packed(t *testing.T, b, c review.Runner, strategy string) []byte {
	t.Helper()
	r, _ := lab.Scenario("last-seat")
	v := review.Compare(r, b, c)
	d := review.Reduce(r, b, c, strategy, review.Limits{Calls: 600})
	x, err := json.Marshal(review.NewCase(v, &d, review.Compare(d.Reduced, b, c)))
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func file(t *testing.T, s *Sealed) []byte {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func key(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, k, err := ed25519.GenerateKey(rand.Reader) // lives as long as the test
	if err != nil {
		t.Fatal(err)
	}
	return pub, k
}

// edit changes the subject of a sealed file. With reseal the attacker also writes
// a manifest that fits, which only a signature or a rerun can expose.
func edit(t *testing.T, sealed []byte, reseal bool, change func(c map[string]any)) []byte {
	t.Helper()
	s, m, _, err := Open(sealed)
	if err != nil {
		t.Fatal(err)
	}
	var c map[string]any
	d := json.NewDecoder(bytes.NewReader(s.Subject))
	d.UseNumber()
	if err := d.Decode(&c); err != nil {
		t.Fatal(err)
	}
	change(c)
	if s.Subject, err = write(c); err != nil {
		t.Fatal(err)
	}
	if reseal {
		n, volatile, err := members(s.Subject)
		if err != nil {
			t.Fatal(err)
		}
		m.Stable.Members, m.Stable.Digest, m.Volatile = n.Members, n.Digest, volatile
		old := s.Envelope.Signatures
		if s, err = Wrap(s.Subject, *m, nil); err != nil {
			t.Fatal(err)
		}
		s.Envelope.Signatures = old // the attacker has no key and leaves the old signature
	}
	return file(t, s)
}

func dig(v any, path ...any) any {
	for _, k := range path {
		switch k := k.(type) {
		case string:
			v = v.(map[string]any)[k]
		case int:
			v = v.([]any)[k]
		}
	}
	return v
}

// A different build that has consistent metadata at recording time.
// Editing SHA256 after packing now fails the earlier build binding check.
type staleRunner struct{ review.Runner }

func (s staleRunner) Build() review.Build {
	b := s.Runner.Build()
	b.SHA256 = strings.Repeat("0", 64)
	return b
}

func TestLevels(t *testing.T) {
	src := root(t)
	g, err := review.OpenRegistry(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Compile(src); err != nil {
		t.Fatal(err)
	}
	early, err := g.Get("early")
	if err != nil {
		t.Fatal(err)
	}
	safe, err := g.Get("safe")
	if err != nil {
		t.Fatal(err)
	}
	pub, priv := key(t)
	other, _ := key(t)
	subject := packed(t, early, safe, review.Hybrid)
	sealWith := func(k ed25519.PrivateKey) []byte {
		s, err := Seal(subject, src, "last-seat", k)
		if err != nil {
			t.Fatal(err)
		}
		return file(t, s)
	}
	signed, unsigned := sealWith(priv), sealWith(nil)
	stale := packed(t, early, staleRunner{safe}, review.Hybrid)
	if _, err := Seal(stale, src, "", nil); err == nil || !strings.Contains(err.Error(), "not what the source here gives") {
		t.Errorf("sealed builds of another source: %v", err)
	}
	f, err := os.Open(filepath.Join(src, "review", "testdata", "early-safe.v1.json.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	v1, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}

	full := Options{Trust: pub, Replay: true, Root: src}
	for _, c := range []struct {
		name    string
		file    []byte
		o       Options
		want    [5]string // integrity, replay, reduction, rebuild, publisher
		mention string
	}{
		{"original version 1", v1, Options{Replay: true}, [5]string{Unsealed, Agreed, "", NotRun, Unsigned}, "No manifest binds them"},
		{"valid, not signed", unsigned, full, [5]string{Intact, Agreed, Agreed, Agreed, Unsigned}, "byte for byte"},
		{"valid, signed", signed, full, [5]string{Intact, Agreed, Agreed, Agreed, Authenticated}, "none can go"},
		{"signed, nothing asked", signed, Options{}, [5]string{Intact, NotRun, NotRun, NotRun, UnknownSigner}, "shows nothing about who"},
		{"another trusted key", signed, Options{Trust: other}, [5]string{Intact, NotRun, NotRun, NotRun, WrongSigner}, "not by the key you trust"},

		{"changed recipe", edit(t, signed, false, func(c map[string]any) { dig(c, "review", "recipe").(map[string]any)["seed"] = 99 }), full,
			[5]string{Altered, NotRun, "", NotRun, Authenticated}, "recipe was changed"},
		{"missing control", edit(t, signed, false, func(c map[string]any) {
			r := dig(c, "review").(map[string]any)
			r["controls"] = r["controls"].([]any)[1:]
		}), full, [5]string{Altered, NotRun, "", NotRun, Authenticated}, "controls was changed"},
		{"missing control, new manifest", edit(t, signed, true, func(c map[string]any) {
			r := dig(c, "review").(map[string]any)
			r["controls"] = r["controls"].([]any)[1:]
		}), full, [5]string{Intact, Mismatch, "", NotRun, BadSignature}, "control runs do not match"},
		{"altered receipt, new manifest", edit(t, signed, true, func(c map[string]any) {
			for _, row := range dig(c, "full", "baseline", "history", "rows").([]any) {
				if r := row.(map[string]any); r["receipt"] != nil {
					r["receipt"] = "A17-000000"
					return
				}
			}
		}), full, [5]string{Altered, NotRun, "", NotRun, BadSignature}, "changed after it was recorded"},
		{"reordered log, new manifest", edit(t, signed, true, func(c map[string]any) {
			e := dig(c, "full", "candidate", "events").([]any)
			e[4], e[5] = e[5], e[4]
		}), full, [5]string{Altered, NotRun, "", NotRun, BadSignature}, "changed after it was recorded"},
		{"changed verdict, new manifest", edit(t, signed, true, func(c map[string]any) {
			dig(c, "review").(map[string]any)["decision"] = review.BothLegal
		}), full, [5]string{Altered, NotRun, "", NotRun, BadSignature}, "observations give"},
		{"changed reduction log, new manifest", edit(t, signed, true, func(c map[string]any) {
			dig(c, "reduction", "attempts", 0).(map[string]any)["reason"] = "Same contradiction."
		}), full, [5]string{Intact, Agreed, Mismatch, NotRun, BadSignature}, "took other steps"},
		{"swapped builds, new manifest", edit(t, signed, true, func(c map[string]any) {
			for _, r := range []string{"review", "reducedReview"} {
				b, x := dig(c, r, "baseline", "build").(map[string]any), dig(c, r, "candidate", "build").(map[string]any)
				b["sha256"], x["sha256"] = x["sha256"], b["sha256"]
			}
		}), full, [5]string{Altered, NotRun, "", NotRun, BadSignature}, "not the binaries in the manifest"},
		{"swapped build names, new manifest", edit(t, signed, true, func(c map[string]any) {
			for _, r := range []string{"review", "reducedReview"} {
				b, x := dig(c, r, "baseline").(map[string]any), dig(c, r, "candidate").(map[string]any)
				b["build"], x["build"] = x["build"], b["build"]
			}
		}), full, [5]string{Altered, NotRun, "", NotRun, BadSignature}, "made its events"},
		{"changed time", edit(t, signed, false, func(c map[string]any) { dig(c, "reduction").(map[string]any)["millis"] = 1_000_000 }), full,
			[5]string{Altered, NotRun, "", NotRun, Authenticated}, "measured times were changed"},
		{"added part", edit(t, signed, false, func(c map[string]any) { delete(c, "signoff") }), full,
			[5]string{Altered, NotRun, "", NotRun, Authenticated}, "sign-off is missing"},
	} {
		a := Check(c.file, c.o)
		var got [5]string
		text := ""
		for i, n := range []string{Integrity, Replay, Reduction, Rebuild, Publisher} {
			l := a.Level(n)
			if got[i] = l.Status; c.want[i] == "" {
				got[i] = ""
			}
			text += l.Text + "\n"
		}
		if got != c.want || !strings.Contains(text, c.mention) {
			t.Errorf("%s:\n got %v\nwant %v\n%s", c.name, got, c.want, text)
		}
		if bad := slices.ContainsFunc(a.Levels, Level.Bad); a.Consistent == slices.ContainsFunc(a.Levels, func(l Level) bool { return l.Name != Publisher && l.Bad() }) {
			t.Errorf("%s: consistent %v, a bad level %v", c.name, a.Consistent, bad)
		}
	}

	// A signature that names the trusted key and was damaged.
	s, _, _, _ := Open(signed)
	sig, _ := base64.StdEncoding.DecodeString(s.Envelope.Signatures[0].Sig)
	sig[3] ^= 1
	s.Envelope.Signatures[0].Sig = base64.StdEncoding.EncodeToString(sig)
	if l := func() Level { a := Check(file(t, s), Options{Trust: pub}); return a.Level(Publisher) }(); l.Status != BadSignature {
		t.Errorf("damaged signature: %+v", l)
	}

	// Rebuilding also checks which executable could actually produce the events.
	var free review.Case
	if err := json.Unmarshal(subject, &free); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "safe.exe")
	if err := review.CompileBuild(src, "safe", bin); err != nil {
		t.Fatal(err)
	}
	if err := made(&free)("safe", bin); err != nil {
		t.Errorf("the right build: %v", err)
	}
	free.Review.Baseline.Build.ID = "safe"
	if err := made(&free)("safe", bin); !errors.Is(err, errEvents) {
		t.Errorf("a build that did not make these events: %v", err)
	}

	// A manifest may not name builds for records that no build made.
	for _, f := range [][]byte{audited(t), outside(t, src)} {
		s, err := Seal(f, src, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		_, m, _, _ := Open(file(t, s))
		m.Stable.Artifacts = map[string]string{"safe": safe.Build().SHA256}
		x, _ := Wrap(s.Subject, *m, nil)
		if a := Check(file(t, x), Options{Root: src}); a.Level(Integrity).Status != Altered || a.Level(Rebuild).Good() {
			t.Errorf("%+v", a.Levels)
		}
	}

	// Builds of a source that is not here, and a machine without Go.
	s, m, _, _ := Open(unsigned)
	m.Stable.Source.Tree = "h1:other"
	m.Stable.Artifacts["safe"] = strings.Repeat("0", 64)
	x, _ := Wrap(stale, *m, nil)
	n, times, _ := members(x.Subject)
	m.Volatile = times
	m.Stable.Members, m.Stable.Digest = n.Members, n.Digest
	x, _ = Wrap(x.Subject, *m, nil)
	a := Check(file(t, x), Options{Root: src})
	if l := a.Level(Rebuild); l.Status != Unproven {
		t.Errorf("another source: %+v", l)
	}
	m.Stable.Source, _ = Tree(src)
	x, _ = Wrap(x.Subject, *m, nil)
	a = Check(file(t, x), Options{Root: src})
	if l := a.Level(Rebuild); l.Status != Mismatch {
		t.Errorf("a binary that this source does not give: %+v", l)
	}
	m.Stable.Toolchain = "go1.1"
	x, _ = Wrap(x.Subject, *m, nil)
	a = Check(file(t, x), Options{Root: src})
	if l := a.Level(Rebuild); l.Status != Missing || !strings.Contains(l.Text, "go1.1") {
		t.Errorf("another toolchain: %+v", l)
	}
	t.Setenv("PATH", "")
	a = Check(unsigned, Options{Root: src})
	if l := a.Level(Rebuild); l.Status != Missing || !strings.Contains(l.Text, "no Go toolchain") {
		t.Errorf("no toolchain: %+v", l)
	}
}

// Two seals of one result differ in nothing, and two runs of one experiment
// differ only in the times that the manifest keeps apart.
func TestManifestIsDeterministicAndPrivate(t *testing.T) {
	src := root(t)
	var stable [2][]byte
	for i := range stable {
		s, err := Seal(packed(t, in("early"), in("safe"), review.Paired), src, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		_, m, body, err := Open(file(t, s))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := m.Volatile["reduction/millis"]; !ok || len(m.Stable.Members) < 12 {
			t.Errorf("%+v", m)
		}
		stable[i], _ = write(m.Stable)

		private := []string{src, filepath.ToSlash(src), os.TempDir()}
		if u, err := user.Current(); err == nil {
			private = append(private, u.Username, u.HomeDir)
		}
		if h, err := os.Hostname(); err == nil {
			private = append(private, h)
		}
		for _, p := range private {
			if p != "" && bytes.Contains(bytes.ToLower(body), bytes.ToLower([]byte(p))) {
				t.Errorf("the manifest names %q", p)
			}
		}
	}
	if !bytes.Equal(stable[0], stable[1]) {
		t.Errorf("not the same:\n%s\n%s", stable[0], stable[1])
	}
}

func outside(t *testing.T, src string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(src, "docs", "evidence", "v2", "external-last-seat.json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func audited(t *testing.T) []byte {
	t.Helper()
	r, _ := lab.Scenario("last-seat")
	tr, err := in("safe").Run(r)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(review.NewAuditCase(&tr.History))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// An imported file cannot order hours of work.
func TestRecheckIsBounded(t *testing.T) {
	var c review.Case
	if err := json.Unmarshal(packed(t, in("early"), in("safe"), review.Paired), &c); err != nil {
		t.Fatal(err)
	}
	c.Reduction.Limits.Calls = 1 << 30
	b, _ := json.Marshal(c)
	if a := Check(b, Options{Replay: true}); a.Level(Reduction).Status != Unproven {
		t.Errorf("%+v", a.Levels)
	}
}

func TestFilesOfOtherKinds(t *testing.T) {
	src := root(t)
	out := outside(t, src)
	s, err := Seal(out, src, "last-seat", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, m, _, _ := Open(file(t, s))
	if len(m.Stable.Exports) == 0 || m.Volatile["runs/0/micros"] == "" {
		t.Errorf("%d exports, %d times", len(m.Stable.Exports), len(m.Volatile))
	}
	a := Check(file(t, s), Options{Replay: true, Root: src})
	if a.Level(Integrity).Status != Intact || a.Level(Replay).Status != None || a.Level(Rebuild).Status != None || a.External == nil {
		t.Errorf("%+v", a.Levels)
	}
	if a := Check(bytes.Replace(out, []byte("held-on"), []byte("not-on"), 1), Options{}); a.Level(Integrity).Status != Altered {
		t.Errorf("%+v", a.Levels)
	}
	for name, c := range map[string]struct{ file, status string }{
		"future":       {strings.Replace(string(file(t, s)), SealedSchema, "ackfork.sealed/v9", 1), "unsupported"},
		"junk":         {`{"schema":"ackfork.sealed/v1","subject":{},"envelope":{"payloadType":"x","payload":"","signatures":[]}}`, "invalid"},
		"extra field":  {strings.Replace(string(file(t, s)), `"envelope":{`, `"envelope":{"publicKey":"x",`, 1), "invalid"},
		"twice a name": {`{"schema":"ackfork.sealed/v1","schema":"ackfork.sealed/v1"}`, "invalid"},
		"not JSON":     {"x", "invalid"},
	} {
		if a := Check([]byte(c.file), Options{}); a.Status != c.status || a.Consistent {
			t.Errorf("%s: %s %v", name, a.Status, a.Discrepancies)
		}
	}
	if _, err := Seal([]byte(`{"schema":"ackfork.case/v2"}`), src, "", nil); err == nil {
		t.Error("sealed a file that does not verify")
	}
	for _, name := range []string{"no-such-test", "../cases/last-seat", ".."} {
		if _, err := Seal(packed(t, in("early"), in("safe"), review.Paired), src, name, nil); err == nil {
			t.Errorf("sealed with export %q", name)
		}
	}
}

// A copy of the public files without Git has the same digest, and one more
// file changes it.
func TestTreeDigest(t *testing.T) {
	src, dir := root(t), t.TempDir()
	files, err := PublicFiles(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := CopyFiles(src, dir, files); err != nil {
		t.Fatal(err)
	}
	a, err := Tree(src)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Tree(dir)
	if err != nil || a.Tree != b.Tree || a.Files != b.Files {
		t.Errorf("%+v\n%+v %v", a, b, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new.go"), []byte("package ackfork\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := Tree(dir); err != nil || c.Tree == b.Tree || c.Files != b.Files+1 {
		t.Errorf("a new file does not show: %+v %v", c, err)
	}
}

// Numbers, order and spacing have one form. The signed bytes have one reading.
func TestCanonicalForm(t *testing.T) {
	x, _, err := canonical([]byte("{ \"b\":1e3, \"a\":[ 12345678901234567890 , \"<é>\" ] }"))
	if err != nil || string(x) != `{"a":[12345678901234567890,"<é>"],"b":1e3}` {
		t.Errorf("%s %v", x, err)
	}
	if _, _, err := canonical([]byte(`{"a":1,"a":2}`)); err == nil {
		t.Error("accepted a repeated key")
	}
	// The example of the DSSE specification, with this payload type.
	if got := string(pae([]byte("hello world"))); got != "DSSEv1 40 "+payloadType+" 11 hello world" {
		t.Error(got, len(payloadType))
	}
}

// Keys are read the way standard tools write them.
func TestPublicKeyFile(t *testing.T) {
	pub, _ := key(t)
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	text := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	if k, err := PublicKey(text); err != nil || !k.Equal(pub) {
		t.Errorf("%v %v", k, err)
	}
	for _, bad := range [][]byte{nil, []byte("x"), append(bytes.Clone(text), text...), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der[1:]})} {
		if _, err := PublicKey(bad); err == nil {
			t.Errorf("accepted %.40q", bad)
		}
	}
}

// Every strategy's own claim, and a false claim of minimality.
func TestRecheckTriesTheDeletions(t *testing.T) {
	r := lab.Generate("mixed", 5)
	for _, s := range review.Strategies {
		d := review.Reduce(r, in("early"), in("safe"), s, review.Limits{Calls: 600})
		if same, still := review.Recheck(d, in("early"), in("safe")); !same || len(still) > 0 {
			t.Errorf("%s: same %v, still %v", s, same, still)
		}
		d.Reduced = d.Original
		if same, still := review.Recheck(d, in("early"), in("safe")); same || len(still) == 0 {
			t.Errorf("%s: a false claim passed", s)
		}
	}
}
