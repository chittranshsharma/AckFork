// Command repro builds the public files twice, in two fresh folders at different
// paths with empty Go caches, and compares every program, the browser engine and
// the site byte for byte. Then it compares the result with the site that is
// checked in.
//
//	go run ./scripts/repro -out docs/evidence/v2/repro.json
//
// It says nothing about other systems: a Windows and a Linux program are never
// the same file. It exits with 1 on any difference.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"ackfork/evidence"
	"ackfork/review"
)

type Row struct {
	File   string `json:"file"`
	Kind   string `json:"kind"` // program | wasm | site
	First  string `json:"first"`
	Second string `json:"second"`
	Same   bool   `json:"same"`
	// CheckedIn compares with web/dist in the source, for wasm and site files:
	// same | different | missing | native-digests, when only the digests of the
	// native programs inside it differ, as they do on every other system.
	CheckedIn string `json:"checkedIn,omitempty"`
}

type Report struct {
	Schema string          `json:"schema"`
	Source evidence.Source `json:"source"`
	Go     string          `json:"go"`
	Node   string          `json:"node"`
	Target string          `json:"target"`
	Flags  []string        `json:"flags"`
	Rows   []Row           `json:"rows"`
}

// The recorded example names the digests of the native programs that made it.
const recorded = "examples/last-seat.case.json"

var native = regexp.MustCompile(`"(sha256|baselineBinding|candidateBinding)":"[0-9a-f]{64}"`)

func main() {
	out := flag.String("out", "", "write the report")
	spoil := flag.String("spoil", "", "append a line to this file in the second folder, to see a difference being caught")
	flag.Parse()
	root, err := review.ModuleRoot()
	check(err)
	source, err := evidence.Tree(root)
	check(err)
	files, err := evidence.PublicFiles(root)
	check(err)
	tmp, err := os.MkdirTemp("", "ackfork-repro-")
	check(err)
	defer os.RemoveAll(tmp)
	defer clean(tmp)

	start := time.Now()
	type half struct {
		sums map[string]string
		err  error
	}
	var ends [2]chan half
	for i, name := range []string{"a", filepath.Join("another", "much longer path")} {
		ends[i] = make(chan half, 1)
		go func() {
			dir := filepath.Join(tmp, name)
			err := evidence.CopyFiles(root, dir, files)
			if err == nil && i == 1 && *spoil != "" {
				err = spoilt(filepath.Join(dir, filepath.FromSlash(*spoil)))
			}
			var sums map[string]string
			if err == nil {
				sums, err = build(dir, filepath.Join(tmp, fmt.Sprint("cache", i)))
			}
			ends[i] <- half{sums, err}
		}()
	}
	a, b := <-ends[0], <-ends[1]
	if err := errors.Join(a.err, b.err); err != nil {
		clean(tmp)
		os.RemoveAll(tmp)
		check(err)
	}
	r := Report{Schema: "ackfork.repro/v1", Source: source, Go: runtime.Version(), Node: version("node", "--version"), Target: runtime.GOOS + "/" + runtime.GOARCH, Flags: review.BuildFlags}
	names := maps.Clone(a.sums)
	maps.Copy(names, b.sums)
	drift := 0
	for _, f := range slices.Sorted(maps.Keys(names)) {
		x := Row{File: f, Kind: "site", First: a.sums[f], Second: b.sums[f], Same: a.sums[f] == b.sums[f]}
		switch {
		case !strings.HasPrefix(f, "web/dist/"):
			x.Kind = "program"
		case strings.HasSuffix(f, ".wasm"):
			x.Kind = "wasm"
		}
		if x.Kind != "program" {
			x.CheckedIn = "same"
			if got, err := digest(filepath.Join(root, filepath.FromSlash(f))); err != nil {
				x.CheckedIn = "missing"
			} else if got != x.First {
				x.CheckedIn = "different"
			}
			if x.CheckedIn == "different" && strings.HasSuffix(f, recorded) && onlyNative(filepath.Join(root, filepath.FromSlash(f)), filepath.Join(tmp, "a", filepath.FromSlash(f))) {
				x.CheckedIn = "native-digests"
			}
		}
		if !x.Same || x.CheckedIn == "different" || x.CheckedIn == "missing" {
			drift++
		}
		r.Rows = append(r.Rows, x)
	}
	fmt.Printf("%d public files, %s\nbuilt twice with %s and Node %s for %s in %.0f s\n\n", source.Files, source.Tree, r.Go, r.Node, r.Target, time.Since(start).Seconds())
	fmt.Printf("%-44s %-8s %-10s %-15s %s\n", "file", "kind", "two builds", "checked in", "SHA-256")
	for _, x := range r.Rows {
		same := "same"
		if !x.Same {
			same = "DIFFERENT"
		}
		fmt.Printf("%-44s %-8s %-10s %-15s %.16s\n", x.File, x.Kind, same, x.CheckedIn, x.First)
	}
	if *out != "" {
		j, err := json.MarshalIndent(r, "", " ")
		check(err)
		check(os.WriteFile(*out, append(j, '\n'), 0o644))
	}
	if drift > 0 {
		fmt.Printf("\nfiles that differ: %d\n", drift)
		clean(tmp)
		os.RemoveAll(tmp)
		os.Exit(1)
	}
	fmt.Println("\nno difference")
}

func onlyNative(a, b string) bool {
	x, err := os.ReadFile(a)
	y, err2 := os.ReadFile(b)
	// Bindings depend on native binary digests. Validate both complete files
	// before removing only the platform-dependent values for this comparison.
	if err != nil || err2 != nil || !review.VerifyCase(x, false).Consistent || !review.VerifyCase(y, false).Consistent {
		return false
	}
	replace := []byte(`"$1":""`)
	return bytes.Equal(native.ReplaceAll(x, replace), native.ReplaceAll(y, replace))
}

func build(dir, cache string) (map[string]string, error) {
	env := append(os.Environ(), "GOCACHE="+cache)
	env = append(env, review.BuildFlags[2:]...)
	run := func(sub, name string, args ...string) error {
		cmd := exec.Command(name, args...)
		cmd.Dir, cmd.Env = filepath.Join(dir, sub), env
		if b, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, b)
		}
		return nil
	}
	bin := filepath.Join(dir, "out") + string(filepath.Separator)
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return nil, err
	}
	// The site is built first, because the program embeds it. An old copy must not pass for a new one.
	if err := os.RemoveAll(filepath.Join(dir, "web", "dist")); err != nil {
		return nil, err
	}
	for _, c := range [][]string{
		{"web", npm(), "ci", "--no-audit", "--no-fund", "--prefer-offline"},
		{"web", npm(), "run", "build"},
		{".", "go", "build", review.BuildFlags[0], review.BuildFlags[1], "-o", bin, "./cmd/ackfork", "./builds/..."},
	} {
		if err := run(c[0], c[1], c[2:]...); err != nil {
			return nil, err
		}
	}
	sums := map[string]string{}
	for from, as := range map[string]string{bin: "", filepath.Join(dir, "web", "dist"): "web/dist/"} {
		err := filepath.WalkDir(from, func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			rel, err := filepath.Rel(from, p)
			if err != nil {
				return err
			}
			name := as + filepath.ToSlash(rel)
			if as == "" {
				name = strings.TrimSuffix(name, ".exe")
				if name != "ackfork" {
					name = "builds/" + name
				}
			}
			sums[name], err = digest(p)
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return sums, nil
}

func npm() string {
	if runtime.GOOS == "windows" {
		return "npm.cmd"
	}
	return "npm"
}

func version(name string, args ...string) string {
	b, err := exec.Command(name, args...).Output()
	check(err)
	return strings.TrimSpace(string(b))
}

func digest(name string) (string, error) {
	b, err := os.ReadFile(name)
	if err != nil {
		return "", err
	}
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:]), nil
}

func spoilt(name string) error {
	f, err := os.OpenFile(name, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteString("\nvar spoilt = \"yes\"\n\nfunc init() { println(spoilt) }\n")
	return errors.Join(err, f.Close())
}

// clean lets RemoveAll delete a folder that Go wrote read-only.
func clean(dir string) {
	_ = filepath.WalkDir(dir, func(p string, _ fs.DirEntry, _ error) error { _ = os.Chmod(p, 0o700); return nil })
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "repro:", err)
		os.Exit(2)
	}
}
