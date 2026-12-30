package main

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"ackfork/bench"
	"ackfork/evidence"
	"ackfork/external"
	"ackfork/history"
	"ackfork/lab"
	"ackfork/review"
)

// call runs a command inside this process and returns what it wrote to each stream.
func call(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	dir := t.TempDir()
	streams := [2]*os.File{}
	old := [2]*os.File{os.Stdout, os.Stderr}
	for i := range streams {
		f, err := os.Create(filepath.Join(dir, fmt.Sprint(i)))
		if err != nil {
			t.Fatal(err)
		}
		streams[i] = f
	}
	os.Stdout, os.Stderr = streams[0], streams[1]
	defer func() { os.Stdout, os.Stderr = old[0], old[1] }()
	code = dispatch(args)
	var text [2]string
	for i, f := range streams {
		f.Close()
		b, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		text[i] = string(b)
	}
	return code, text[0], text[1]
}

// tree copies the sources to a private folder, for commands that change the module
// they stand in. It becomes the working directory.
func tree(t *testing.T) string {
	t.Helper()
	root, err := review.ModuleRoot()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	skip := []string{".git", ".ackfork", ".claude", "docs", "web/node_modules", "web/test-results", "Claude outputs"}
	err = filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if e.IsDir() {
			if slices.Contains(skip, filepath.ToSlash(rel)) {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dir, rel), 0o755)
		}
		if !e.Type().IsRegular() || strings.HasSuffix(rel, ".zip") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, rel), b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	return dir
}

// buildArgs adds counters when GOCOVERDIR is set, so that runs of the compiled
// program can be measured apart from calls inside the test.
func buildArgs(bin string) []string {
	if os.Getenv("GOCOVERDIR") != "" {
		return []string{"build", "-cover", "-coverpkg=ackfork/...", "-o", bin, "."}
	}
	return []string{"build", "-o", bin, "."}
}

const examples = "../../examples/"

// Every command against every way it can end. A result goes to standard output, a
// refusal to standard error, and never both.
func TestCommandMatrix(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	put := func(name, text string) string {
		if err := os.WriteFile(at(name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return at(name)
	}
	recipe := func(name string, r lab.Recipe) string {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		return put(name, string(b))
	}
	last, _ := lab.Scenario("last-seat")
	future := last
	future.Schema = "ackfork.recipe/v9"
	hidden := recipe("hidden.json", lab.Generate("disk-failure", 56))
	twice, err := os.ReadFile(examples + "histories/violation.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(twice)), "\n")
	repeated := strings.Join(append(lines[:len(lines)-1:len(lines)-1], lines[len(lines)-2], `{"type":"end","count":99}`), "\n")

	for _, c := range []struct {
		name string
		code int
		out  string // on standard output
		err  string // on standard error
		args []string
	}{
		{"no command", exitInput, "", "ackfork <command>", nil},
		{"unknown command", exitInput, "", "ackfork <command>", []string{"bogus"}},
		{"help", exitOK, "", "-strategy", []string{"review", "-h"}},
		{"unknown flag", exitInput, "", "not defined", []string{"audit", "-x", "y"}},
		{"too many arguments", exitInput, "", "takes 1 argument", []string{"audit", "a", "b"}},

		{"audit legal", exitOK, "legal", "", []string{"audit", examples + "histories/valid.jsonl"}},
		{"audit violation", exitViolation, "double-confirmation", "", []string{"audit", examples + "histories/violation.jsonl"}},
		{"audit incomplete", exitInconclusive, "inconclusive", "", []string{"audit", examples + "histories/incomplete.jsonl"}},
		{"audit malformed", exitInput, "invalid", "", []string{"audit", examples + "histories/malformed.jsonl"}},
		{"audit other contract", exitInput, "unsupported", "", []string{"audit", examples + "histories/unsupported.jsonl"}},
		{"audit repeated record", exitInput, "used twice", "", []string{"audit", put("twice.jsonl", repeated)}},
		{"audit too large", exitInput, "", "larger than", []string{"audit", put("large.jsonl", strings.Repeat("x", history.MaxRows*512+1))}},
		{"audit no file", exitInput, "", "no-such-file", []string{"audit", at("no-such-file")}},
		{"audit to a case", exitViolation, "violation", "", []string{"audit", "-case", at("import.case.json"), examples + "histories/violation.jsonl"}},

		{"run safe", exitOK, "legal", "", []string{"run", "last-seat"}},
		{"run early", exitViolation, "violation", "", []string{"run", "-policy", "early", "last-seat"}},
		{"run silent", exitViolation, "failed", "", []string{"run", "-policy", "silent", "last-seat"}},
		{"run stopped early", exitInconclusive, "inconclusive", "", []string{"run", "-stop-at", "300", "last-seat"}},
		{"run on files", exitInconclusive, "digest", "", []string{"run", "-store", at("disks"), "-stop-at", "300", "last-seat"}},
		{"run other seed", exitOK, "legal", "", []string{"run", "-seed", "9", "-out", at("trace.json"), "last-seat"}},
		{"run unwritable", exitTool, "", "missing", []string{"run", "-out", at("missing/trace.json"), "last-seat"}},
		{"run unknown policy", exitInput, "", "policy", []string{"run", "-policy", "bogus", "last-seat"}},
		{"run future recipe", exitInput, "", "ackfork.recipe/v9", []string{"run", recipe("future.json", future)}},
		{"run broken recipe", exitInput, "", "ackfork:", []string{"run", put("broken.json", "{")}},

		{"generate", exitOK, `"seed": 3`, "", []string{"generate", "mixed", "3"}},
		{"generate family", exitOK, "disk-failure", "", []string{"generate", "disk-failure", "3"}},
		{"generate unknown", exitInput, "", "profiles are", []string{"generate", "bogus", "3"}},
		{"generate bad seed", exitInput, "", "seed", []string{"generate", "mixed", "x"}},
		{"scenarios", exitOK, "lagging-replica", "", []string{"scenarios"}},

		{"review fixed", exitOK, "fixed-on-this-case", "", []string{"review", "-in-process", "last-seat"}},
		{"review reduced", exitOK, "sign off   true", "", []string{"review", "-in-process", "-reduce", "-case", at("fixed.case.json"), "last-seat"}},
		{"review paired", exitOK, "sign off   true", "", []string{"review", "-in-process", "-reduce", "-strategy", "paired", "last-seat"}},
		{"review cut short", exitOK, "the limit was reached", "", []string{"review", "-in-process", "-reduce", "-budget", "12", "last-seat"}},
		{"review silent", exitViolation, "stalled", "", []string{"review", "-in-process", "-candidate", "silent", "last-seat"}},
		{"review refuse", exitViolation, "decision", "", []string{"review", "-in-process", "-candidate", "refuse", "last-seat"}},
		{"review nothing broken", exitViolation, "both-legal", "", []string{"review", "-in-process", "-baseline", "safe", "last-seat"}},
		{"review full fails, reduced passes", exitViolation, "sign off   false", "", []string{"review", "-in-process", "-candidate", "lost-write", "-reduce", "-strategy", "baseline-only", "-case", at("hidden.case.json"), hidden}},
		{"review unknown strategy", exitInput, "", "unknown strategy", []string{"review", "-in-process", "-reduce", "-strategy", "bogus", "last-seat"}},
		{"review tiny budget", exitInput, "", "budget", []string{"review", "-in-process", "-reduce", "-budget", "4", "last-seat"}},
		{"review unknown build", exitInput, "", "unknown policy", []string{"review", "-in-process", "-candidate", "bogus", "last-seat"}},
		{"review unwritable", exitTool, "", "missing", []string{"review", "-in-process", "-case", at("missing/x.json"), "last-seat"}},

		{"verify fixed", exitOK, "verified", "", []string{"verify", "-replay", at("fixed.case.json")}},
		{"verify hidden", exitOK, "sign off   false", "", []string{"verify", "-replay", at("hidden.case.json")}},
		{"verify import", exitOK, "audit", "", []string{"verify", at("import.case.json")}},
		{"verify garbage", exitInput, "invalid", "", []string{"verify", at("broken.json")}},
		{"verify future", exitInput, "unsupported", "", []string{"verify", put("future.case.json", `{"schema":"ackfork.case/v9"}`)}},
		{"report", exitOK, "opens offline", "", []string{"report", "-out", at("page.html"), at("fixed.case.json")}},
		{"report garbage", exitInput, "", "refusing", []string{"report", "-out", at("none.html"), at("broken.json")}},
		{"report unwritable", exitTool, "", "missing", []string{"report", "-out", at("missing/x.html"), at("fixed.case.json")}},

		{"sweep", exitOK, "ran 6", "", []string{"sweep", "-seeds", "3", "-policies", "safe,early", "-profiles", "mixed", "-out", at("sweep.jsonl")}},
		{"sweep again", exitOK, "ran 0, resumed 6", "", []string{"sweep", "-seeds", "3", "-policies", "safe,early", "-profiles", "mixed", "-out", at("sweep.jsonl")}},
		{"sweep unwritable", exitTool, "", "missing", []string{"sweep", "-seeds", "1", "-out", at("missing/s.jsonl")}},
		{"sweep unknown policy", exitInput, "", "unknown policy", []string{"sweep", "-policies", "bogus"}},
		{"sweep unknown profile", exitInput, "", "unknown profile", []string{"sweep", "-profiles", "bogus"}},
		{"explore", exitOK, "16 runs", "", []string{"explore", "-depth", "4", "last-seat"}},
		{"explore early", exitViolation, "violation", "", []string{"explore", "-policy", "early", "-start", "640", "-depth", "2", "last-seat"}},
		{"explore unknown", exitInput, "", "known scenario", []string{"explore", "bogus"}},

		{"serve in public", exitInput, "", "not a loopback", []string{"serve", "-addr", "0.0.0.0:0"}},
		{"external without targets", exitInput, "", "ackfork:", []string{"external", examples + "booking/last-seat.json"}},
		{"external bad experiment", exitInput, "", "ackfork:", []string{"external", at("broken.json")}},
		{"external unknown target", exitInput, "", "it names v1, v2", []string{"external", examples + "booking/last-seat.json", "-targets", examples + "booking/targets.json", "-baseline", "v1", "-candidate", "v9"}},
	} {
		code, out, errs := call(t, c.args...)
		if code != c.code || !strings.Contains(out, c.out) || !strings.Contains(errs, c.err) {
			t.Errorf("%s: exit %d, want %d\nstdout %.300s\nstderr %.300s", c.name, code, c.code, out, errs)
		}
		if c.err != "" && out != "" {
			t.Errorf("%s: refused, and still printed %.200s", c.name, out)
		}
		if c.err == "" && errs != "" {
			t.Errorf("%s: noise on standard error: %.200s", c.name, errs)
		}
	}
	if _, err := os.Stat(at("none.html")); err == nil {
		t.Error("a refused report left a file")
	}
	left, _ := filepath.Glob(at(".ackfork-*"))
	if len(left) > 0 {
		t.Errorf("unfinished files left: %v", left)
	}
}

// Machine output is one JSON value with nothing around it, and says the same as the exit code.
func TestJSONOutput(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "c.json")
	if code, _, errs := call(t, "review", "-in-process", "-case", file, "last-seat"); code != exitOK {
		t.Fatal(errs)
	}
	for _, args := range [][]string{
		{"audit", examples + "histories/violation.jsonl"},
		{"run", "last-seat"},
		{"scenarios"},
		{"generate", "mixed", "1"},
		{"review", "-in-process", "-reduce", "last-seat"},
		{"verify", file},
		{"report", "-out", filepath.Join(dir, "r.html"), file},
		{"sweep", "-seeds", "1", "-profiles", "normal", "-out", filepath.Join(dir, "s.jsonl")},
		{"explore", "-depth", "2", "last-seat"},
	} {
		_, out, _ := call(t, append(args, "-json")...)
		if !json.Valid([]byte(out)) {
			t.Errorf("%v: not JSON: %.200s", args, out)
		}
	}
	var x struct {
		Review  struct{ Decision string }
		Signoff struct{ OK bool }
	}
	_, out, _ := call(t, "review", "-in-process", "-json", "-candidate", "silent", "last-seat")
	if err := json.Unmarshal([]byte(out), &x); err != nil || x.Review.Decision != review.Stalled || x.Signoff.OK {
		t.Errorf("%v %+v", err, x)
	}
}

// An interrupted sweep leaves half a line. The next one repeats that run only.
func TestSweepContinuesAfterAnInterruption(t *testing.T) {
	file := filepath.Join(t.TempDir(), "s.jsonl")
	args := []string{"sweep", "-seeds", "4", "-profiles", "normal", "-policies", "safe", "-out", file}
	if code, _, errs := call(t, args...); code != exitOK {
		t.Fatal(errs)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, b[:len(b)-20], 0o600); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := call(t, args...); !strings.Contains(out, "ran 1, resumed 3") {
		t.Error(out)
	}
}

// A result that contradicts itself must not get a friendlier exit code.
// A level that was asked for and not reached is never a success.
func TestVerifyExitRules(t *testing.T) {
	for _, c := range []struct {
		status string
		asked  string
		want   int
	}{
		{evidence.Agreed, evidence.Rebuild, exitOK}, {evidence.Mismatch, evidence.Rebuild, exitViolation},
		{evidence.Missing, evidence.Rebuild, exitInconclusive}, {evidence.Unproven, evidence.Rebuild, exitInconclusive},
		{evidence.NotRun, evidence.Rebuild, exitInconclusive}, {evidence.None, evidence.Rebuild, exitInconclusive},
		{evidence.Missing, evidence.Replay, exitOK}, // nobody asked for the rebuild
	} {
		a := evidence.Assurance{Levels: []evidence.Level{{Name: evidence.Replay, Status: evidence.Agreed}, {Name: evidence.Rebuild, Status: c.status}}}
		a.Status, a.Consistent = "verified", true
		if got := verifyExit(a, []string{c.asked}); got != c.want {
			t.Errorf("%s, asked for %s: exit %d, want %d", c.status, c.asked, got, c.want)
		}
	}
}

func TestExitCodeRules(t *testing.T) {
	legal := review.Side{Contract: history.Report{Status: "legal"}}
	legal.Progress.Status, legal.Invariants.Status, legal.Evidence.Status = "satisfied", "passed", "complete"
	for name, c := range map[string]struct {
		edit    func(*review.Side)
		stopped bool
		want    int
	}{
		"fine":             {func(*review.Side) {}, false, exitOK},
		"stopped":          {func(*review.Side) {}, true, exitInconclusive},
		"broken protocol":  {func(s *review.Side) { s.Invariants.Status = "violation" }, true, exitViolation},
		"missed deadline":  {func(s *review.Side) { s.Progress.Status = "failed" }, false, exitViolation},
		"partial evidence": {func(s *review.Side) { s.Evidence.Status, s.Progress.Status = "partial", "failed" }, false, exitInconclusive},
		"checkers differ":  {func(s *review.Side) { s.Contract.Status = "tool-error" }, false, exitTool},
	} {
		s := legal
		c.edit(&s)
		if got := runExit(s, c.stopped); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
	for status, want := range map[string]int{external.Held: exitOK, external.CandidateBroke: exitViolation, external.CandidateSilent: exitViolation,
		external.NothingBroke: exitViolation, external.Flaky: exitInconclusive, external.Inconclusive: exitInconclusive, "": exitViolation} {
		if got := externalExit(external.Verdict{Status: status}); got != want {
			t.Errorf("external %q: %d, want %d", status, got, want)
		}
	}
}

func TestBenchCommand(t *testing.T) {
	out := filepath.Join(t.TempDir(), "b.json")
	code, text, errs := call(t, "bench", "-seeds", "12", "-cases", "1", "-out", out)
	if code != exitOK || !strings.Contains(text, "sign off") || !strings.Contains(text, "hybrid") {
		t.Errorf("exit %d\n%.500s\n%s", code, text, errs)
	}
	var saved struct{ Rows []bench.ShrinkRow }
	if b, err := os.ReadFile(out); err != nil || json.Unmarshal(b, &saved) != nil || len(saved.Rows) == 0 {
		t.Errorf("saved results: %v, %d rows", err, len(saved.Rows))
	}
	if code, _, _ := call(t, "bench", "-seeds", "1", "-held-out", "no-such-corpus"); code != exitInput {
		t.Errorf("missing corpus: %d", code)
	}
}

// Separate programs, registration, export and the exported test, all in a copy
// of the module, so the owner's list of builds stays as it is.
func TestSeparateBuildsFromACopy(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles every build")
	}
	dir := tree(t)
	if code, _, errs := call(t, "review", "last-seat"); code != exitInput || !strings.Contains(errs, "ackfork build") {
		t.Errorf("review before build: %d %s", code, errs)
	}
	if code, out, errs := call(t, "build"); code != exitOK || !strings.Contains(out, "lost-write") {
		t.Fatalf("build: %d %s", code, errs)
	}
	bin := filepath.Join(dir, ".ackfork", "bin", "safe")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if code, out, errs := call(t, "register", "mine", bin, "-json"); code != exitOK || !strings.Contains(out, `"separate": true`) {
		t.Errorf("register: %d %s %s", code, out, errs)
	}
	if code, _, _ := call(t, "register", "mine", filepath.Join(dir, "go.mod")); code != exitInput {
		t.Errorf("registered something that is not a build: %d", code)
	}
	if code, _, _ := call(t, "register", "../x", bin); code != exitInput {
		t.Errorf("registered a path as an ID: %d", code)
	}
	code, out, errs := call(t, "review", "-candidate", "safe", "-reduce", "-export", "from-test", "-check-export", "last-seat", "-json")
	var x struct {
		Review   struct{ Separate bool }
		Outcomes []review.Outcome
	}
	if err := json.Unmarshal([]byte(out), &x); code != exitOK || err != nil || !x.Review.Separate || len(x.Outcomes) != 4 {
		t.Fatalf("export: %d %v %s", code, err, errs)
	}
	for _, o := range x.Outcomes { // each build must fail for its own reason
		if !o.AsExpected {
			t.Errorf("%s: %s", o.Target, o.Output)
		}
	}
	sealAndVerify(t, dir)
	if code, _, _ := call(t, "review", "-in-process", "-candidate", "silent", "-export", "nope", "last-seat"); code != exitInput {
		t.Errorf("exported something that is not a fix: %d", code)
	}
	if _, err := os.Stat(filepath.Join("regress", "cases", "nope")); err == nil {
		t.Error("a refused export left files")
	}

	if _, err := exec.LookPath("python"); err != nil {
		if _, err := exec.LookPath("python3"); err != nil && os.Getenv("CI") == "" {
			t.Skip("NOT TESTED: Python is not installed")
		}
	}
	args := []string{"external", "examples/booking/last-seat.json", "-targets", "examples/booking/targets.json", "-repeat", "2"}
	code, out, errs = call(t, append(args, "-baseline", "v1", "-candidate", "v2", "-out", "e.json", "-export", "again")...)
	if code != exitOK || !strings.Contains(out, external.Held) || !strings.Contains(out, "Internal invariants") {
		t.Errorf("external: %d %s %s", code, out, errs)
	}
	if b, err := exec.Command("go", "vet", "./regress/services/again").CombinedOutput(); err != nil {
		t.Errorf("exported service test: %s", b)
	}
	if code, out, _ := call(t, "verify", "e.json"); code != exitOK || !strings.Contains(out, external.Held) {
		t.Errorf("verify evidence: %d %s", code, out)
	}
	if code, _, _ := call(t, "verify", "-replay", "e.json"); code != exitInconclusive {
		t.Errorf("replayed an outside service: %d", code)
	}
	if code, _, errs := call(t, "seal", "e.json", "-export", "again", "-out", "e.sealed.json"); code != exitOK {
		t.Errorf("seal evidence: %d %s", code, errs)
	}
	if code, out, errs := call(t, "verify", "-targets", "examples/booking/targets.json", "-repeat", "2", "e.sealed.json"); code != exitOK || !strings.Contains(out, "rerun      agreed") {
		t.Errorf("fresh runs: %d %s %s", code, out, errs)
	}
	source, err := os.ReadFile("examples/booking/v2/booking.py")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("examples/booking/v2/booking.py", append(source, "\n# changed\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := call(t, "verify", "-targets", "examples/booking/targets.json", "-repeat", "2", "e.sealed.json"); code != exitInconclusive || !strings.Contains(out, "not the recorded ones") {
		t.Errorf("fresh runs of other files: %d %s", code, out)
	}
	if code, _, _ := call(t, append(args, "-baseline", "v2", "-candidate", "v1", "-export", "bad")...); code != exitViolation {
		t.Errorf("a candidate that breaks: %d", code)
	}
}

// The exit code and the printed levels must say the same as the JSON.
func sealAndVerify(t *testing.T, dir string) {
	t.Helper()
	save := func(name, kind string, der []byte, err error) string {
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	keys := func(name string) (private, public string) {
		pub, k, err := ed25519.GenerateKey(rand.Reader) // lives as long as the test
		if err != nil {
			t.Fatal(err)
		}
		der, err := x509.MarshalPKCS8PrivateKey(k)
		private = save(name+".pem", "PRIVATE KEY", der, err)
		der, err = x509.MarshalPKIXPublicKey(pub)
		return private, save(name+".pub", "PUBLIC KEY", der, err)
	}
	private, public := keys("mine")
	_, other := keys("other")
	if code, _, errs := call(t, "review", "-reduce", "-case", "c.json", "last-seat"); code != exitOK {
		t.Fatal(errs)
	}
	for _, args := range [][]string{{"c.json", "-out", "plain.json"}, {"c.json", "-out", "signed.json", "-sign", private, "-export", "from-test"}} {
		if code, _, errs := call(t, append([]string{"seal"}, args...)...); code != exitOK {
			t.Fatal(errs)
		}
	}
	b, err := os.ReadFile("signed.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("bad.json", bytes.Replace(b, []byte(`"seed":`), []byte(`"seed":1`), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		code  int
		level string
		args  []string
	}{
		{"everything", exitOK, "publisher authenticated", []string{"-replay", "-rebuild", "-trust", public, "signed.json"}},
		{"not signed is fine when nobody asks", exitOK, "publisher unsigned", []string{"-replay", "plain.json"}},
		{"not signed", exitViolation, "publisher unsigned", []string{"-trust", public, "plain.json"}},
		{"no key given", exitOK, "publisher unknown-signer", []string{"signed.json"}},
		{"another signer", exitViolation, "publisher wrong-signer", []string{"-trust", other, "signed.json"}},
		{"changed", exitViolation, "integrity altered", []string{"bad.json"}},
		{"rebuild without a manifest", exitInconclusive, "rebuild not-run", []string{"-rebuild", "c.json"}},
	} {
		code, out, errs := call(t, append([]string{"verify"}, c.args...)...)
		words := strings.Join(strings.Fields(out), " ")
		if code != c.code || !strings.Contains(words, c.level) {
			t.Errorf("%s: exit %d, want %d, %q\n%s%s", c.name, code, c.code, c.level, out, errs)
		}
		machine, out, _ := call(t, append([]string{"verify", "-json"}, c.args...)...)
		var a evidence.Assurance
		if err := json.Unmarshal([]byte(out), &a); err != nil || machine != code {
			t.Fatalf("%s: %v, exit %d and %d", c.name, err, code, machine)
		}
		for _, l := range a.Levels {
			if !strings.Contains(words, l.Name+" "+l.Status) {
				t.Errorf("%s: the text does not say %s %s", c.name, l.Name, l.Status)
			}
		}
	}
	for _, args := range [][]string{{"seal", "c.json"}, {"seal", "bad.json", "-out", "x.json"}, {"seal", "c.json", "-out", "x.json", "-sign", public}, {"verify", "-trust", private, "signed.json"}} {
		if code, _, errs := call(t, args...); code != exitInput || errs == "" {
			t.Errorf("%v: %d %s", args, code, errs)
		}
	}
	if code, _, errs := call(t, "report", "-out", "sealed.html", "signed.json"); code != exitOK {
		t.Errorf("report of a sealed case: %s", errs)
	}
}

// The compiled program, a real port, and the page it serves.
func TestServeAnswersOnLoopback(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	if code, _, errs := call(t, "serve", "-addr", busy.Addr().String()); code != exitTool || errs == "" {
		t.Errorf("a port in use: %d %s", code, errs)
	}

	bin := filepath.Join(t.TempDir(), "ackfork.exe")
	if out, err := exec.Command("go", buildArgs(bin)...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	cmd := exec.Command(bin, "serve", "-addr", "127.0.0.1:0")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	url := ""
	for sc := bufio.NewScanner(out); url == "" && sc.Scan(); {
		if i := strings.Index(sc.Text(), "http://"); i >= 0 {
			url = sc.Text()[i:]
		}
	}
	client := &http.Client{Timeout: 10 * time.Second}
	res, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("page: %s", res.Status)
	}
	res, err = client.Post(url+"/api/info", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var info struct{ Local bool }
	if err := json.NewDecoder(res.Body).Decode(&info); err != nil || !info.Local {
		t.Errorf("info: %v %+v", err, info)
	}
}

// What an independent review of the commands found hard to use or misleading.
func TestAnswersSayWhatToDo(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	history, err := os.ReadFile("../../examples/histories/valid.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	sheet := put("fixed.json", nil)
	if code, _, e := call(t, "review", "last-seat", "-in-process", "-case", sheet); code != exitOK {
		t.Fatal(e)
	}
	b, _ := os.ReadFile(sheet)
	bad := put("bad.json", bytes.Replace(b, []byte(`"receipt":"A17-`), []byte(`"receipt":"A18-`), 1))
	proof, exp := "../../docs/evidence/v2/external-last-seat.json", "../../examples/booking/last-seat.json"
	if _, err := os.Stat(exp); err != nil {
		t.Fatal(err)
	}
	sealed := filepath.Join(dir, "sealed.json")
	if code, _, e := call(t, "seal", sheet, "-out", sealed); code != exitOK {
		t.Fatal(e)
	}
	for _, c := range []struct {
		code     int
		want     string
		unwanted string
		args     []string
	}{
		{exitViolation, "withheld", "true.", []string{"verify", bad}},
		{exitInput, "not a case or evidence file", "altered", []string{"verify", put("empty.json", nil)}},
		{exitInput, "not a case or evidence file", "altered", []string{"verify", put("junk.bin", []byte{0, 1, 2})}},
		{exitInput, "not a case or evidence file", "altered", []string{"verify", put("object.json", []byte("{}"))}},
		{exitInput, "ackfork audit", "altered", []string{"verify", put("history.jsonl", history)}},
		{exitInput, "ackfork verify", "", []string{"audit", sheet}},
		{exitInput, "ackfork verify", "", []string{"audit", sealed}},
		{exitInput, "at least 1", "", []string{"sweep", "-seeds", "0", "-out", filepath.Join(dir, "s.jsonl")}},
		{exitOK, "s.jsonl", "", []string{"sweep", "-seeds", "1", "-policies", "safe", "-profiles", "normal", "-out", filepath.Join(dir, "s.jsonl")}},
		{exitInconclusive, "exit 2: -replay", "", []string{"verify", proof, "-replay"}},
		{exitInput, "-targets", "open :", []string{"external", exp}},
		{exitInput, "it names v1, v2", "", []string{"external", exp, "-targets", "../../examples/booking/targets.json", "-baseline", "v9", "-candidate", "v2"}},
		{exitInput, "-repeat", "", []string{"external", exp, "-targets", "../../examples/booking/targets.json", "-baseline", "v1", "-candidate", "v2", "-repeat", "0"}},
		{exitInput, "two different versions", "", []string{"external", exp, "-targets", "../../examples/booking/targets.json", "-baseline", "v1", "-candidate", "v1"}},
		{exitInput, "short lowercase words", "", []string{"external", exp, "-targets", "../../examples/booking/targets.json", "-baseline", "v1", "-candidate", "v2", "-export", "../x"}},
		{exitInput, "already sealed", "", []string{"seal", sealed, "-out", filepath.Join(dir, "again.json")}},
		{exitInput, "whole number", "ParseInt", []string{"generate", "mixed", "x"}},
		{exitInput, `no command "sweeep"`, "", []string{"sweeep"}},
		{exitInput, "not an AckFork build", "build :", []string{"register", "foo", sheet}},
	} {
		code, out, e := call(t, c.args...)
		if out += e; code != c.code || !strings.Contains(out, c.want) || c.unwanted != "" && strings.Contains(out, c.unwanted) {
			t.Errorf("%v: exit %d, want %d and %q\n%.700s", c.args, code, c.code, c.want, out)
		}
	}
}

// An exported test is somebody's regression. Another case must not take its place unasked.
func TestExportKeepsAnotherTest(t *testing.T) {
	tree(t)
	const f = "regress/cases/last-seat/fixture.json"
	old, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"review", "second-buyer", "-in-process", "-baseline", "crossed", "-export", "last-seat"}
	code, _, e := call(t, args...)
	if now, _ := os.ReadFile(f); code != exitInput || !strings.Contains(e, "-force") || !bytes.Equal(old, now) {
		t.Errorf("exit %d, same file %v, %s", code, bytes.Equal(old, now), e)
	}
	if code, _, e = call(t, append(args, "-force")...); code != exitOK {
		t.Error(e)
	}
	if code, _, e = call(t, args...); code != exitOK { // the same test again changes nothing
		t.Error(e)
	}
}
