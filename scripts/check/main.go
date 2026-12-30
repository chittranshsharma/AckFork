// Command check runs AckFork the way a reader would, and compares every exit
// code with the one that is documented. Nothing leaves this machine except the
// downloads that -full needs.
//
//	go run ./scripts/check          a short tour, about a minute
//	go run ./scripts/check -full    everything behind the published numbers
//
// Output goes to a temporary folder, named at the end with -keep.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

type step struct {
	about string
	dir   string // folder below the root
	args  []string
	want  int
	lines int // how much of the end of the output to show
}

func main() {
	full := flag.Bool("full", false, "run the tests, the experiments and both rebuilds too")
	only := flag.String("only", "", "run the steps whose text contains this")
	keep := flag.Bool("keep", false, "keep the files that were written")
	flag.Parse()
	tmp, err := os.MkdirTemp("", "ackfork-check-")
	check(err)
	if !*keep {
		defer os.RemoveAll(tmp)
	}
	at := func(name string) string { return filepath.Join(tmp, name) }
	bin := at("ackfork")
	npm, npx, python := "npm", "npx", "python3"
	if runtime.GOOS == "windows" {
		bin, npm, npx, python = bin+".exe", "npm.cmd", "npx.cmd", "python"
	}

	steps := []step{
		{"build the program", "", []string{"go", "build", "-o", bin, "./cmd/ackfork"}, 0, 0},
		{"compile the example versions", "", []string{bin, "build"}, 0, 2},
		{"find two receipts for one seat in a client recording", "", []string{bin, "audit", "examples/histories/violation.jsonl"}, 1, 8},
		{"compare a faulty version with the fix, and make the failure smaller", "", []string{bin, "review", "last-seat", "-reduce", "-case", at("case.json")}, 0, 14},
		{"compare it with a version that hides the failure by going silent", "", []string{bin, "review", "last-seat", "-candidate", "silent"}, 1, 6},
		{"compare it with a version that ignores a failed disk write", "", []string{bin, "review", "disk-failure", "-baseline", "early", "-candidate", "lost-write"}, 1, 6},
		{"seal the result with its source, tools and builds", "", []string{bin, "seal", at("case.json"), "-out", at("sealed.json")}, 0, 1},
		{"check all of it again: records, replay, reduction, binaries", "", []string{bin, "verify", "-replay", "-rebuild", at("sealed.json")}, 0, 12},
	}
	if _, err := exec.LookPath(python); err == nil {
		steps = append(steps, step{"compare two versions of a real SQLite service", "", []string{bin, "external", "examples/booking/last-seat.json", "-targets", "examples/booking/targets.json", "-baseline", "v1", "-candidate", "v2", "-repeat", "5", "-out", at("service.json")}, 0, 9})
	} else {
		fmt.Println("no Python here, so the step with a real service is left out")
	}
	if *full {
		steps = append(steps,
			step{"vet", "", []string{"go", "vet", "./..."}, 0, 5},
			step{"all Go tests", "", []string{"go", "test", "-count=1", "./..."}, 0, 30},
			step{"2,100 seeded schedules", "", []string{bin, "sweep", "-seeds", "150", "-out", at("sweep.jsonl")}, 0, 22},
			step{"draw both corpora again and compare every byte", "", []string{"go", "run", "./scripts/corpus", "-check", "bench/v2"}, 0, 8},
			step{"reducers on the evaluation set", "", []string{"go", "run", "./scripts/reduction", "-out", at("reduction.jsonl"), "bench/v2/eval"}, 0, 200},
			step{"cost of exact branches", "", []string{"go", "run", "./scripts/travel", "-out", at("travel.jsonl")}, 0, 20},
			step{"against Porcupine and picire", "", []string{"go", "run", "./scripts/versus", "-out", tmp}, 0, 40},
			step{"broken rules", "", []string{"go", "run", "./scripts/mutate"}, 0, 90},
			step{"install the page's tools", "web", []string{npm, "ci", "--no-audit", "--no-fund"}, 0, 3},
			step{"type check", "web", []string{npm, "run", "check"}, 0, 3},
			step{"page tests", "web", []string{npm, "test"}, 0, 8},
			step{"browser tests", "web", []string{npx, "playwright", "test"}, 0, 60},
			step{"build everything twice and compare", "", []string{"go", "run", "./scripts/repro"}, 0, 40},
		)
	}
	failed := 0
	for i, s := range steps {
		if !strings.Contains(s.about, *only) && i > 0 {
			continue
		}
		start := time.Now()
		cmd := exec.Command(s.args[0], s.args[1:]...)
		cmd.Dir = s.dir
		out, err := cmd.CombinedOutput()
		code := cmd.ProcessState.ExitCode()
		if cmd.ProcessState == nil {
			code = -1
			out = append(out, err.Error()...)
		}
		word := "ok    "
		show := s.lines
		if code != s.want {
			word, show = "FAILED", 60
			failed++
		}
		shown := slices.Clone(s.args)
		for i := range shown {
			shown[i] = strings.ReplaceAll(strings.ReplaceAll(shown[i], bin, "ackfork"), tmp+string(filepath.Separator), "")
		}
		fmt.Printf("\n%d. %s\n   %s\n", i+1, s.about, strings.Join(shown, " "))
		text := strings.Split(strings.TrimRight(strings.NewReplacer("\r", "", tmp+string(filepath.Separator), "").Replace(string(out)), "\n"), "\n")
		for _, l := range text[max(0, len(text)-show):] {
			fmt.Println("   | " + l)
		}
		fmt.Printf("   %s exit %d, expected %d, %.1f s\n", word, code, s.want, time.Since(start).Seconds())
	}
	if *keep {
		fmt.Println("\nfiles are in", tmp)
	}
	fmt.Printf("\n%d steps did not end as documented\n", failed)
	if failed > 0 {
		if !*keep {
			os.RemoveAll(tmp)
		}
		os.Exit(1)
	}
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "check:", err)
		os.Exit(2)
	}
}
