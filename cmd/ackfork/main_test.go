package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"unicode/utf16"

	"ackfork/history"
	"ackfork/lab"
)

// Windows PowerShell 5.1 writes UTF-16 with a byte order mark for "command > file".
func TestReadsFilesPowerShellWrites(t *testing.T) {
	want, err := os.ReadFile("../../examples/histories/violation.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	units := utf16.Encode([]rune("\ufeff" + string(want)))
	little, big := make([]byte, 0, 2*len(units)), make([]byte, 0, 2*len(units))
	for _, u := range units {
		little, big = binary.LittleEndian.AppendUint16(little, u), binary.BigEndian.AppendUint16(big, u)
	}
	for name, b := range map[string][]byte{"plain": want, "utf-8 mark": append([]byte("\xef\xbb\xbf"), want...), "utf-16le": little, "utf-16be": big} {
		path := filepath.Join(t.TempDir(), "h.jsonl")
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := read(path, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if s := history.AuditBytes(got).Status; s != "violation" {
			t.Errorf("%s: %s", name, s)
		}
	}
}

// Exit codes are what a build script sees, so each documented one is checked.
func TestExitCodes(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "ackfork.exe")
	if out, err := exec.Command("go", buildArgs(bin)...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	write := func(name string, edit func(*lab.Recipe)) string {
		r, _ := lab.Scenario("last-seat")
		r.Actions = append([]lab.Action(nil), r.Actions...)
		edit(&r)
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	skipped := write("skipped.json", func(r *lab.Recipe) { r.Actions = append(r.Actions, lab.Action{ID: "extra", At: 5, Kind: "heal"}) })
	late := write("late.json", func(r *lab.Recipe) { r.Expect.Deadline = 300 })
	hidden := write("hidden.json", func(r *lab.Recipe) { *r = lab.Generate("disk-failure", 56) }) // the reduced case looks fixed
	used := filepath.Join(dir, "disks")
	files := "../../examples/histories/"
	for _, c := range []struct {
		want int
		args []string
	}{
		{exitOK, []string{"audit", files + "valid.jsonl"}},
		{exitViolation, []string{"audit", files + "violation.jsonl"}},
		{exitInput, []string{"audit", "-bogus", files + "legal.jsonl"}},
		{exitInput, []string{"audit", dir + "/missing.jsonl"}},
		{exitOK, []string{"audit", "-h"}},
		{exitOK, []string{"run", "last-seat"}},
		{exitViolation, []string{"run", "-policy", "early", "last-seat"}},
		{exitInput, []string{"run", "-seed", "abc", "last-seat"}},
		{exitInconclusive, []string{"run", skipped}},
		{exitViolation, []string{"run", late}},
		{exitViolation, []string{"run", "-policy", "silent", "last-seat"}},
		{exitInconclusive, []string{"run", "-store", used, "-stop-at", "300", "last-seat"}},
		{exitInconclusive, []string{"run", "-store", used, "last-seat"}},
		{exitInput, []string{"generate", "mixed", "12abc"}},
		{exitInput, []string{"generate", "mixed", "--", "-5"}},
		{exitOK, []string{"generate", "mixed", "12"}},
		{exitOK, []string{"review", "-in-process", "last-seat"}},
		{exitViolation, []string{"review", "-in-process", "-candidate", "silent", "last-seat"}},
		{exitViolation, []string{"review", "-in-process", "-candidate", "lost-write", "-reduce", "-strategy", "baseline-only", hidden}},
		{exitInput, []string{"review", "-in-process", "-reduce", "-strategy", "bogus", "last-seat"}},
		{exitInput, []string{"review", "-in-process", "-reduce", "-budget", "-5", "last-seat"}},
		{exitInput, []string{"sweep", "-policies", "bogus", "-out", dir + "/s"}},
		{exitInput, []string{"serve", "-addr", "0.0.0.0:7000"}},
		{exitInput, []string{"bogus"}},
	} {
		out, err := exec.Command(bin, c.args...).CombinedOutput()
		got := 0
		if x := (*exec.ExitError)(nil); errors.As(err, &x) {
			got = x.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("%v exits %d, want %d\n%.300s", c.args, got, c.want, out)
		}
	}
}
