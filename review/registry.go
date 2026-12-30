package review

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
)

var buildID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// Registry maps opaque IDs to trusted local executables. Only the command line
// adds entries. Browser requests and imported files can name an ID, never a path.
type Registry struct {
	mu    sync.Mutex // guards open. Paths changes only on the command line.
	dir   string
	Paths map[string]string `json:"paths"`
	open  map[string]*Process
}

// ModuleRoot finds the AckFork source tree at or above the working directory.
func ModuleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err == nil && strings.HasPrefix(string(b), "module ackfork\n") {
			return dir, nil
		}
		up := filepath.Dir(dir)
		if up == dir {
			return "", errors.New("not inside the ackfork source tree")
		}
		dir = up
	}
}

// OpenRegistry reads the local build list. A missing list is an empty registry.
func OpenRegistry(root string) (*Registry, error) {
	g := &Registry{dir: filepath.Join(root, ".ackfork"), Paths: map[string]string{}, open: map[string]*Process{}}
	b, err := os.ReadFile(filepath.Join(g.dir, "builds.json"))
	if os.IsNotExist(err) {
		return g, nil
	}
	if err != nil {
		return nil, err
	}
	return g, json.Unmarshal(b, g)
}

// BuildFlags make a build depend on the source, the toolchain and the target
// only. The folder, the Git state and the owner's own settings leave no trace.
var BuildFlags = []string{"-trimpath", "-buildvcs=false", "CGO_ENABLED=0", "GOFLAGS="}

func gobuild(root, out, pkg string) *exec.Cmd {
	cmd := exec.Command("go", "build", BuildFlags[0], BuildFlags[1], "-o", out, pkg)
	cmd.Dir, cmd.Env = root, append(os.Environ(), BuildFlags[2:]...)
	return cmd
}

// Compile builds every program under builds/ and registers it.
func (g *Registry) Compile(root string) error {
	mains, err := filepath.Glob(filepath.Join(root, "builds", "*", "main.go"))
	if err != nil {
		return err
	}
	bin := filepath.Join(g.dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return err
	}
	// One command names each program after its folder, and links them in parallel.
	cmd := gobuild(root, bin+string(filepath.Separator), "./builds/...")
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go build ./builds/...: %v\n%s", err, b)
	}
	for _, m := range mains {
		id := filepath.Base(filepath.Dir(m))
		if err := g.Add(id, filepath.Join(bin, id+exe())); err != nil {
			return err
		}
	}
	return nil
}

// CompileBuild builds one program under builds/ to a chosen path.
func CompileBuild(root, id, out string) error {
	if !buildID.MatchString(id) {
		return fmt.Errorf("build ID %q", id)
	}
	cmd := gobuild(root, out, "./builds/"+id)
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go build ./builds/%s: %v\n%s", id, err, b)
	}
	return nil
}

func exe() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// Add registers an executable after checking its protocol.
func (g *Registry) Add(id, path string) error {
	if !buildID.MatchString(id) {
		return fmt.Errorf("build ID %q must be short lowercase words", id)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	p, err := OpenProcess(id, abs)
	if err != nil {
		return err
	}
	g.Paths[id], g.open[id] = abs, p
	b, err := json.MarshalIndent(g, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(g.dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(g.dir, "builds.json"), b, 0o644)
}

// Get opens a registered build.
func (g *Registry) Get(id string) (Runner, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if p := g.open[id]; p != nil {
		return p, nil
	}
	path, ok := g.Paths[id]
	if !ok {
		return nil, fmt.Errorf("no registered build %q", id)
	}
	p, err := OpenProcess(id, path)
	if err != nil {
		return nil, err
	}
	g.open[id] = p
	return p, nil
}

// List describes every build that still opens.
func (g *Registry) List() []Build {
	out := []Build{}
	for id := range g.Paths {
		if r, err := g.Get(id); err == nil {
			out = append(out, r.Build())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
