package storage

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"ackfork/history"
	"ackfork/lab"
	"ackfork/raft"
)

func entry(i, t int, buyer string) raft.Entry {
	return raft.Entry{Index: i, Term: t, Cmd: raft.Command{Kind: "reserve", Resource: lab.Seat, Buyer: buyer, Request: "req-" + buyer}}
}

func open(t *testing.T, dir string) (*Log, raft.Durable, Recovery) {
	t.Helper()
	l, d, rec, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() }) // Windows cannot remove a directory with an open file in it
	return l, d, rec
}

func same(t *testing.T, got, want raft.Durable) {
	t.Helper()
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(want)
	if string(a) != string(b) {
		t.Fatalf("recovered %s\nwant      %s", a, b)
	}
}

var writes = []raft.Persist{
	{Term: 1, Vote: 1},
	{Term: 1, Vote: 1, Append: []raft.Entry{entry(1, 1, "a"), entry(2, 1, "b")}},
	{Term: 2, Vote: 0, Truncate: 2, Append: []raft.Entry{entry(2, 2, "c"), entry(3, 2, "d")}},
	{Term: 2, Vote: 0, Truncate: 3, Snap: &raft.Snapshot{Index: 2, Term: 2, Machine: raft.Machine{Seats: map[string]string{lab.Seat: "a"}}}, Append: []raft.Entry{entry(3, 2, "d")}},
	{Term: 3, Vote: 2, Append: []raft.Entry{entry(4, 3, "e")}},
}

func fill(t *testing.T, dir string, n int) raft.Durable {
	t.Helper()
	l, d, _ := open(t, dir)
	for _, p := range writes[:n] {
		if err := l.Save(p); err != nil {
			t.Fatal(err)
		}
		d = d.With(p)
	}
	l.Close()
	return d
}

func TestReopenAfterEveryWrite(t *testing.T) {
	for n := 0; n <= len(writes); n++ {
		dir := t.TempDir()
		want := fill(t, dir, n)
		_, got, _ := open(t, dir)
		same(t, got, want)
	}
}

func TestTornTailLosesOnlyTheLastRecord(t *testing.T) {
	dir := t.TempDir()
	fill(t, dir, 2)
	one := size(t, dir)
	before := fill(t, t.TempDir(), 2)
	dir2 := t.TempDir()
	fill(t, dir2, 3)
	full, _ := os.ReadFile(filepath.Join(dir2, walName))
	for cut := one + 1; cut < len(full); cut++ {
		d := t.TempDir()
		must(t, os.WriteFile(filepath.Join(d, walName), full[:cut], 0o600))
		l, got, rec := open(t, d)
		same(t, got, before)
		if rec.TornBytes != cut-one {
			t.Fatalf("cut %d: reported %d torn bytes", cut, rec.TornBytes)
		}
		// The log stays usable after the cut.
		must(t, l.Save(writes[2]))
		l.Close()
		_, got, _ = open(t, d)
		same(t, got, before.With(writes[2]))
	}
	// Some filesystems leave zeros where the last write should be.
	d := t.TempDir()
	must(t, os.WriteFile(filepath.Join(d, walName), append(full[:one:one], make([]byte, 40)...), 0o600))
	_, got, _ := open(t, d)
	same(t, got, before)
}

func size(t *testing.T, dir string) int {
	st, err := os.Stat(filepath.Join(dir, walName))
	must(t, err)
	return int(st.Size())
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestInteriorCorruptionIsRefused(t *testing.T) {
	dir := t.TempDir()
	fill(t, dir, 3)
	path := filepath.Join(dir, walName)
	good, _ := os.ReadFile(path)
	for i := range good {
		bad := append([]byte(nil), good...)
		bad[i] ^= 0x40
		must(t, os.WriteFile(path, bad, 0o600))
		if _, _, _, err := Open(dir); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("flipped byte %d of %d: %v", i, len(good), err)
		}
	}
}

func TestCorruptSnapshotIsRefused(t *testing.T) {
	dir := t.TempDir()
	fill(t, dir, 5)
	path := filepath.Join(dir, snapName)
	b, _ := os.ReadFile(path)
	must(t, os.WriteFile(path, b[:len(b)-1], 0o600))
	if _, _, _, err := Open(dir); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("got %v", err)
	}
}

func TestCrashBetweenSnapshotAndLogRewrite(t *testing.T) {
	old := t.TempDir()
	fill(t, old, 3)
	next := t.TempDir()
	want := fill(t, next, 4)
	// New snapshot published, old log still in place, a stray temporary file left behind.
	snap, _ := os.ReadFile(filepath.Join(next, snapName))
	must(t, os.WriteFile(filepath.Join(old, snapName), snap, 0o600))
	must(t, os.WriteFile(filepath.Join(old, walName+".tmp"), []byte("half"), 0o600))
	_, got, _ := open(t, old)
	same(t, got, want)
}

func TestRefusesOversizeRecord(t *testing.T) {
	l, _, _ := open(t, t.TempDir())
	big := raft.Persist{Term: 1, Append: []raft.Entry{entry(1, 1, string(make([]byte, maxRecord)))}}
	if err := l.Save(big); err == nil {
		t.Fatal("wrote a record it could not read back")
	}
}

// TestMain doubles as the child process for the kill test.
func TestMain(m *testing.M) {
	if dir := os.Getenv("ACKFORK_TEST_CHILD"); dir != "" {
		stop, _ := strconv.Atoi(os.Getenv("ACKFORK_TEST_STOP"))
		r, _ := lab.Scenario("last-seat")
		c, err := OpenCluster(dir, r.Nodes)
		if err == nil {
			_, err = lab.RunWith(r, lab.Safe{}, lab.Options{Boot: c.Boot, Save: c.Save, StopAt: stop})
		}
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		fmt.Println("ready")
		select {} // hold the files open until the parent kills this process
	}
	os.Exit(m.Run())
}

func killChild(t *testing.T, dir string, stop int) {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "ACKFORK_TEST_CHILD="+dir, "ACKFORK_TEST_STOP="+strconv.Itoa(stop))
	out, err := cmd.StdoutPipe()
	must(t, err)
	must(t, cmd.Start())
	line, _ := bufio.NewReader(out).ReadString('\n')
	must(t, cmd.Process.Kill())
	_ = cmd.Wait()
	if line != "ready\n" {
		t.Fatalf("child said %q", line)
	}
}

func after(t *testing.T, dir string, leader int) (*lab.Trace, []raft.Durable) {
	t.Helper()
	c, err := OpenCluster(dir, 3)
	must(t, err)
	defer c.Close()
	r, _ := lab.Scenario("no-fault")
	r.Actions[0].Node = leader
	tr, err := lab.RunWith(r, lab.Safe{}, lab.Options{Boot: c.Boot, Save: c.Save})
	must(t, err)
	if len(tr.Violations) > 0 || !tr.Converged {
		t.Fatalf("%+v converged %v", tr.Violations, tr.Converged)
	}
	return tr, c.Boot
}

func answer(tr *lab.Trace, action string) history.Operation {
	for _, o := range history.Audit(&tr.History).Operations {
		if o.Request == action {
			return o
		}
	}
	return history.Operation{}
}

func TestKilledProcessKeepsReceiptsAndDropsUncommitted(t *testing.T) {
	// Killed after Kabir's receipt was committed and shown.
	dir := t.TempDir()
	killChild(t, dir, 760)
	tr, _ := after(t, dir, 3)
	k, a := answer(tr, "req-kabir"), answer(tr, "req-asha")
	if k.Result != "confirmed" || k.Receipt != raft.Receipt(raft.Command{Kind: "reserve", Resource: lab.Seat, Buyer: "kabir", Request: "req-kabir"}) || a.Result != "occupied" {
		t.Fatalf("kabir %+v asha %+v", k, a)
	}

	// Killed while Asha's claim sat only on A's disk.
	dir = t.TempDir()
	killChild(t, dir, 600)
	c, err := OpenCluster(dir, 3)
	must(t, err)
	onA := c.Boot[0].Log
	if n := len(onA); n == 0 || onA[n-1].Cmd.Buyer != "asha" {
		t.Fatalf("A's disk holds %+v", onA)
	}
	for _, d := range c.Boot[1:] {
		for _, e := range d.Log {
			if e.Cmd.Buyer == "asha" {
				t.Fatal("the claim reached a second disk")
			}
		}
	}
	if s := raft.New(1, 3, 1, c.Boot[0]); s.Applied != 0 || len(s.Machine.Seats) != 0 {
		t.Fatal("recovery applied an uncommitted entry")
	}
	c.Close()

	// Everything written after the restart is on disk too.
	tr, _ = after(t, dir, 2)
	c, err = OpenCluster(dir, 3)
	must(t, err)
	defer c.Close()
	if !reflect.DeepEqual(c.Boot[0].Log, c.Boot[1].Log) || answer(tr, "req-kabir").Result == "unresolved" {
		t.Fatal("disks disagree after a clean run")
	}
}

// After a failed write the file may hold anything, so nothing later is acknowledged.
func TestNoSaveSucceedsAfterOneFailed(t *testing.T) {
	l, _, _ := open(t, t.TempDir())
	must(t, l.Save(writes[0]))
	good := l.f
	closed, err := os.CreateTemp(t.TempDir(), "")
	must(t, err)
	closed.Close()
	l.f = closed
	if l.Save(writes[1]) == nil {
		t.Fatal("a failed write was reported as saved")
	}
	l.f = good
	if l.Save(writes[1]) == nil {
		t.Fatal("saved again on a log whose last write failed")
	}
}

// A file can grow before its data arrives. What is missing then reads as zeros,
// and that write was never acknowledged.
func TestZeroFilledLastWriteIsTorn(t *testing.T) {
	dir := t.TempDir()
	want := fill(t, dir, 1)
	path := filepath.Join(dir, walName)
	whole, err := encode(record{Persist: writes[1]})
	must(t, err)
	before, err := os.ReadFile(path)
	must(t, err)
	for cut := 0; cut < len(whole); cut++ {
		b := append(append([]byte(nil), before...), whole[:cut]...)
		must(t, os.WriteFile(path, append(b, make([]byte, len(whole)-cut)...), 0o600))
		l, got, _, err := Open(dir)
		if err != nil {
			t.Fatalf("%d of %d bytes arrived: %v", cut, len(whole), err)
		}
		l.Close()
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%d of %d bytes arrived: %+v", cut, len(whole), got)
		}
	}
}
