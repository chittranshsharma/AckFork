// Command travel measures what it costs to branch a run at an exact event, warm
// from a checkpoint and cold from the recipe alone. It writes one JSON line per
// branch and prints the summary, which -from recomputes from the file.
//
//	go run ./scripts/travel -out docs/evidence/v2/travel.jsonl
//	go run ./scripts/travel -from docs/evidence/v2/travel.jsonl
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"runtime"
	"slices"
	"time"

	"ackfork/lab"
)

type row struct {
	Run        string `json:"run"`
	Events     int    `json:"events"`
	Units      int    `json:"units"`
	Seq        int    `json:"seq"`
	WarmUnits  int    `json:"warmUnits"` // from the checkpoint to the end of the branch
	ColdUnits  int    `json:"coldUnits"` // the branch alone, from tick zero
	WarmMicros int64  `json:"warmMicros"`
	ColdMicros int64  `json:"coldMicros"`
	Points     int    `json:"checkpoints"`
	HeapBytes  uint64 `json:"timelineHeapBytes"` // the trace and all its checkpoints
	Same       bool   `json:"same"`              // both ways gave the same digest
}

func main() {
	out := flag.String("out", "", "write one JSON line per branch here")
	from := flag.String("from", "", "summarize this file and measure nothing")
	seeds := flag.Int("seeds", 20, "generated runs per profile")
	flag.Parse()
	var rows []row
	if *from != "" {
		f, err := os.Open(*from)
		check(err)
		defer f.Close()
		for sc := bufio.NewScanner(f); sc.Scan(); {
			var r row
			check(json.Unmarshal(sc.Bytes(), &r))
			rows = append(rows, r)
		}
	} else {
		rows = measure(*seeds)
	}
	if *out != "" {
		f, err := os.Create(*out)
		check(err)
		e := json.NewEncoder(f)
		for _, r := range rows {
			check(e.Encode(r))
		}
		check(f.Close())
	}
	summarize(rows)
}

func measure(seeds int) (rows []row) {
	bg := context.Background()
	for _, profile := range lab.Profiles {
		for seed := 1; seed <= seeds; seed++ {
			r := lab.Generate(profile, int64(seed))
			before := heap()
			l, err := lab.NewTimeline(bg, r, lab.Safe{}, lab.StorePoints)
			check(err)
			size := heap() - before
			n := len(l.Trace.Events)
			for _, part := range []int{10, 50, 90} { // percent of the way through
				p := at(l, n*part/100)
				d0 := lab.Dispatched()
				t0 := time.Now()
				warm, _, err := l.Branch(bg, p.Cursor, lab.Change{})
				check(err)
				t1, d1 := time.Now(), lab.Dispatched()
				cold, err := lab.Run(warm.Recipe, lab.Safe{})
				check(err)
				t2, d2 := time.Now(), lab.Dispatched()
				rows = append(rows, row{fmt.Sprintf("%s-%d", profile, seed), n, l.Units(), p.Cursor.Seq, int(d1 - d0), int(d2 - d1), t1.Sub(t0).Microseconds(), t2.Sub(t1).Microseconds(), l.Checkpoints(), size, warm.Digest == cold.Digest})
			}
			runtime.KeepAlive(l)
		}
	}
	return rows
}

// at returns the first point from seq on that can be entered.
func at(l *lab.Timeline, seq int) lab.Position {
	for ; ; seq++ {
		p, err := l.Locate(l.Cursor(max(1, seq), "after"))
		check(err)
		if p.Exact {
			return p
		}
	}
}

func heap() uint64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

func summarize(rows []row) {
	if len(rows) == 0 {
		check(fmt.Errorf("no rows"))
	}
	pick := func(f func(row) float64) (p50, p95 float64) {
		v := make([]float64, len(rows))
		for i, r := range rows {
			v[i] = f(r)
		}
		slices.Sort(v)
		return v[len(v)/2], v[len(v)*95/100]
	}
	same := 0
	for _, r := range rows {
		if r.Same {
			same++
		}
	}
	fmt.Printf("%d branches, %d gave the same digest both ways\n", len(rows), same)
	fmt.Printf("%-34s %10s %10s\n", "", "p50", "p95")
	line := func(name string, f func(row) float64) {
		a, b := pick(f)
		fmt.Printf("%-34s %10.2f %10.2f\n", name, a, b)
	}
	line("events in the parent", func(r row) float64 { return float64(r.Events) })
	line("warm branch, ms", func(r row) float64 { return float64(r.WarmMicros) / 1000 })
	line("cold branch, ms", func(r row) float64 { return float64(r.ColdMicros) / 1000 })
	line("warm branch, units of work", func(r row) float64 { return float64(r.WarmUnits) })
	line("cold branch, units of work", func(r row) float64 { return float64(r.ColdUnits) })
	line("trace and checkpoints, KB of heap", func(r row) float64 { return float64(r.HeapBytes) / 1024 })
	if same != len(rows) {
		os.Exit(1)
	}
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "travel:", err)
		os.Exit(2)
	}
}
