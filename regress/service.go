package regress

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"ackfork/external"
	"ackfork/review"
)

// Service runs an exported experiment against a real service from the targets
// file. Without the program that file names, the test cannot run. It then skips
// on a developer's machine and fails in CI, where a skip would look like a pass.
func Service(t *testing.T, fixture []byte, targets, id string) {
	t.Helper()
	f, err := external.DecodeFixture(fixture)
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	if v := os.Getenv("ACKFORK_SERVICE"); v != "" {
		id = v
	}
	path := os.Getenv("ACKFORK_TARGETS")
	if path == "" {
		root, err := review.ModuleRoot()
		if err != nil {
			t.Fatal(err)
		}
		path = filepath.Join(root, filepath.FromSlash(targets))
	}
	programs, err := external.Programs(path)
	if err != nil {
		t.Fatal(err)
	}
	p := programs[id]
	if p == nil {
		t.Fatalf("no target %q in the targets file", id)
	}
	bad, err := external.Check(context.Background(), f.Experiment, p, f.Repeat)
	var known *external.Problem
	if errors.As(err, &known) && known.Code == "no-program" && os.Getenv("CI") == "" {
		t.Skipf("NOT TESTED: %s", known.Message)
	}
	if err != nil {
		t.Fatalf("ACKFORK service did not run: %v", err)
	}
	for _, o := range bad {
		t.Errorf("ACKFORK run %d of %d: %s %s: %s", o.N, f.Repeat, o.Result, o.Rule, o.Why)
	}
}
