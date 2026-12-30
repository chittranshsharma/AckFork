package external

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The test program doubles as a service with a chosen fault. It shares only the
// protocol with the runner, over a real process boundary and a real socket.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "serve-as" {
		serveAs(os.Args[2])
		return
	}
	os.Exit(m.Run())
}

func serveAs(fault string) {
	data := os.Getenv("ACKFORK_DATA")
	switch fault {
	case "silent-start":
		_, _ = io.ReadAll(os.Stdin)
		return
	case "chatty":
		fmt.Println(strings.Repeat("x", 10_000))
		return
	case "elsewhere":
		fmt.Println(`{"protocol":"ackfork.service/v1","url":"http://example.com:80"}`)
		_, _ = io.ReadAll(os.Stdin)
		return
	case "future":
		fmt.Println(`{"protocol":"ackfork.service/v9","url":"http://127.0.0.1:1"}`)
		return
	}
	go func() { _, _ = io.ReadAll(os.Stdin); os.Exit(1) }()
	var mu sync.Mutex
	met := 0
	seat := filepath.Join(data, "seat")
	owner := func() string { b, _ := os.ReadFile(seat); return string(b) }
	mux := http.NewServeMux()
	on := func(path string, f func(ask map[string]any) any) {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			var ask map[string]any
			_ = json.NewDecoder(r.Body).Decode(&ask)
			if r.Header.Get("X-AckFork-Token") != os.Getenv("ACKFORK_TOKEN") {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			v := f(ask)
			if e, ok := v.(error); ok {
				w.WriteHeader(http.StatusInternalServerError)
				v = map[string]any{"error": map[string]string{"code": e.Error(), "message": "x"}}
			}
			if s, ok := v.(string); ok {
				_, _ = io.WriteString(w, s)
				return
			}
			_ = json.NewEncoder(w).Encode(v)
		})
	}
	on("/describe", func(map[string]any) any {
		d := Description{Protocol, "fake", "1", []string{"reserve", "read"}, []string{"door"}, true}
		if fault == "plain" {
			d.Barriers, d.Restart = []string{}, false
		}
		return d
	})
	on("/reset", func(map[string]any) any {
		if fault == "stale" {
			_ = os.WriteFile(seat, []byte("yesterday"), 0o600)
		}
		return struct{}{}
	})
	on("/barrier", func(map[string]any) any {
		if fault == "refuses" {
			return errors.New("unsupported")
		}
		return struct{}{}
	})
	on("/arrived", func(map[string]any) any {
		mu.Lock()
		defer mu.Unlock()
		if fault == "nobody-met" {
			met = 1
		}
		return map[string]int{"arrived": met}
	})
	on("/invoke", func(ask map[string]any) any {
		mu.Lock()
		defer mu.Unlock()
		if ask["operation"] == "read" {
			if o := owner(); o != "" {
				return map[string]string{"result": "owned", "owner": o}
			}
			return map[string]string{"result": "free"}
		}
		met++
		buyer := ask["buyer"].(string)
		switch fault {
		case "exits":
			os.Exit(3)
		case "malformed":
			return "{not json"
		case "nonsense":
			return map[string]string{"result": "sure"}
		case "huge":
			return strings.Repeat("y", maxReply+1)
		case "errors":
			return errors.New("disk-full")
		case "hangs":
			mu.Unlock()
			time.Sleep(3 * time.Second)
			mu.Lock()
		case "race", "nobody-met", "sometimes":
			if fault != "sometimes" || len(os.Getenv("ACKFORK_TOKEN")) > 0 && os.Getenv("ACKFORK_TOKEN")[0] < '8' {
				return map[string]string{"result": "confirmed", "owner": buyer, "receipt": "r-" + buyer}
			}
		case "forgets": // a restart loses the seat, because it was only in memory
			return map[string]string{"result": "confirmed", "owner": buyer, "receipt": "r-" + buyer}
		}
		if o := owner(); o != "" && o != buyer {
			return map[string]string{"result": "occupied", "owner": o}
		}
		_ = os.WriteFile(seat, []byte(buyer), 0o600)
		return map[string]string{"result": "confirmed", "owner": buyer, "receipt": "r-" + buyer}
	})
	on("/shutdown", func(map[string]any) any {
		if fault != "stays" {
			time.AfterFunc(20*time.Millisecond, func() { os.Exit(0) })
		}
		return struct{}{}
	})
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	b, _ := json.Marshal(map[string]string{"protocol": Protocol, "url": "http://" + l.Addr().String()})
	fmt.Println(string(b))
	_ = http.Serve(l, mux)
}

func fake(t *testing.T, fault string) *Program {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return &Program{ID: fault, Label: fault, Command: []string{self, "serve-as", fault}, dir: t.TempDir()}
}

func example(t *testing.T, name string) Experiment {
	t.Helper()
	b, err := os.ReadFile("../examples/booking/" + name)
	if err != nil {
		t.Fatal(err)
	}
	e, err := DecodeExperiment(b)
	if err != nil {
		t.Fatal(err)
	}
	return *e
}

// lastSeat is the shipped workload with the barrier the fakes offer.
func lastSeat(t *testing.T) Experiment {
	e := example(t, "last-seat.json")
	e.Steps[0].Barrier = &Barrier{"door", 2}
	e.Deadline = 1000
	return e
}

func one(t *testing.T, fault string, e Experiment) (Run, Outcome) {
	t.Helper()
	r := fake(t, fault).once(context.Background(), &e, Coordinated, 1)
	return r, r.judge(&e)
}

func TestMisbehavingServicesNeverLookFine(t *testing.T) {
	t.Parallel()
	for fault, want := range map[string]struct{ code, result string }{
		"good":       {"", Kept},
		"race":       {"", Broke},
		"hangs":      {"", Silent},
		"exits":      {"service-exited", Unusable},
		"malformed":  {"malformed-reply", Unusable},
		"nonsense":   {"malformed-reply", Unusable},
		"huge":       {"malformed-reply", Unusable},
		"errors":     {"service-error", Unusable},
		"stale":      {"stale-state", Unusable},
		"refuses":    {"unsupported", Unusable},
		"chatty":     {"not-ready", Unusable},
		"elsewhere":  {"not-local", Unusable},
		"future":     {"unsupported", Unusable},
		"stays":      {"no-shutdown", Unusable},
		"nobody-met": {"", Broke},
	} {
		t.Run(fault, func(t *testing.T) {
			t.Parallel()
			r, o := one(t, fault, lastSeat(t))
			code := ""
			if r.Problem != nil {
				code = r.Problem.Code
			}
			if code != want.code || o.Result != want.result {
				t.Errorf("%s, problem %v, want %+v", o.Result, r.Problem, want)
			}
			if fault == "nobody-met" && o.Planned {
				t.Error("a schedule that did not happen counted as planned")
			}
		})
	}
}

func TestRunsLeaveNothingBehind(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Setenv("TEMP", dir)
	t.Setenv("TMP", dir)
	for _, fault := range []string{"good", "exits", "hangs", "stays", "chatty"} {
		one(t, fault, lastSeat(t))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	e := lastSeat(t)
	start := time.Now()
	r := fake(t, "hangs").once(ctx, &e, Coordinated, 1)
	if r.Problem == nil || r.Problem.Code != "stopped" || time.Since(start) > 2*time.Second {
		t.Errorf("cancelled run: %v after %v", r.Problem, time.Since(start))
	}
	left, err := os.ReadDir(dir)
	if err != nil || len(left) > 0 {
		t.Errorf("left behind: %v %v", left, err)
	}
}

func TestRestartKeepsOrLosesData(t *testing.T) {
	t.Parallel()
	e := example(t, "retry-restart.json")
	e.Deadline = 1000
	if r, o := one(t, "good", e); o.Result != Kept || r.Restarts != 1 {
		t.Errorf("good: %+v %v", o, r.Problem)
	}
	if _, o := one(t, "forgets", e); o.Result != Broke {
		t.Errorf("a lost seat after a restart: %+v", o)
	}
}

func TestVerdicts(t *testing.T) {
	t.Parallel()
	compare := func(base, cand string, repeat int) (*Evidence, error) {
		return Compare(context.Background(), lastSeat(t), fake(t, base), fake(t, cand), repeat, nil)
	}
	for _, c := range []struct{ base, cand, want string }{
		{"race", "good", Held},
		{"good", "race", CandidateBroke},
		{"race", "hangs", CandidateSilent},
		{"good", "stays", ""}, // refused while describing itself
		{"race", "malformed", Inconclusive},
		{"nobody-met", "good", Inconclusive},
	} {
		t.Run(c.base+" "+c.cand, func(t *testing.T) {
			t.Parallel()
			e, err := compare(c.base, c.cand, 2)
			if c.want == "" {
				if err == nil {
					t.Error("accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if e.Verdict.Status != c.want {
				t.Errorf("%s: %v", e.Verdict.Status, e.Verdict.Reasons)
			}
		})
	}
	same := fake(t, "good")
	twin := *same
	twin.ID = "twin"
	if e, err := Compare(context.Background(), lastSeat(t), same, &twin, 2, nil); err != nil || e.Verdict.Status != NothingBroke {
		t.Errorf("two good versions: %v %v", e, err)
	}
	if e, err := compare("race", "good", 1); err != nil || e.Verdict.Status != Inconclusive {
		t.Errorf("a single run: %v", err)
	}
	if _, err := compare("race", "plain", 2); err == nil || !strings.Contains(err.Error(), "barrier door") {
		t.Errorf("a missing barrier: %v", err)
	}
}

// A baseline that fails now and then is not a reproduction.
func TestUnsteadyBaselineIsFlaky(t *testing.T) {
	t.Parallel()
	e := &Evidence{Schema: EvidenceSchema, Experiment: lastSeat(t), Repeat: 3, Baseline: Target{ID: "race"}, Candidate: Target{ID: "good"}}
	for n := 1; n <= 3; n++ {
		for _, m := range []string{Coordinated, Free} {
			for _, id := range []string{"race", "good"} {
				run := fake(t, map[bool]string{true: "race", false: "good"}[id == "race" && n != 2])
				r := run.once(context.Background(), &e.Experiment, m, n)
				r.Target = id
				e.Runs = append(e.Runs, r)
			}
		}
	}
	if v, _ := e.Judge(); v.Status != Flaky {
		t.Errorf("%s %v", v.Status, v.Reasons)
	}
}

func booking(t *testing.T) map[string]*Program {
	t.Helper()
	p, err := Programs("../examples/booking/targets.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := p["v1"].find(); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal(err)
		}
		t.Skip("NOT TESTED: Python is not installed")
	}
	return p
}

func TestPythonExample(t *testing.T) {
	t.Parallel()
	p := booking(t)
	e, err := Compare(context.Background(), example(t, "last-seat.json"), p["v1"], p["v2"], 3, nil)
	if err != nil {
		t.Fatal(err)
	}
	if e.Verdict.Status != Held {
		t.Fatalf("%s %v", e.Verdict.Status, e.Verdict.Reasons)
	}
	b, _ := json.Marshal(e)
	if _, err := Decode(b); err != nil {
		t.Errorf("own evidence refused: %v", err)
	}
	cwd, _ := os.Getwd()
	for _, private := range []string{cwd, filepath.ToSlash(cwd), os.TempDir(), "adapter.py v1", `"command"`} {
		if strings.Contains(string(b), strings.ReplaceAll(private, `\`, `\\`)) {
			t.Errorf("evidence contains %q", private)
		}
	}
	for _, id := range []string{"v1", "v2"} {
		for _, fault := range []string{"drop-request", "drop-reply"} {
			e := example(t, "loss.json")
			e.Steps[0].Fault = fault
			if bad, err := Check(context.Background(), e, p[id], 1); err != nil || len(bad) > 0 {
				t.Errorf("%s %s: %v %v", id, fault, bad, err)
			}
		}
		if bad, err := Check(context.Background(), example(t, "retry-restart.json"), p[id], 1); err != nil || len(bad) > 0 {
			t.Errorf("%s after a restart: %v %v", id, bad, err)
		}
	}
}

func TestEvidenceIsJudgedNotBelieved(t *testing.T) {
	t.Parallel()
	e, err := Compare(context.Background(), lastSeat(t), fake(t, "race"), fake(t, "good"), 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(e)
	fresh := func() *Evidence {
		e, err := Decode(b)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	for name, change := range map[string]func(*Evidence){
		"better word":     func(e *Evidence) { e.Verdict.Status = "fixed" },
		"dropped run":     func(e *Evidence) { e.Runs = e.Runs[1:] },
		"repeated run":    func(e *Evidence) { e.Runs[0].N = e.Runs[2].N },
		"other version":   func(e *Evidence) { e.Runs[0].Target = "nobody" },
		"missed barrier":  func(e *Evidence) { e.Runs[0].Arrived = []int{1} },
		"hidden problem":  func(e *Evidence) { e.Runs[1].Problem = &Problem{"x", "y"} },
		"swapped history": func(e *Evidence) { e.Runs[1].History = e.Runs[0].History },
		"empty history":   func(e *Evidence) { e.Runs[1].History = "" },
		"changed client": func(e *Evidence) {
			e.Runs[0].History = strings.Replace(e.Runs[0].History, `"client":"asha"`, `"client":"renamed"`, 1)
		},
		"other workload": func(e *Evidence) { e.Experiment.Steps = e.Experiment.Steps[:1] },
		"future schema":  func(e *Evidence) { e.Schema = "ackfork.external-evidence/v2" },
		"one ID":         func(e *Evidence) { e.Candidate.ID = e.Baseline.ID },
		"too many":       func(e *Evidence) { e.Repeat = MaxRuns + 1 },
	} {
		x := fresh()
		change(x)
		c, _ := json.Marshal(x)
		if _, err := Decode(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := Decode([]byte(strings.Replace(string(b), `{"schema"`, `{"extra":1,"schema"`, 1))); err == nil {
		t.Error("unknown field accepted")
	}
}

func TestBadInputs(t *testing.T) {
	good := lastSeat(t)
	for name, change := range map[string]func(*Experiment){
		"no steps":         func(e *Experiment) { e.Steps = nil },
		"no deadline":      func(e *Experiment) { e.Deadline = 0 },
		"long deadline":    func(e *Experiment) { e.Deadline = 1 << 20 },
		"empty step":       func(e *Experiment) { e.Steps = append(e.Steps, Step{}) },
		"barrier of one":   func(e *Experiment) { e.Steps[0].Barrier = &Barrier{"door", 1} },
		"barrier too wide": func(e *Experiment) { e.Steps[0].Barrier = &Barrier{"door", 3} },
		"unknown call":     func(e *Experiment) { e.Steps[0].Calls = []Call{{"a", "cancel", "", "r"}} },
		"no buyer":         func(e *Experiment) { e.Steps[0].Calls = []Call{{"a", "reserve", "", "r"}} },
		"reused request":   func(e *Experiment) { e.Steps[1].Calls = []Call{{"a", "read", "", "req-asha"}} },
		"too many calls":   func(e *Experiment) { e.Steps[1].Calls = make([]Call, maxCalls+1) },
		"future schema":    func(e *Experiment) { e.Schema = "ackfork.experiment/v2" },
	} {
		b, _ := json.Marshal(good)
		var e Experiment
		_ = json.Unmarshal(b, &e)
		change(&e)
		b, _ = json.Marshal(e)
		if _, err := DecodeExperiment(b); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	dir := t.TempDir()
	for name, text := range map[string]string{
		"no command":   `{"schema":"ackfork.targets/v1","targets":[{"id":"a","label":"A","command":[]}]}`,
		"file outside": `{"schema":"ackfork.targets/v1","targets":[{"id":"a","label":"A","command":["x"],"files":["../x"]}]}`,
		"twice":        `{"schema":"ackfork.targets/v1","targets":[{"id":"a","label":"A","command":["x"]},{"id":"a","label":"A","command":["x"]}]}`,
		"future":       `{"schema":"ackfork.targets/v2","targets":[]}`,
	} {
		f := filepath.Join(dir, "t.json")
		_ = os.WriteFile(f, []byte(text), 0o600)
		if _, err := Programs(f); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	p := &Program{ID: "x", Command: []string{"no-such-program-here"}}
	var known *Problem
	if err := p.find(); !errors.As(err, &known) || known.Code != "no-program" {
		t.Errorf("missing program: %v", err)
	}
}

func TestExportStaysInsideTheTree(t *testing.T) {
	root := t.TempDir()
	e := &Evidence{Experiment: lastSeat(t), Baseline: Target{ID: "a"}, Candidate: Target{ID: "b"}}
	if _, err := Export(root, "../up", filepath.Join(root, "targets.json"), e); err == nil {
		t.Error("bad name accepted")
	}
	if _, err := Export(root, "fine", filepath.Join(filepath.Dir(root), "elsewhere.json"), e); err == nil {
		t.Error("targets outside the tree accepted")
	}
	if _, err := Export(root, "fine", filepath.Join(root, "targets.json"), e); err != nil {
		t.Error(err)
	}
}

// The point of this package is that it knows nothing about the lab.
func TestNothingFromTheLab(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "ackfork/external").Output()
	if err != nil {
		t.Skip("go tool unavailable")
	}
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	for sc.Scan() {
		if p := sc.Text(); strings.HasPrefix(p, "ackfork/") && p != "ackfork/external" && p != "ackfork/capture" && p != "ackfork/history" {
			t.Errorf("depends on %s", p)
		}
	}
}
