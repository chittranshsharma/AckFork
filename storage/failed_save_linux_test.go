//go:build linux

package storage

import (
	"os"
	"os/signal"
	"syscall"
	"testing"

	"ackfork/raft"
)

// limited makes the kernel cut the next write short, like a full disk.
func limited(t *testing.T, bytes int, f func()) {
	t.Helper()
	signal.Ignore(syscall.SIGXFSZ)
	var old syscall.Rlimit
	must(t, syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old))
	must(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: uint64(bytes), Max: old.Max}))
	defer func() { must(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old)) }()
	f()
}

// After a short write the log must not acknowledge writes it cannot read back.
func TestSaveAfterShortWrite(t *testing.T) {
	bad, lost := 0, 0
	for cut := 1; cut < 100; cut++ {
		dir := t.TempDir()
		want := fill(t, dir, 1)
		l, _, _ := open(t, dir)
		var err error
		limited(t, size(t, dir)+cut, func() { err = l.Save(writes[1]) })
		if err == nil {
			t.Fatal("short write reported as saved")
		}
		vote := raft.Persist{Term: 2, Vote: 3} // space is back, the host votes
		if l.Save(vote) == nil {
			want = want.With(vote)
		}
		l.Close()
		_, got, _, err := Open(dir)
		if err != nil {
			if bad++; bad == 1 {
				t.Errorf("cut %d: Save acknowledged vote %+v, then Open: %v", cut, vote, err)
			}
			continue
		}
		if got.Term != want.Term || got.Vote != want.Vote {
			if lost++; lost == 1 {
				t.Errorf("cut %d: acknowledged term %d vote %d, reopened without error as term %d vote %d", cut, want.Term, want.Vote, got.Term, got.Vote)
			}
		}
	}
	t.Logf("of 99 cuts, %d refuse to open and %d silently lose the vote", bad, lost)
}

// The bytes arrived but the flush failed. Run under
// strace -f -e trace=fsync -e inject=fsync:error=EIO:when=N to fail the flush for real.
func TestSaveAfterFailedSync(t *testing.T) {
	if os.Getenv("FSYNC_FAULT") == "" {
		t.Skip()
	}
	dir := t.TempDir()
	want := raft.Durable{}
	l, _, _ := open(t, dir)
	for i := 0; i < 2; i++ { // the host retries the same write
		err := l.Save(writes[1])
		t.Logf("save %d: %v", i+1, err)
		if err == nil {
			want = want.With(writes[1])
		}
	}
	l.Close()
	_, got, _, err := Open(dir)
	must(t, err)
	if len(got.Log) > 2 {
		t.Fatalf("recovered %d entries, acknowledged %d: %+v", len(got.Log), len(want.Log), got.Log)
	}
}
