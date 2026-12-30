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
	{"sign off with a failed control", "review/compare.go", "for _, k := range ran {\n\t\tif !k.OK {", "for _, k := range ran {\n\t\tif false {", "review"},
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
	// Version 2. First what each new mechanism breaks in the real code,
	{"snapshot moves only the position", "raft/raft.go", "n.Snap, n.Log, n.Machine = sn, rest, sn.Machine", "n.Snap, n.Log = sn, rest", "raft"},
	{"restart without finished requests", "raft/raft.go", "Machine: d.Snap.Machine.clone(),", "Machine: func() Machine { m := d.Snap.Machine.clone(); m.Done = nil; return m }(),", "teaching"},
	{"give one buyer's receipt to another", "raft/machine.go", "if d.Buyer != c.Buyer || d.Resource != c.Resource {", "if false {", "raft"},
	{"go on after a failed disk write", "lab/sim.go", "if _, ok := s.who.(Shrugger); !ok {", "if false {", "teaching"},
	// then the rules that notice,
	{"miss a receipt for someone else", "history/audit.go", "if e.Owner != k.op.Buyer {", "if false {", "history"},
	{"miss an answer that changed", "history/audit.go", "if a := k.ends[0]; a.Result != e.Result", "if a := k.ends[0]; false && a.Result != e.Result", "history"},
	{"miss a refusal without a winner", "history/audit.go", "\tcase v == Violated:\n\t\tr.Contract = Violated", "\tcase v == Violated:\n\t\tr.Contract = Legal", "history"},
	{"miss an abandoned request", "review/judge.go", "if len(f.Requests) == 0 {", "if true {", "review"},
	{"call an answered request abandoned", "review/judge.go", "by == nil || !late[r.Request] ||", "by == nil ||", "review"},
	{"take queued for an answer", "review/judge.go", "case \"timeout\", \"retry\", \"queued\", \"pending\":", "case \"timeout\", \"retry\", \"pending\":", "review"},
	// and the teaching faults themselves: a harmless one must be noticed too.
	{"disarm forgetful", "teaching/mechanisms.go", "next.Machine.Done = nil", "", "teaching"},
	{"disarm crossed", "teaching/mechanisms.go", "if s.Resource == c.Resource && s.Out.Result == \"confirmed\" {", "if false {", "teaching"},
	{"disarm stale-install", "teaching/mechanisms.go", "if how == \"install\" {", "if how == \"never\" {", "teaching"},
	{"disarm lost-write", "lab/sim.go", "if refused || h.torn && p.Snap == nil {", "if false && refused {", "teaching"},
	{"disarm parked", "teaching/mechanisms.go", "if c.Kind != \"reserve\" || l.Known {", "if true {", "teaching"},
	// The hybrid reducer.
	{"keep a guess nobody checked", "review/hybrid.go", "if d.verify(all) == \"\" {", "if d.verify(all); true {", "review"},
	{"spend past the limit", "review/hybrid.go", "return d.Calls+n+verifyCost <= d.Limits.Calls &&", "return true &&", "review"},
	{"share results between builds", "review/hybrid.go", "role, x.Build(), d.Signature, r}", "role, d.Signature, r}", "review"},
	{"ignore a run that differs", "review/hybrid.go", "ok && old != v {", "false && ok && old != v {", "review"},
	{"reuse results of an unsteady service", "review/hybrid.go", "d.reuse = false", "d.reuse = true", "review"},
	{"not count a hybrid run", "review/hybrid.go", "d.count(kind)\n", "*kind++\n", "review"},
	{"call a cut search complete", "review/hybrid.go", "d.Account.Complete = !d.spent", "d.Account.Complete = true", "review"},
	// Exact branches.
	{"enter one step too early", "lab/branch.go", "for s.units < p.unit && s.Step()", "for s.units+1 < p.unit && s.Step()", "lab"},
	{"move an inexact cursor silently", "lab/branch.go", "p.Exact, p.unit, p.events = c.Seq == m.last && m.kind != \"close\"", "p.Exact, p.unit, p.events = m.kind != \"close\"", "lab"},
	{"branch without checking the past", "lab/branch.go", "prefix(s.t.Events) != c.Prefix", "false", "lab"},
	{"share a checkpoint instead of copying it", "lab/branch.go", "s := l.points[i].Clone()", "s := l.points[i]", "lab"},
	{"accept a cursor of another run", "lab/branch.go", "case c.Parent != l.Trace.Digest:", "case false:", "lab"},
	{"show a green headline for a failing full case", "review/compare.go", "case full.Decision != Fixed && s.Reduced == Fixed:", "case false:\n\tcase full.Decision != Fixed && s.Reduced == Fixed:\n\t\ts.OK = true", "api"},
	// Commands, requests and outside services.
	{"exit 0 after a broken protocol", "cmd/ackfork/main.go", "case s.Invariants.Status == \"violation\":\n\t\treturn exitViolation", "case s.Invariants.Status == \"violation\":\n\t\treturn exitOK", "cmd/ackfork"},
	{"exit 0 for a run that was cut short", "cmd/ackfork/main.go", "case stopped || s.Evidence.Status", "case s.Evidence.Status", "cmd/ackfork"},
	{"skip a control run", "review/compare.go", "for _, x := range controlRuns(r) {", "for _, x := range controlRuns(r)[1:] {", "review"},
	{"call a case minimal after a crash", "review/reduce.go", "\t\td.OneMinimal = false\n\t\td.Stop = \"a version", "\t\td.Stop = \"a version", "review"},
	{"go on after the caller left", "api/api.go", "if err := l.ctx.Err(); err != nil {", "if err := l.ctx.Err(); false && err != nil {", "api"},
	{"open a changed trace", "api/api.go", "if !t.Sound() {", "if false {", "api"},
	{"wait past the deadline of a call", "external/run.go", "time.Duration(ask.Deadline)*time.Millisecond", "time.Duration(ask.Deadline)*time.Second", "external"},
	{"call a silent candidate fixed", "external/evidence.go", "case silent > 0:", "case false:", "external"},
	// Sealed evidence.
	{"trust any signature", "evidence/verify.go", "ed25519.Verify(trust, pae(body), sig)", "true", "evidence"},
	{"miss a changed part", "evidence/manifest.go", "case have != want.Members[k]:", "case have != want.Members[k] && false:", "evidence"},
	{"miss a swapped build", "evidence/verify.go", "len(out) == 0 && !maps.Equal(used, a.Manifest.Stable.Artifacts)", "false", "evidence"},
	{"believe a claim of minimality", "review/reduce.go", "\"remove \"+id); x.Accepted {", "\"remove \"+id); false && x.Accepted {", "evidence"},
	{"believe a reduction log", "evidence/verify.go", "case !again:", "case !again && false:", "evidence"},
	{"seal builds of another source", "evidence/seal.go", "if !maps.Equal(now, s.Artifacts) {", "if !maps.Equal(now, s.Artifacts) && false {", "evidence"},
	{"call other binaries a match", "evidence/seal.go", "case !maps.Equal(got, s.Artifacts):", "case false:", "evidence"},
	{"exit 0 for a check that could not run", "cmd/ackfork/main.go", "\t\tdefault:\n\t\t\tcode = max(code, exitInconclusive)", "\t\tdefault:", "cmd/ackfork"},
	{"claim something from unusable runs", "external/evidence.go", "case unusable > 0 || short:", "case false:", "external"},
	{"store writes behind a hole", "lab/sim.go", "if refused || h.torn && p.Snap == nil {", "if refused {", "lab"},
	{"keep a refused snapshot", "lab/sim.go", "if refused || h.torn && p.Snap == nil {", "if refused && p.Snap == nil || h.torn && p.Snap == nil {", "lab"},
	{"drop a branch's requests from the controls", "review/compare.go", "for _, c := range r.Cuts {\n\t\tfor _, a := range c.Do {\n\t\t\ta.At", "for _, c := range r.Cuts[:0] {\n\t\tfor _, a := range c.Do {\n\t\t\ta.At", "review"},
	{"let an unanswered read pass", "review/compare.go", "case len(c.Contract.Unresolved) > 0:", "case false:", "review"},
	{"accept half a character", "history/parse.go", "if half(b) {", "if half(b) && false {", "history"},
	{"take no seats for one", "history/parse.go", "case c.Capacity != 1:", "case c.Capacity > 1:", "history"},
	{"believe a sealed program without running it", "evidence/seal.go", "} else if again.Digest != t.Digest {", "} else if again.Digest != t.Digest && false {", "evidence"},
	{"write over another test", "cmd/ackfork/main.go", "if err == nil && !force && strings", "if err == nil && !force && false && strings", "cmd/ackfork"},
	{"keep folder names in an error", "review/runner.go", "return absolute.ReplaceAllString(s, \"$1(path)\")", "return s", "review"},
}

func main() {
	only := ""
	if len(os.Args) > 1 {
		only = os.Args[1] // part of a name or file, to repeat some
	}
	tmp, err := os.MkdirTemp("", "ackfork-mutate-")
	check(err)
	defer os.RemoveAll(tmp)
	fmt.Printf("%-46s %-9s %-12s %s\n", "broken rule", "package", "its tests", "safe seeds in the lab")
	missed, ran := 0, 0
	lines := make([]chan string, len(mutants))
	slots := make(chan bool, 4) // each one compiles and tests on several cores by itself
	for i, m := range mutants {
		if !strings.Contains(m.name+" "+m.file, only) {
			continue
		}
		ran++
		lines[i] = make(chan string, 1)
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
		go func() {
			slots <- true
			defer func() { <-slots }()
			own, seeds := run("-vet=off", "./"+m.tests), "-"
			if m.tests == "raft" {
				seeds = run("-vet=off", "-run", "TestSafeSeeds|TestLastSeat|TestCrash|TestSnapshot", "./lab")
			}
			lines[i] <- fmt.Sprintf("%-46s %-9s %-12s %s", m.name, m.tests, own, seeds)
		}()
	}
	for _, l := range lines {
		if l == nil {
			continue
		}
		line := <-l
		if strings.Contains(line, " missed ") {
			missed++
		}
		fmt.Println(line)
	}
	fmt.Printf("%d of %d caught by the package's own tests\n", ran-missed, ran)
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
