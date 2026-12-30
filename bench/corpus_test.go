package bench

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// frozen is the hash of the held-out manifest, which holds the hash of every
// case. It was recorded before any reduction strategy ran on these cases.
const frozen = "670b85de66efbfb89d28469e5ac19ae88a41ba88818ad124c1b84675a7cb4ad8"

func TestHeldOutCorpusIsTheFrozenOne(t *testing.T) {
	cases, sum, err := LoadCorpus("heldout")
	if err != nil {
		t.Fatal(err)
	}
	if sum != frozen || len(cases) != 117 {
		t.Fatalf("%d cases, manifest %s", len(cases), sum)
	}
	for _, c := range cases {
		if c.Set != "held-out" || c.Recipe.Validate() != nil {
			t.Errorf("%+v", c)
		}
	}
}

// The version 2 sets were frozen before the hybrid reducer was written.
func TestVersion2SetsAreTheFrozenOnes(t *testing.T) {
	seen := map[string]string{}
	for _, c := range []struct {
		dir, sum string
		n        int
	}{
		{"heldout", frozen, 117},
		{"v2/dev", "00763a634321d8c5e24067b8b0cb89c6631d420bb7cd3fd6ef54288fb45c9dc9", 63},
		{"v2/eval", "40de5ab6c93b515d79a10837b148d8a1086cc44f310fb97294492f78a9a6a97f", 128},
	} {
		cases, sum, err := LoadCorpus(c.dir)
		if err != nil || sum != c.sum || len(cases) != c.n {
			t.Fatalf("%s: %d cases, manifest %s, %v", c.dir, len(cases), sum, err)
		}
		for _, x := range cases {
			x.Recipe.Name, x.Recipe.Note = "", ""
			b, err := json.Marshal(x.Recipe)
			if err != nil {
				t.Fatal(err)
			}
			if old := seen[string(b)]; old != "" {
				t.Errorf("%s and %s share a schedule", old, c.dir)
			}
			seen[string(b)] = c.dir
		}
	}
}

func TestCorpusRefusesChangedMissingAndExtraFiles(t *testing.T) {
	for name, spoil := range map[string]func(dir string) error{
		"changed": func(dir string) error {
			p := filepath.Join(dir, "007.json")
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			return os.WriteFile(p, bytes.Replace(b, []byte(`"seed": `), []byte(`"seed": 1`), 1), 0o644)
		},
		"missing": func(dir string) error { return os.Remove(filepath.Join(dir, "007.json")) },
		"extra": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "999.json"), []byte("{}"), 0o644)
		},
	} {
		dir := t.TempDir()
		if err := os.CopyFS(dir, os.DirFS("heldout")); err != nil {
			t.Fatal(err)
		}
		if err := spoil(dir); err != nil {
			t.Fatal(err)
		}
		if _, _, err := LoadCorpus(dir); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCorpusSurvivesWindowsLineEndings(t *testing.T) {
	dir := t.TempDir()
	files, _ := filepath.Glob("heldout/*.json")
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, filepath.Base(f)), bytes.ReplaceAll(b, []byte("\n"), []byte("\r\n")), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, sum, err := LoadCorpus(dir); err != nil || sum != frozen {
		t.Fatalf("%s, %v", sum, err)
	}
}
