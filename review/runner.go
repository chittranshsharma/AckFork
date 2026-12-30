// Package review compares two versions of a service on the same external
// inputs, reduces a failure without losing the working version, and exports the
// result.
package review

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"ackfork/lab"
	"ackfork/target"
)

// Build identifies what was executed.
type Build struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Teaching bool   `json:"teaching"`
	Separate bool   `json:"separate"` // its own executable, run in its own process
	SHA256   string `json:"sha256,omitempty"`
	Go       string `json:"go,omitempty"`
	Revision string `json:"revision,omitempty"`
}

// Runner executes a recipe from a fresh state.
type Runner interface {
	Build() Build
	Run(lab.Recipe) (*lab.Trace, error)
}

// InProcess runs a responder inside this process. It is a policy toggle, not a
// second build, and is labeled that way.
type InProcess struct {
	Who   lab.Responder
	Label string
}

func (p InProcess) Build() Build {
	return Build{ID: p.Who.Name(), Label: p.Label, Teaching: p.Who.Name() != "safe"}
}
func (p InProcess) Run(r lab.Recipe) (*lab.Trace, error) { return lab.Run(r, p.Who) }

const (
	runTimeout = 30 * time.Second
	maxTrace   = 64 << 20
)

// Process runs a trusted local executable through the target protocol.
type Process struct {
	path  string
	build Build
	wait  time.Duration // limit for one run
	runs  []string      // recipe schemas
}

// OpenProcess checks that a local binary speaks a compatible protocol. The path
// must come from local configuration, never from a request or an imported file.
func OpenProcess(id, path string) (*Process, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(b)
	p := &Process{path: path, wait: runTimeout, build: Build{ID: id}}
	out, err := p.exec("describe", nil)
	if err != nil {
		return nil, err
	}
	var i target.Info
	if err := json.Unmarshal(out, &i); err != nil {
		return nil, fmt.Errorf("build %s: %w", id, err)
	}
	if i.Protocol != target.Protocol || i.Recipe != lab.RecipeSchema || (i.Trace != lab.TraceSchema && i.Trace != lab.TraceSchema1) {
		return nil, fmt.Errorf("build %s speaks %s, %s, %s: not compatible with this reviewer", id, i.Protocol, i.Recipe, i.Trace)
	}
	p.runs = append(i.Recipes, i.Recipe)
	p.build = Build{ID: id, Label: i.Label, Teaching: i.Teaching, Separate: true, SHA256: hex.EncodeToString(sum[:]), Go: i.Go, Revision: i.Revision}
	return p, nil
}

func (p *Process) Build() Build { return p.build }

func (p *Process) Run(r lab.Recipe) (*lab.Trace, error) {
	if !slices.Contains(p.runs, r.Schema) {
		return nil, fmt.Errorf("build %s does not run %s recipes", p.build.ID, r.Schema)
	}
	in, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	out, err := p.exec("run", in)
	if err != nil {
		return nil, err
	}
	var t lab.Trace
	if err := json.Unmarshal(out, &t); err != nil {
		return nil, fmt.Errorf("build %s: unreadable trace: %w", p.build.ID, err)
	}
	if !t.Sound() {
		return nil, fmt.Errorf("build %s: trace does not match its digest", p.build.ID)
	}
	if !sameJSON(t.Recipe, r) {
		return nil, fmt.Errorf("build %s ran a different recipe", p.build.ID)
	}
	return &t, nil
}

func (p *Process) exec(arg string, in []byte) ([]byte, error) {
	dir, err := os.MkdirTemp("", "ackfork-run-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(context.Background(), p.wait)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.path, arg)
	cmd.Dir, cmd.Env = dir, []string{"HOME=" + dir}
	if runtime.GOOS == "windows" {
		cmd.Env = append(cmd.Env, "SYSTEMROOT="+os.Getenv("SYSTEMROOT"), "TEMP="+dir)
	}
	cmd.Stdin = bytes.NewReader(in)
	out, errs := &limited{max: maxTrace}, &limited{max: 4 << 10, cut: true}
	cmd.Stdout, cmd.Stderr = out, errs
	cmd.WaitDelay = time.Second // a child of the build may keep the pipe open
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			err = errors.New("timed out")
		} else if out.full {
			err = errors.New("too much output")
		}
		return nil, errors.New(strings.TrimRight(redact(fmt.Sprintf("build %s: %s: %v: %s", p.build.ID, arg, err, errs.buf.String())), ": \r\n"))
	}
	return out.buf.Bytes(), nil
}

// limited holds output up to a limit. The buffer is a named field, because
// io.Copy would write past the limit through an embedded one's ReadFrom.
type limited struct {
	buf  bytes.Buffer
	max  int
	cut  bool // drop the rest instead of failing
	full bool
}

func (l *limited) Write(b []byte) (int, error) {
	if room := l.max - l.buf.Len(); len(b) > room {
		l.full = true
		if !l.cut {
			return 0, io.ErrShortWrite
		}
		l.buf.Write(b[:room])
		return len(b), nil
	}
	return l.buf.Write(b)
}

func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y) || reflect.DeepEqual(a, b)
}

var absolute = regexp.MustCompile(`(?i)\b[a-z]:[\\/][^\s:"']*|(^|[\s"'(=])/[^\s:"']+`)

// redact takes absolute paths out of an error. It can end up in a case file that
// people share, and a path often holds the name of its owner.
func redact(s string) string {
	home, _ := os.UserHomeDir()
	for _, d := range []string{os.TempDir(), home} { // these may hold spaces
		if len(d) > 3 {
			s = strings.ReplaceAll(strings.ReplaceAll(s, d, "/_"), filepath.ToSlash(d), "/_")
		}
	}
	return absolute.ReplaceAllString(s, "$1(path)")
}
