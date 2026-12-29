// Package regress runs an exported case against a separately built service.
package regress

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"ackfork/lab"
	"ackfork/review"
)

// Run checks the build named by ACKFORK_TARGET. It fails on a broken contract, on
// missing or unsupported answers and on inputs that could not be applied.
func Run(t *testing.T, fixture []byte) {
	t.Helper()
	var f review.Fixture
	d := json.NewDecoder(bytes.NewReader(fixture))
	d.DisallowUnknownFields()
	if err := d.Decode(&f); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	if f.Schema != review.FixtureSchema {
		t.Fatalf("fixture schema %q", f.Schema)
	}
	root, err := review.ModuleRoot()
	if err != nil {
		t.Fatal(err)
	}
	id := os.Getenv("ACKFORK_TARGET")
	if id == "" {
		id = "safe"
	}
	bin := filepath.Join(t.TempDir(), "target.exe") // the suffix is required on Windows and harmless elsewhere
	if err := review.CompileBuild(root, id, bin); err != nil {
		t.Fatalf("target did not build: %v", err)
	}
	p, err := review.OpenProcess(id, bin)
	if err != nil {
		t.Fatal(err)
	}
	if f.Reduced != nil {
		check(t, p, "reduced case", *f.Reduced)
	}
	check(t, p, "full case", f.Full)
	check(t, p, "claims swapped", f.Swapped)
	check(t, p, "next seed", f.Neighbor)
}

func check(t *testing.T, p *review.Process, name string, r lab.Recipe) {
	t.Helper()
	tr, err := p.Run(r)
	if err != nil {
		t.Errorf("ACKFORK %s: target failed to run: %v", name, err)
		return
	}
	s := review.Judge(p.Build(), tr)
	if why := s.Problem(); why != "" {
		t.Errorf("ACKFORK %s: %s", name, why)
	}
}
