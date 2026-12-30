package evidence

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"ackfork/lab"
	"ackfork/review"
)

// PublicFiles lists the files that belong to the project, uncommitted ones
// included, sorted, with forward slashes. Without Git it takes every file that
// the ignore rules would keep.
func PublicFiles(root string) ([]string, error) {
	var out []string
	if _, err := os.Stat(filepath.Join(root, ".git")); err == nil {
		b, err := git(root, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
		if err != nil {
			return nil, err
		}
		for _, f := range strings.Split(b, "\x00") {
			if i, err := os.Lstat(filepath.Join(root, filepath.FromSlash(f))); f != "" && err == nil && i.Mode().IsRegular() {
				out = append(out, f)
			}
		}
	} else {
		skip := []string{".git", ".ackfork", ".claude", "node_modules", "web/public/examples", "__pycache__"}
		err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if e.IsDir() {
				if slices.Contains(skip, rel) || slices.Contains(skip, e.Name()) {
					return filepath.SkipDir
				}
				return nil
			}
			if e.Type().IsRegular() && path.Ext(rel) != ".exe" && rel != "web/public/ackfork.wasm" && rel != "web/public/wasm_exec.js" {
				out = append(out, rel)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func git(root string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	b, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return string(b), nil
}

// BuildReport is where scripts/repro writes. It holds the digest of the tree, so
// it is the one public file that the digest leaves out.
const BuildReport = "docs/evidence/v2/repro.json"

// Tree describes the source at root. The digest is the one that Go's module
// system calls h1: SHA-256 over sorted lines of file digest, two spaces and name.
func Tree(root string) (Source, error) {
	files, err := PublicFiles(root)
	if err != nil {
		return Source{}, err
	}
	files = slices.DeleteFunc(files, func(f string) bool { return f == BuildReport })
	h := sha256.New()
	for _, f := range files {
		if strings.Contains(f, "\n") {
			return Source{}, errors.New("a file name holds a line break")
		}
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		if err != nil {
			return Source{}, err
		}
		fmt.Fprintf(h, "%s  %s\n", sum(b), f)
	}
	s := Source{Revision: "unknown", State: "unknown", Files: len(files), Tree: "h1:" + base64.StdEncoding.EncodeToString(h.Sum(nil))}
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		return s, nil
	}
	if rev, err := git(root, "rev-parse", "HEAD"); err == nil {
		s.Revision = strings.TrimSpace(rev)
	}
	if st, err := git(root, "status", "--porcelain"); err == nil {
		s.State = "clean"
		if strings.TrimSpace(st) != "" {
			s.State = "dirty"
		}
	}
	return s, nil
}

// locks are the files that pin dependencies.
var locks = []string{"go.mod", "go.sum", "vendor/modules.txt", "web/package-lock.json", "compare/porcupine/go.sum", "compare/requirements.txt"}

// Seal describes a result that was just made from the source at root. export
// names a folder under regress/cases or regress/services, or is empty.
func Seal(subject []byte, root, export string, key ed25519.PrivateKey) (*Sealed, error) {
	if IsSealed(subject) {
		return nil, errors.New("this file is already sealed")
	}
	if a := Check(subject, Options{Replay: true}); !a.Consistent {
		return nil, fmt.Errorf("refusing to seal this file: it is %s. %s", a.Status, strings.Join(a.Discrepancies, "; "))
	}
	s, volatile, err := members(subject)
	if err != nil {
		return nil, err
	}
	if s.Source, err = Tree(root); err != nil {
		return nil, err
	}
	s.Toolchain, s.Target, s.Flags = "", runtime.GOOS+"/"+runtime.GOARCH, review.BuildFlags
	if s.Toolchain, err = toolchain(root); err != nil {
		return nil, err
	}
	s.Locks, s.Exports, s.Artifacts = map[string]string{}, map[string]string{}, map[string]string{}
	for _, f := range locks {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		s.Locks[f] = sum(b)
	}
	if export != "" {
		if s.Exports, err = exported(root, export); err != nil {
			return nil, err
		}
	}
	m := Manifest{Schema: ManifestSchema, Volatile: volatile}
	c, err := review.DecodeCase(subject)
	if err != nil {
		c = nil // the evidence of an outside service
	}
	if c != nil && c.Review != nil {
		for _, side := range []*review.Side{c.Review.Baseline, c.Review.Candidate} {
			if side != nil && side.Build.Separate {
				s.Artifacts[side.Build.ID] = side.Build.SHA256
			}
		}
	}
	// A stale binary would tie the result to a source it was not made from.
	if len(s.Artifacts) > 0 {
		now, err := compile(root, slices.Sorted(maps.Keys(s.Artifacts)), made(c))
		if err != nil {
			return nil, err
		}
		if !maps.Equal(now, s.Artifacts) {
			return nil, errors.New("the builds in this result are not what the source here gives. Run: go run ./cmd/ackfork build, then make the result again")
		}
	}
	m.Stable = s
	return Wrap(subject, m, key)
}

func exported(root, name string) (map[string]string, error) {
	if strings.ContainsAny(name, `/\.:`) {
		return nil, fmt.Errorf("%q is not the name of an exported test", name)
	}
	out := map[string]string{}
	for _, dir := range []string{"regress/cases/" + name, "regress/services/" + name} {
		files, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(dir)))
		if err != nil {
			continue
		}
		for _, f := range files {
			b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(dir), f.Name()))
			if err != nil {
				return nil, err
			}
			out[dir+"/"+f.Name()] = sum(b)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("there is no exported test called %q", name)
	}
	return out, nil
}

func toolchain(root string) (string, error) {
	cmd := exec.Command("go", "env", "GOVERSION")
	cmd.Dir = root
	b, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("no Go toolchain here: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

// errEvents means that a build ran and gave something else than the record.
var errEvents = errors.New("it does not give the recorded events")

// made returns a check for one build: run the recorded recipes with it and
// compare every event. A digest shows which program is meant. Only this shows
// that the program is the one behind the records.
func made(c *review.Case) func(id, bin string) error {
	return func(id, bin string) error {
		p, err := review.OpenProcess(id, bin)
		if err != nil {
			return err
		}
		for _, x := range []struct {
			p *review.Pair
			v *review.Review
		}{{c.Full, c.Review}, {c.Reduced, c.ReducedReview}} {
			if x.p == nil || x.v == nil {
				continue
			}
			for i, s := range []*review.Side{x.v.Baseline, x.v.Candidate} {
				t := []*lab.Trace{x.p.Baseline, x.p.Candidate}[i]
				if s == nil || !s.Build.Separate || s.Build.ID != id {
					continue
				}
				if again, err := p.Run(t.Recipe); err != nil {
					return err
				} else if again.Digest != t.Digest {
					return fmt.Errorf("build %s: %w", id, errEvents)
				}
			}
		}
		return nil
	}
}

// compile builds programs from a private copy of the Go sources at root, hands
// each one to check, and returns their digests.
func compile(root string, ids []string, check func(id, bin string) error) (map[string]string, error) {
	files, err := PublicFiles(root)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "ackfork-rebuild-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	files = slices.DeleteFunc(files, func(f string) bool {
		return path.Ext(f) != ".go" && !strings.HasPrefix(f, "vendor/") && f != "go.mod" && f != "go.sum"
	})
	if err := CopyFiles(root, dir, files); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, id := range ids {
		bin := filepath.Join(dir, "out.bin")
		if err := review.CompileBuild(dir, id, bin); err != nil {
			return nil, err
		}
		b, err := os.ReadFile(bin)
		if err != nil {
			return nil, err
		}
		h := sha256.Sum256(b)
		out[id] = hex.EncodeToString(h[:])
		if err := check(id, bin); err != nil {
			return out, err
		}
	}
	return out, nil
}

// CopyFiles copies the named files below one folder into another.
func CopyFiles(from, to string, files []string) error {
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(from, filepath.FromSlash(f)))
		if err != nil {
			return err
		}
		dst := filepath.Join(to, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (a *Assurance) rebuild(c *review.Case, o Options) {
	if a.Manifest == nil {
		a.set(Rebuild, NotRun, "Not run. Without a manifest nothing says which source and tools made the builds.")
		return
	}
	s := a.Manifest.Stable
	here := runtime.GOOS + "/" + runtime.GOARCH
	switch {
	case len(s.Artifacts) == 0:
		a.set(Rebuild, None, "No separate builds ran, so there is no binary to compare.")
		return
	case !a.Consistent:
		a.set(Rebuild, NotRun, "Not run, because the records do not match.")
		return
	case o.Root == "":
		a.set(Rebuild, NotRun, "Not run. The digests of the builds are statements by the author.")
		return
	case here != s.Target:
		a.set(Rebuild, Missing, "The builds are for %s and this is %s. Binaries of two systems cannot be compared.", s.Target, here)
		return
	}
	v, err := toolchain(o.Root)
	if err != nil {
		a.set(Rebuild, Missing, "There is no Go toolchain here. It needs %s.", s.Toolchain)
		return
	}
	if v != s.Toolchain {
		a.set(Rebuild, Missing, "The builds need %s and this is %s.", s.Toolchain, v)
		return
	}
	tree, err := Tree(o.Root)
	if err != nil {
		a.set(Rebuild, Missing, "The source here cannot be read: %v.", err)
		return
	}
	same := tree.Tree == s.Source.Tree
	got, err := compile(o.Root, slices.Sorted(maps.Keys(s.Artifacts)), made(c))
	sealed := true // as far as it got
	for id, sum := range got {
		sealed = sealed && s.Artifacts[id] == sum
	}
	switch {
	case errors.Is(err, errEvents) && sealed:
		a.set(Rebuild, Mismatch, "The sealed builds did not make these records: %v.", err)
	case err != nil && same:
		a.set(Rebuild, Missing, "The build did not finish here: %v.", err)
	case err != nil || !maps.Equal(got, s.Artifacts) && !same:
		a.set(Rebuild, Unproven, "The source here is not the sealed source, and it does not give these binaries. Check out the sealed source first.")
	case !maps.Equal(got, s.Artifacts):
		a.set(Rebuild, Mismatch, "The same source and tools gave other binaries here.")
	case !same:
		a.set(Rebuild, Agreed, "%d builds from the source here are the sealed binaries, byte for byte, and they give the recorded events. Other files in this tree are not as they were when it was sealed.", len(got))
	default:
		a.set(Rebuild, Agreed, "%d builds from the sealed source are the same, byte for byte, and they give the recorded events.", len(got))
	}
}
