package review

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"ackfork/lab"
)

const FixtureSchema = "ackfork.regression/v1"

// Fixture is the data half of an exported regression.
type Fixture struct {
	Schema    string      `json:"schema"`
	Name      string      `json:"name"`
	Rule      string      `json:"rule"` // the contract rule the baseline breaks
	Baseline  string      `json:"baseline"`
	Candidate string      `json:"candidate"`
	Reduced   *lab.Recipe `json:"reduced,omitempty"`
	Full      lab.Recipe  `json:"full"`
	Swapped   lab.Recipe  `json:"swapped"`  // no faults, the other buyer first
	Neighbor  lab.Recipe  `json:"neighbor"` // a seed the case was not built from
}

// Exported is a set of files under regress/cases/<slug>.
type Exported struct {
	Slug     string            `json:"slug"`
	Files    map[string]string `json:"files"`
	Commands []string          `json:"commands"`
	fixture  Fixture
}

var (
	slug   = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	device = regexp.MustCompile(`^(con|prn|aux|nul|com[0-9]|lpt[0-9])$`) // the go command refuses these too
)

// testSource is fixed text. Recipe data only ever reaches fixture.json.
const testSource = `package regression_test

import (
	_ "embed"
	"testing"

	"ackfork/regress"
)

//go:embed fixture.json
var fixture []byte

// Run with ACKFORK_TARGET set to a program under builds/. The default is safe.
func TestRegression(t *testing.T) { regress.Run(t, fixture) }
`

// Export turns a verified fix into a Go test and its fixture. small is the review
// of the reduced recipe, if there is one.
func Export(name string, v, small *Review) (*Exported, error) {
	if len(name) > 48 || !slug.MatchString(name) || device.MatchString(name) {
		return nil, fmt.Errorf("name %q must be short lowercase words joined by dashes, and not a Windows device", name)
	}
	if v.Decision != Fixed {
		return nil, fmt.Errorf("only a verified fix can be exported, this review is %q", v.Decision)
	}
	b, c := v.Baseline.Build.ID, v.Candidate.Build.ID
	if !buildID.MatchString(b) || !buildID.MatchString(c) {
		return nil, fmt.Errorf("build IDs %q and %q cannot be named in a test", b, c)
	}
	x := &Exported{Slug: name, fixture: Fixture{Schema: FixtureSchema, Name: name, Rule: v.Baseline.Failure().Rule, Baseline: b, Candidate: c, Full: v.Recipe}}
	x.fixture.Swapped, x.fixture.Neighbor = swapped(v.Recipe), neighbor(v.Recipe)
	if small != nil {
		if small.Decision != Fixed {
			return nil, fmt.Errorf("the reduced case is %q, so its test would fail on the fix too. Reduce with the paired or the hybrid strategy", small.Decision)
		}
		x.fixture.Reduced = &small.Recipe
	}
	js, err := json.MarshalIndent(x.fixture, "", "  ")
	if err != nil {
		return nil, err
	}
	dir := "regress/cases/" + name
	x.Commands = []string{
		"ACKFORK_TARGET=" + c + " go test -count=1 ./" + dir,
		"ACKFORK_TARGET=" + b + " go test -count=1 ./" + dir,
	}
	x.Files = map[string]string{
		dir + "/regression_test.go": testSource,
		dir + "/fixture.json":       string(js) + "\n",
		dir + "/README.md": fmt.Sprintf("# %s\n\nCopy this folder into an AckFork checkout, then run the same test against either build.\n\n```sh\n# passes\n%s\n\n# fails with: %s\n%s\n```\n\nPowerShell: `$env:ACKFORK_TARGET=\"%s\"; go test -count=1 ./%s`\n",
			name, x.Commands[0], says(x.fixture.Rule), x.Commands[1], b, dir),
	}
	return x, nil
}

// says is how a failing test reports a rule.
func says(rule string) string {
	if rule == Stranded {
		return "progress failed [" + rule + "]"
	}
	return "contract violated [" + rule + "]"
}

// Write places the files under a module root that holds the source of both builds.
func (x *Exported) Write(root string) error {
	for _, id := range []string{x.fixture.Baseline, x.fixture.Candidate} {
		if _, err := os.Stat(filepath.Join(root, "builds", id, "main.go")); err != nil {
			return fmt.Errorf("the test compiles builds/%s, and there is no such program here", id)
		}
	}
	for name, body := range x.Files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// Outcome is one run of the exported test against one build.
type Outcome struct {
	Target     string `json:"target"`
	Expected   string `json:"expected"` // text the failure must contain, empty for a pass
	Passed     bool   `json:"passed"`
	AsExpected bool   `json:"asExpected"`
	Assertion  string `json:"assertion"`
	Output     string `json:"output"`
}

// Verify copies the module to a fresh directory, adds the exported files and
// runs the unmodified test against the baseline, the candidate, a build that
// goes silent and a build that refuses everyone.
func (x *Exported) Verify(root string) ([]Outcome, error) {
	dir, err := os.MkdirTemp("", "ackfork-export-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := copyModule(root, dir); err != nil {
		return nil, err
	}
	if err := x.Write(dir); err != nil {
		return nil, err
	}
	pkg := "./regress/cases/" + x.Slug
	run := func(target string, args ...string) (string, error) {
		cmd := exec.Command("go", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "ACKFORK_TARGET="+target)
		b, err := cmd.CombinedOutput()
		return string(b), err
	}
	// A compile error must not look like a red test.
	if out, err := run("", "vet", pkg); err != nil {
		return nil, fmt.Errorf("the exported test does not compile: %v\n%s", err, out)
	}
	var all []Outcome
	for _, c := range []struct{ target, want string }{
		{x.fixture.Baseline, says(x.fixture.Rule)},
		{x.fixture.Candidate, ""},
		{"silent", "progress failed"},
		{"refuse", "contract violated ["},
	} {
		out, err := run(c.target, "test", "-count=1", pkg)
		o := Outcome{Target: c.target, Expected: c.want, Passed: err == nil, Output: out}
		for _, line := range strings.Split(out, "\n") {
			if i := strings.Index(line, "ACKFORK "); i >= 0 {
				o.Assertion = line[i:]
				break
			}
		}
		o.AsExpected = c.want == "" && o.Passed || c.want != "" && !o.Passed && strings.Contains(o.Assertion, c.want)
		all = append(all, o)
	}
	return all, nil
}

// copyModule copies Go sources and vendored code, nothing generated.
func copyModule(root, dir string) error {
	skip := map[string]bool{".git": true, ".ackfork": true, ".claude": true, "node_modules": true, "web": true, "docs": true, "artifacts": true}
	return filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if e.IsDir() {
			if skip[rel] {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dir, rel), 0o755)
		}
		if !e.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, rel), b, 0o644)
	})
}
