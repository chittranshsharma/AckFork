// Package storage keeps one node's durable state in real files: a framed
// append log and a separately published snapshot.
package storage

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"

	"ackfork/raft"
)

const (
	walName   = "wal.log"
	snapName  = "snapshot"
	header    = 12 // length, checksum of the length, checksum of the payload
	maxRecord = 1 << 20
)

// ErrCorrupt means stored bytes changed after they were written. Recovery stops
// instead of guessing.
var ErrCorrupt = errors.New("storage: corrupt")

var table = crc32.MakeTable(crc32.Castagnoli)

// Recovery describes what opening a log had to discard.
type Recovery struct {
	Records   int
	TornBytes int // an unfinished final write, never acknowledged
}

// record is one frame. The first frame of a file carries the log position it
// starts from.
type record struct {
	Base *base `json:"base,omitempty"`
	raft.Persist
}

type base struct {
	Index int `json:"index"`
	Term  int `json:"term"`
}

type Log struct {
	dir string
	f   *os.File
	d   raft.Durable
	err error // the first failed Save. The file no longer matches d after it.
}

// Open recovers a node directory, creating it if needed.
func Open(dir string) (*Log, raft.Durable, Recovery, error) {
	var d raft.Durable
	var rec Recovery
	fail := func(err error) (*Log, raft.Durable, Recovery, error) { return nil, raft.Durable{}, rec, err }
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fail(err)
	}
	var snap *raft.Snapshot
	if b, err := os.ReadFile(filepath.Join(dir, snapName)); err == nil {
		payload, rest, torn, err := frame(b)
		if err != nil || torn || len(rest) > 0 {
			return fail(fmt.Errorf("%w: snapshot", ErrCorrupt))
		}
		snap = &raft.Snapshot{}
		if err := json.Unmarshal(payload, snap); err != nil {
			return fail(fmt.Errorf("%w: snapshot: %v", ErrCorrupt, err))
		}
	} else if !os.IsNotExist(err) {
		return fail(err)
	}

	path := filepath.Join(dir, walName)
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return fail(err)
	}
	good := 0
	for rest := b; len(rest) > 0; {
		payload, next, torn, err := frame(rest)
		if torn {
			rec.TornBytes = len(rest)
			break
		}
		if err != nil {
			return fail(fmt.Errorf("%w: log record %d", ErrCorrupt, rec.Records+1))
		}
		var r record
		if err := json.Unmarshal(payload, &r); err != nil {
			return fail(fmt.Errorf("%w: log record %d: %v", ErrCorrupt, rec.Records+1, err))
		}
		if r.Base != nil {
			d.Snap = raft.Snapshot{Index: r.Base.Index, Term: r.Base.Term}
		}
		d = d.With(r.Persist)
		rec.Records++
		good += len(rest) - len(next)
		rest = next
	}
	if d, err = join(d, snap); err != nil {
		return fail(err)
	}

	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fail(err)
	}
	syncDir(dir) // the names wal.log and dir itself must survive too
	syncDir(filepath.Dir(dir))
	l := &Log{dir: dir, f: f, d: d}
	if rec.TornBytes > 0 {
		err = errors.Join(f.Truncate(int64(good)), f.Sync())
	}
	if _, e := f.Seek(int64(good), 0); err != nil || e != nil {
		f.Close()
		return fail(errors.Join(err, e))
	}
	return l, d, rec, nil
}

// join lays the published snapshot over the log. The snapshot may be newer than
// the log's start if the process died between publishing it and rewriting the log.
func join(d raft.Durable, snap *raft.Snapshot) (raft.Durable, error) {
	if snap == nil {
		if d.Snap.Index > 0 {
			return d, fmt.Errorf("%w: the log starts after entry %d but the snapshot is missing", ErrCorrupt, d.Snap.Index)
		}
		return d, nil
	}
	if snap.Index < d.Snap.Index {
		return d, fmt.Errorf("%w: snapshot is older than the log", ErrCorrupt)
	}
	var rest []raft.Entry
	if skip := snap.Index - d.Snap.Index; skip == 0 {
		rest = d.Log
	} else if skip <= len(d.Log) && d.Log[skip-1].Term == snap.Term && skip < len(d.Log) {
		rest = d.Log[skip:]
	}
	d.Snap, d.Log = *snap, rest
	if d.Term < snap.Term {
		d.Term, d.Vote = snap.Term, 0
	}
	return d, nil
}

// Save makes one write durable before it returns.
func (l *Log) Save(p raft.Persist) error {
	if l.err == nil {
		l.err = l.save(p)
	}
	return l.err
}

func (l *Log) save(p raft.Persist) error {
	next := l.d.With(p)
	if p.Snap == nil {
		b, err := encode(record{Persist: p})
		if err != nil {
			return err
		}
		if _, err := l.f.Write(b); err != nil {
			return err
		}
		if err := l.f.Sync(); err != nil {
			return err
		}
		l.d = next
		return nil
	}
	snap, err := encode(next.Snap)
	if err != nil {
		return err
	}
	fresh, err := encode(record{Base: &base{next.Snap.Index, next.Snap.Term}, Persist: raft.Persist{Term: next.Term, Vote: next.Vote, Append: next.Log}})
	if err != nil {
		return err
	}
	// Snapshot first. A log that starts too early is recoverable, one that starts too late is not.
	if err := l.publish(snapName, snap); err != nil {
		return err
	}
	l.f.Close() // an open file cannot be replaced on Windows
	if err := l.publish(walName, fresh); err != nil {
		return err
	}
	if l.f, err = os.OpenFile(filepath.Join(l.dir, walName), os.O_RDWR|os.O_APPEND, 0o600); err != nil {
		return err
	}
	l.d = next
	return nil
}

func (l *Log) Close() error { return l.f.Close() }

func (l *Log) publish(name string, b []byte) error {
	path := filepath.Join(l.dir, name)
	f, err := os.OpenFile(path+".tmp", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		return err
	}
	syncDir(l.dir)
	return nil
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil { // Windows cannot sync a directory
		_ = d.Sync()
		d.Close()
	}
}

func encode(v any) ([]byte, error) {
	payload, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if len(payload) > maxRecord {
		return nil, fmt.Errorf("storage: record of %d bytes is over the limit", len(payload))
	}
	b := make([]byte, header, header+len(payload))
	binary.LittleEndian.PutUint32(b[0:], uint32(len(payload)))
	binary.LittleEndian.PutUint32(b[4:], crc32.Checksum(b[0:4], table))
	binary.LittleEndian.PutUint32(b[8:], crc32.Checksum(payload, table))
	return append(b, payload...), nil
}

// frame splits the first record off b. A record that simply stops at the end of
// the file is torn. A complete one that fails its checksum is corrupt.
func frame(b []byte) (payload, rest []byte, torn bool, err error) {
	end := len(bytes.TrimRight(b, "\x00")) // a whole record ends in '}', so zeros at the end were never written
	if end < header {
		return nil, nil, true, nil
	}
	n := binary.LittleEndian.Uint32(b[0:])
	if crc32.Checksum(b[0:4], table) != binary.LittleEndian.Uint32(b[4:]) || n > maxRecord {
		return nil, nil, false, ErrCorrupt
	}
	if end < header+int(n) {
		return nil, nil, true, nil
	}
	payload = b[header : header+int(n)]
	if crc32.Checksum(payload, table) != binary.LittleEndian.Uint32(b[8:]) {
		return nil, nil, false, ErrCorrupt
	}
	return payload, b[header+int(n):], false, nil
}

// Cluster opens one directory per node, for a lab run on real files.
type Cluster struct {
	Boot  []raft.Durable
	Found []Recovery
	logs  []*Log
}

func OpenCluster(dir string, nodes int) (*Cluster, error) {
	c := &Cluster{}
	for i := 1; i <= nodes; i++ {
		l, d, rec, err := Open(filepath.Join(dir, "node-"+string(rune('a'+i-1))))
		if err != nil {
			c.Close()
			return nil, err
		}
		c.logs, c.Boot, c.Found = append(c.logs, l), append(c.Boot, d), append(c.Found, rec)
	}
	return c, nil
}

func (c *Cluster) Save(node int, p raft.Persist) error { return c.logs[node-1].Save(p) }

func (c *Cluster) Close() {
	for _, l := range c.logs {
		l.Close()
	}
}
