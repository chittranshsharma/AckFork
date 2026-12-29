// Command mutate breaks one rule at a time and checks that a test notices. It
// uses build overlays, so no source file is changed.
//
//	go run ./scripts/mutate
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type mutant struct{ name, file, old, new, tests string }

var mutants = []mutant{
	{"vote twice in a term", "raft/raft.go", "(n.Vote == 0 || n.Vote == m.From)", "true", "raft"},
	{"vote for a stale log", "raft/raft.go", "n.Vote == m.From) && fresh", "n.Vote == m.From) && (fresh || true)", "raft"},
	{"commit an old-term entry by counting", "raft/raft.go", "i <= n.Commit || t != n.Term", "i <= n.Commit || t < 0", "raft"},
	{"skip the previous-entry check", "raft/raft.go", "!ok || t != prevTerm", "!ok || t != prevTerm && false", "raft"},
	{"commit past the verified prefix", "raft/raft.go", "min(m.Commit, match)", "min(m.Commit, n.last())", "raft"},
	{"send before the write is stored", "raft/raft.go", "append([]Effect{{Kind: \"persist\", Persist: p}}, n.out...)", "append(n.out, Effect{Kind: \"persist\", Persist: p})", "raft"},
	{"forget earlier answers", "raft/machine.go", "if d, ok := m.Done[c.Request]; ok {", "if d, ok := m.Done[c.Request]; ok && false {", "raft"},
	{"run a stale apply callback", "raft/raft.go", "if i != n.Applied+1 || i > n.Commit {", "if false {", "raft"},
	{"accept an older snapshot", "raft/raft.go", "m.Snap.Index > n.Commit", "true", "raft"},
	{"deliver across a partition", "lab/sim.go", "s.group != nil && s.group[it.msg.From]", "false && s.group[it.msg.From]", "lab"},
	{"keep callbacks across a crash", "lab/sim.go", "h.up && h.inc == it.inc {\n\t\t\ts.step(it.node, raft.Input{Kind: \"timer\"", "h.up {\n\t\t\ts.step(it.node, raft.Input{Kind: \"timer\"", "lab"},
	{"miss two receipts for one seat", "history/audit.go", "for _, w := range won {", "for _, w := range won[:0] {", "history"},
	{"miss a stale read", "history/audit.go", "&& before(e, q.calls[0])", "&& false", "history"},
	{"call a partial history legal", "history/audit.go", "case len(r.Gaps) > 0:", "case false:", "history"},
	{"treat silence as progress", "review/judge.go", "p.Status = \"failed\"", "_ = ok", "review"},
	{"reduce without checking the candidate", "review/reduce.go", "case d.Strategy != Paired:", "case true:", "review"},
	{"sign off with a failed control", "review/compare.go", "if !k.OK {\n\t\t\treturn give", "if false {\n\t\t\treturn give", "review"},
	{"trust stored verdicts", "review/case.go", "if stored.Decision != got {", "if false {", "review"},
	{"call another customer's failure the same", "review/reduce.go", "case sameJSON(Sign(*f, t.History), d.Signature):", "case f.Rule == d.Signature.Rule && len(d.Signature.Saw) > 0:", "review"},
	{"leave a fault open", "review/reduce.go", "!ends(r, a) && ends(original, a)", "false && ends(r, a)", "review"},
	{"forget to count a run", "review/reduce.go", "\t\t\td.Calls++\n\t\t\tif k := control", "\t\t\tif k := control", "review"},
	{"miss a replica with another state", "lab/observer.go", "} else if !reflect.DeepEqual(old, r.Machine) {", "} else if false && reflect.DeepEqual(old, r.Machine) {", "lab"},
	{"judge a used disk as a fresh start", "lab/sim.go", "if d.Snap.Index+len(d.Log) > 0 {", "if d.Snap.Index < 0 {", "lab"},
	{"save after a failed write", "storage/wal.go", "l.err = l.save(p)", "return l.save(p)", "storage"},
	{"trust line order over ord", "history/audit.go", "rows[i].Type == \"invoke\" && rows[j].Type != \"invoke\"", "false", "history"},
	{"ignore an answer with no commit", "review/judge.go", "if s.Landmarks.Unsupported == 0 {", "if true {", "review"},
	{"accept a case with doubled keys", "review/case.go", "history.CheckShape(b, 32); err != nil", "history.CheckShape(b, 32); false && err != nil", "review"},
	{"accept a damaged record", "storage/wal.go", "if crc32.Checksum(payload, table) != binary.LittleEndian.Uint32(b[8:]) {", "if false {", "storage"},
}

func main() {
	tmp, err := os.MkdirTemp("", "ackfork-mutate-")
	check(err)
	defer os.RemoveAll(tmp)
	missed := 0
	fmt.Printf("%-40s %-9s %-12s %s\n", "broken rule", "package", "its tests", "safe seeds in the lab")
	for i, m := range mutants {
		src, err := os.ReadFile(m.file)
		check(err)
		if strings.Count(string(src), m.old) != 1 {
			check(fmt.Errorf("%s: pattern matches %d times in %s", m.name, strings.Count(string(src), m.old), m.file))
		}
		abs, err := filepath.Abs(m.file)
		check(err)
		changed := filepath.Join(tmp, fmt.Sprintf("%d.go", i))
		check(os.WriteFile(changed, []byte(strings.Replace(string(src), m.old, m.new, 1)), 0o600))
		overlay := filepath.Join(tmp, fmt.Sprintf("%d.json", i))
		b, err := json.Marshal(map[string]any{"Replace": map[string]string{abs: changed}})
		check(err)
		check(os.WriteFile(overlay, b, 0o600))

		run := func(args ...string) string {
			out, err := exec.Command("go", append([]string{"test", "-short", "-count=1", "-overlay", overlay}, args...)...).CombinedOutput()
			switch {
			case err == nil:
				return "missed"
			case strings.Contains(string(out), "[build failed]"):
				check(fmt.Errorf("%s does not compile:\n%s", m.name, out))
			}
			return "caught"
		}
		own, seeds := run("-vet=off", "./"+m.tests), "-"
		if m.tests == "raft" {
			seeds = run("-vet=off", "-run", "TestSafeSeeds|TestLastSeat|TestCrash|TestSnapshot", "./lab")
		}
		if own == "missed" {
			missed++
		}
		fmt.Printf("%-40s %-9s %-12s %s\n", m.name, m.tests, own, seeds)
	}
	fmt.Printf("%d of %d caught by the package's own tests\n", len(mutants)-missed, len(mutants))
	if missed > 0 {
		os.Exit(1)
	}
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "mutate:", err)
		os.Exit(2)
	}
}
