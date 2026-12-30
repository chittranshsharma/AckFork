package main

import (
	"ackfork/evidence"
	"ackfork/review"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalAliasesWithoutExecution(t *testing.T) {
	paths := map[string]string{}
	side := func(id string) *review.Side {
		path := filepath.Join(t.TempDir(), "not-an-executable")
		if err := os.WriteFile(path, []byte(id), 0600); err != nil {
			t.Fatal(err)
		}
		paths[id] = path
		return &review.Side{Build: review.Build{ID: id, Separate: true, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(id)))}}
	}
	c := &review.Case{Review: &review.Review{Baseline: side("mine-old"), Candidate: side("mine-new")}}
	if got := registered(c, paths); !got.Good() {
		t.Fatal(got)
	}
	if got := registered(c, nil); got.Status != evidence.Missing {
		t.Fatal(got)
	}
	paths["mine-old"], paths["mine-new"] = paths["mine-new"], paths["mine-old"]
	if got := registered(c, paths); !got.Bad() {
		t.Fatal(got)
	}
}
