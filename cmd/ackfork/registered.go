package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"

	"ackfork/evidence"
	"ackfork/review"
	"ackfork/teaching"
)

// registered checks owner-defined aliases against trusted local files, without
// invoking them. Neither an executable path nor a command comes from a case.
func registered(c *review.Case, paths map[string]string) evidence.Level {
	level := evidence.Level{Name: "registered", Status: evidence.None}
	checked, missing := 0, 0
	seen := map[string]string{}
	for _, v := range []*review.Review{c.Review, c.ReducedReview} {
		if v == nil {
			continue
		}
		for _, side := range []*review.Side{v.Baseline, v.Candidate} {
			if side == nil || !side.Build.Separate || teaching.All[side.Build.ID] != nil {
				continue
			}
			id := side.Build.ID
			digest, ok := seen[id]
			if !ok {
				path, found := paths[id]
				if !found {
					missing++
					continue
				}
				f, err := os.Open(path)
				if err != nil {
					missing++
					continue
				}
				h := sha256.New()
				_, err = io.Copy(h, f)
				f.Close()
				if err != nil {
					missing++
					continue
				}
				digest = fmt.Sprintf("%x", h.Sum(nil))
				seen[id] = digest
				checked++
			}
			if digest != side.Build.SHA256 {
				level.Status = evidence.Mismatch
				level.Text = fmt.Sprintf("The local executable registered as %q differs from the recorded binary. Check the alias and build version.", id)
				return level
			}
		}
	}
	if missing > 0 {
		level.Status = evidence.Missing
		level.Text = "Some custom builds have no readable registration here. Their names cannot be independently checked."
	} else if checked > 0 {
		level.Status = evidence.Agreed
		level.Text = fmt.Sprintf("Matched %d custom build IDs to local executable bytes without running them.", checked)
	}
	return level
}
