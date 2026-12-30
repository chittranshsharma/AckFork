package external

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"ackfork/capture"
)

var targetID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

const (
	readyWait = 15 * time.Second
	runWait   = 60 * time.Second // more than any one call may take
	maxReply  = 64 << 10
)

// Program is how to start a version. It comes from a file the owner names on the
// command line, never from an evidence file or a request.
type Program struct {
	ID      string   `json:"id"`
	Label   string   `json:"label"`
	Command []string `json:"command"` // the first word is looked up on PATH
	Files   []string `json:"files"`   // relative to the targets file, hashed into the evidence
	dir     string
	path    string
}

// Programs reads an owner's targets file. Commands start in its folder.
func Programs(path string) (map[string]*Program, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f struct {
		Schema  string     `json:"schema"`
		Targets []*Program `json:"targets"`
	}
	if err := strict(b, &f, TargetsSchema); err != nil {
		return nil, fmt.Errorf("targets: %w", err)
	}
	dir, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	out := map[string]*Program{}
	for _, p := range f.Targets {
		if !targetID.MatchString(p.ID) || out[p.ID] != nil || !short(p.Label) || len(p.Command) == 0 {
			return nil, fmt.Errorf("target %q needs its own short ID, a label and a command", p.ID)
		}
		for _, name := range p.Files {
			if !filepath.IsLocal(name) {
				return nil, fmt.Errorf("target %s: file %q must be inside the folder of the targets file", p.ID, name)
			}
		}
		p.dir = dir
		out[p.ID] = p
	}
	return out, nil
}

// find resolves the command. Some systems call Python 3 only python3.
func (p *Program) find() error {
	if p.path != "" {
		return nil
	}
	path, err := exec.LookPath(p.Command[0])
	if err != nil && p.Command[0] == "python" {
		path, err = exec.LookPath("python3")
	}
	if err != nil {
		return &Problem{"no-program", p.Command[0] + " is not installed"}
	}
	p.path = path
	return nil
}

// service is one running process.
type service struct {
	cmd   *exec.Cmd
	stdin io.Closer
	done  chan struct{} // closed when the process has ended
	url   string
	token string
	http  *http.Client
	notes *tail
}

// tail keeps the first bytes a service writes to standard error, for the owner's
// terminal. They may hold local paths, so they never enter the evidence.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, b[:min(len(b), 4096-len(t.b))]...)
	return len(b), nil
}

// start launches the program on a data folder and waits for its ready line.
func (p *Program) start(ctx context.Context, data string) (*service, error) {
	if err := p.find(); err != nil {
		return nil, err
	}
	secret := make([]byte, 16)
	_, _ = rand.Read(secret)
	s := &service{token: hex.EncodeToString(secret), done: make(chan struct{}), notes: &tail{}}
	s.cmd = exec.Command(p.path, p.Command[1:]...)
	s.cmd.Dir = p.dir
	s.cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + data, "TMPDIR=" + data, "TEMP=" + data, "TMP=" + data,
		"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "ACKFORK_DATA=" + data, "ACKFORK_TOKEN=" + s.token}
	s.cmd.Stderr = s.notes
	s.cmd.WaitDelay = 2 * time.Second
	stdin, err := s.cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	s.stdin = stdin
	out, err := s.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := s.cmd.Start(); err != nil {
		return nil, &Problem{"no-start", "the program did not start"}
	}
	type line struct {
		b   []byte
		err error
	}
	first := make(chan line, 1)
	go func() {
		r := bufio.NewReaderSize(out, 4096)
		b, err := r.ReadSlice('\n') // fails on a line longer than the buffer
		first <- line{bytes.Clone(b), err}
		_, _ = io.Copy(io.Discard, r)
		_ = s.cmd.Wait()
		close(s.done)
	}()
	var ready struct{ Protocol, URL string }
	select {
	case l := <-first:
		if l.err != nil || json.Unmarshal(l.b, &ready) != nil {
			err = &Problem{"not-ready", "the first line of output was not a ready message"}
		} else if ready.Protocol != Protocol {
			err = &Problem{"unsupported", fmt.Sprintf("the service speaks %.60q, this build speaks %s", ready.Protocol, Protocol)}
		} else if !loopback(ready.URL) {
			err = &Problem{"not-local", "the service must listen on http://127.0.0.1"}
		}
	case <-time.After(readyWait):
		err = &Problem{"not-ready", "no ready message in time"}
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err != nil {
		s.kill()
		return nil, err
	}
	s.url = strings.TrimSuffix(ready.URL, "/")
	s.http = &http.Client{
		Transport:     &http.Transport{Proxy: nil, MaxIdleConnsPerHost: maxCalls},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return s, nil
}

func loopback(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "http" && u.Hostname() == "127.0.0.1" && u.Port() != "" && strings.Trim(u.Path, "/") == "" && u.RawQuery == "" && u.User == nil
}

// kill ends the process at once. Closing its input also ends a child that a
// launcher started, because the protocol asks a service to leave with its input.
func (s *service) kill() {
	_ = s.stdin.Close()
	_ = s.cmd.Process.Kill()
	<-s.done
	if s.http != nil {
		s.http.CloseIdleConnections()
	}
}

// stop asks for a clean end first.
func (s *service) stop(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	err := s.post(ctx, "/shutdown", struct{}{}, &struct{}{})
	if err == nil {
		select {
		case <-s.done:
		case <-ctx.Done():
			err = &Problem{"no-shutdown", "the service did not end after it agreed to"}
		}
	}
	s.kill()
	return err
}

// post sends one command. Errors are Problems, or the context's own error.
func (s *service) post(ctx context.Context, path string, ask, answer any) error {
	b, err := json.Marshal(ask)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", s.url+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-AckFork-Token", s.token)
	res, err := s.http.Do(req)
	if err != nil {
		return s.lost(ctx)
	}
	defer res.Body.Close()
	b, err = io.ReadAll(io.LimitReader(res.Body, maxReply+1))
	if err != nil {
		return s.lost(ctx)
	}
	if len(b) > maxReply {
		return &Problem{"malformed-reply", "the reply to " + path + " is too large"}
	}
	if res.StatusCode != http.StatusOK {
		var e struct{ Error Problem }
		if json.Unmarshal(b, &e) != nil || !short(e.Error.Code) {
			return &Problem{"malformed-reply", fmt.Sprintf("%s answered status %d without a structured error", path, res.StatusCode)}
		}
		if e.Error.Code == "unsupported" {
			return &Problem{"unsupported", "the service does not support " + path}
		}
		return &Problem{"service-error", fmt.Sprintf("%s failed with code %.60q", path, e.Error.Code)}
	}
	if json.Unmarshal(b, answer) != nil {
		return &Problem{"malformed-reply", "the reply to " + path + " is not the expected JSON"}
	}
	return nil
}

func (s *service) lost(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	select {
	case <-s.done:
		return &Problem{"service-exited", "the service ended during the run"}
	case <-time.After(200 * time.Millisecond): // the socket can close just before the process does
		return &Problem{"no-reply", "the connection broke"}
	}
}

type invocation struct {
	Operation string `json:"operation"`
	Resource  string `json:"resource"`
	Client    string `json:"client"`
	Buyer     string `json:"buyer,omitempty"`
	Request   string `json:"request"`
	Attempt   int    `json:"attempt"`
	Deadline  int    `json:"deadline_ms"`
}

type reply struct{ Result, Owner, Receipt string }

func (r reply) valid(op string) bool {
	switch r.Result {
	case "confirmed", "occupied", "conflict":
		return op == "reserve"
	case "free", "owned":
		return op == "read"
	}
	return r.Result == "retry" || r.Result == "queued"
}

// identify hashes the owner's list of files and asks the service who it is.
func (p *Program) identify(ctx context.Context) (Target, error) {
	t := Target{ID: p.ID, Label: p.Label, Files: map[string]string{}}
	for _, name := range p.Files {
		b, err := os.ReadFile(filepath.Join(p.dir, name))
		if err != nil {
			return t, fmt.Errorf("target %s: cannot read %s", p.ID, name)
		}
		sum := sha256.Sum256(bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")))
		t.Files[filepath.ToSlash(name)] = hex.EncodeToString(sum[:])
	}
	err := p.in(func(data string) error {
		s, err := p.start(ctx, data)
		if err != nil {
			return err
		}
		if err := s.post(ctx, "/describe", struct{}{}, &t.Service); err != nil {
			s.kill()
			return err
		}
		if err := s.stop(ctx); err != nil {
			return err
		}
		return t.Service.check()
	})
	if err != nil {
		return t, fmt.Errorf("target %s: %w", p.ID, err)
	}
	return t, nil
}

// in lends a private folder and removes it.
func (p *Program) in(f func(data string) error) error {
	data, err := os.MkdirTemp("", "ackfork-service-")
	if err != nil {
		return err
	}
	err = f(data)
	for i := 0; ; i++ { // Windows keeps files of a killed process open for a moment
		gone := os.RemoveAll(data)
		if gone == nil || i == 40 {
			if err == nil && gone != nil {
				err = &Problem{"cleanup", "the data folder could not be removed, so something is still using it"}
			}
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// once runs the experiment from nothing.
func (p *Program) once(ctx context.Context, e *Experiment, mode string, n int) Run {
	r := Run{Target: p.ID, Mode: mode, N: n}
	rec := capture.NewRecorder(e.Name, e.Resource, "external service "+p.ID)
	start := time.Now()
	err := p.in(func(data string) error { return p.drive(ctx, e, &r, rec, data) })
	r.Micros = time.Since(start).Microseconds()
	if err != nil && !errors.As(err, &r.Problem) {
		r.Problem = &Problem{"stopped", "the run was cancelled or took too long"}
	}
	var b strings.Builder
	if err := rec.Write(&b); err != nil {
		r.Problem = &Problem{"tool", "the recording could not be written"}
	}
	r.History = b.String()
	return r
}

func (p *Program) drive(ctx context.Context, e *Experiment, r *Run, rec *capture.Recorder, data string) (err error) {
	ctx, cancel := context.WithTimeout(ctx, runWait)
	defer cancel()
	s, err := p.start(ctx, data)
	if err != nil {
		return err
	}
	defer func() {
		if s == nil {
			return
		}
		if err != nil {
			s.kill()
			return
		}
		err = s.stop(ctx)
	}()
	if err := s.post(ctx, "/reset", map[string]string{"resource": e.Resource}, &struct{}{}); err != nil {
		return err
	}
	var was reply
	if err := s.post(ctx, "/invoke", invocation{"read", e.Resource, "ackfork", "", "ackfork-setup", 1, e.Deadline}, &was); err != nil {
		return err
	}
	if was.Result != "free" {
		return &Problem{"stale-state", "the seat was not free after a reset"}
	}
	attempts := map[string]int{}
	for idx, step := range e.Steps {
		if step.Restart {
			s.kill()
			if s, err = p.start(ctx, data); err != nil {
				return err
			}
			r.Restarts++
			continue
		}
		meet := step.Barrier != nil && r.Mode == Coordinated
		if meet {
			if err := s.post(ctx, "/barrier", step.Barrier, &struct{}{}); err != nil {
				return err
			}
		}
		var wg sync.WaitGroup
		wrong := make([]error, len(step.Calls))
		for i, c := range step.Calls {
			attempts[c.Request]++
			ask := invocation{c.Operation, e.Resource, c.Client, c.Buyer, c.Request, attempts[c.Request], e.Deadline}
			wg.Add(1)
			go func() {
				defer wg.Done()
				wrong[i] = s.call(ctx, rec, ask, step.Fault)
			}()
		}
		wg.Wait()
		if err := errors.Join(wrong...); err != nil {
			return err
		}
		if step.Fault != "" {
			r.Losses = append(r.Losses, Loss{idx + 1, step.Fault})
		}
		if meet {
			var got struct{ Arrived int }
			if err := s.post(ctx, "/arrived", map[string]string{"name": step.Barrier.Name}, &got); err != nil {
				return err
			}
			r.Arrived = append(r.Arrived, got.Arrived)
		}
	}
	return nil
}

// call records what one client sent and saw. A reply after the deadline is not
// waited for. Anything but a clear answer is recorded as an unknown outcome.
func (s *service) call(ctx context.Context, rec *capture.Recorder, ask invocation, fault string) error {
	var c *capture.Call
	if ask.Operation == "reserve" {
		c = rec.Reserve(ask.Client, ask.Buyer, ask.Request)
	} else {
		c = rec.Read(ask.Client, ask.Request)
	}
	if fault == "drop-request" {
		c.Observe("timeout", "", "")
		return nil
	}
	own, cancel := context.WithTimeout(ctx, time.Duration(ask.Deadline)*time.Millisecond)
	defer cancel()
	var got reply
	err := s.post(own, "/invoke", ask, &got)
	if err == nil && (!got.valid(ask.Operation) || len(got.Owner) > 128 || len(got.Receipt) > 128) {
		err = &Problem{"malformed-reply", "the reply to an invocation is not a known result"}
	}
	if err != nil {
		c.Observe("timeout", "", "")
		if fault != "drop-reply" && ctx.Err() == nil && own.Err() != nil {
			return nil // a missed deadline is an observation, not a fault of the run
		}
		return err
	}
	if fault == "drop-reply" {
		// The service actually answered. The client only knows the deadline expired.
		c.Observe("timeout", "", "")
	} else {
		c.Observe(got.Result, got.Owner, got.Receipt)
	}
	return nil
}

// Compare runs both versions repeatedly, each run in a new process with an empty
// data folder. With barriers in the experiment, every version also runs without
// them, one run at a time, to show what happens when nobody arranges the threads.
func Compare(ctx context.Context, e Experiment, baseline, candidate *Program, repeat int, done func(Run)) (*Evidence, error) {
	if err := e.Validate(); err != nil {
		return nil, err
	}
	if repeat < 1 || repeat > MaxRuns {
		return nil, fmt.Errorf("repeat must be 1 to %d", MaxRuns)
	}
	if baseline.ID == candidate.ID {
		return nil, errors.New("choose two different versions")
	}
	ev := &Evidence{Schema: EvidenceSchema, Experiment: e, Repeat: repeat, System: runtime.GOOS + "/" + runtime.GOARCH}
	pair := []*Program{baseline, candidate}
	for i, t := range []*Target{&ev.Baseline, &ev.Candidate} {
		var err error
		if *t, err = pair[i].identify(ctx); err != nil {
			return nil, err
		}
		if miss := t.Service.lacks(&e); miss != "" {
			return nil, &Problem{"unsupported", "target " + t.ID + " does not offer " + miss}
		}
	}
	modes := []string{Coordinated}
	if len(e.barriers()) > 0 {
		modes = append(modes, Free)
	}
	for _, m := range modes {
		for n := 1; n <= repeat; n++ {
			for _, p := range pair {
				ev.Runs = append(ev.Runs, Run{Target: p.ID, Mode: m, N: n})
			}
		}
	}
	perform := func(i int) {
		r := &ev.Runs[i]
		p := pair[i%2]
		*r = p.once(ctx, &e, r.Mode, r.N)
		if done != nil {
			done(*r)
		}
	}
	coordinated := 2 * repeat
	next, wg := make(chan int), sync.WaitGroup{}
	for range min(4, runtime.NumCPU()) { // a barrier decides the order here, so load cannot
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				perform(i)
			}
		}()
	}
	for i := range coordinated {
		next <- i
	}
	close(next)
	wg.Wait()
	for i := coordinated; i < len(ev.Runs); i++ {
		perform(i)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	ev.Verdict, _ = ev.Judge()
	return ev, nil
}

// Check runs one version and reports every run that did not keep the contract.
func Check(ctx context.Context, e Experiment, p *Program, repeat int) ([]Outcome, error) {
	if err := e.Validate(); err != nil {
		return nil, err
	}
	t, err := p.identify(ctx)
	if err != nil {
		return nil, err
	}
	if miss := t.Service.lacks(&e); miss != "" {
		return nil, &Problem{"unsupported", "target " + t.ID + " does not offer " + miss}
	}
	var bad []Outcome
	for n := 1; n <= repeat; n++ {
		r := p.once(ctx, &e, Coordinated, n)
		if o := r.judge(&e); o.Result != Kept {
			bad = append(bad, o)
		}
	}
	return bad, ctx.Err()
}
