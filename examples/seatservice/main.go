// Command seatservice is a tiny HTTP booking service with nothing in common
// with the AckFork lab. It shows how to record and audit a service of your own.
//
//	go run ./examples/seatservice > ok.jsonl
//	go run ./examples/seatservice -bug > bug.jsonl
//	go run ./cmd/ackfork audit bug.jsonl
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync"

	"ackfork/capture"
)

// store keeps one seat. With split set, the check and the write are two steps,
// which is the classic lost-update bug.
type store struct {
	mu    sync.Mutex
	owner string
	split func() // called between check and write
}

func (s *store) reserve(buyer string) (string, bool) {
	s.mu.Lock()
	free := s.owner == ""
	if s.split != nil {
		s.mu.Unlock()
		s.split()
		s.mu.Lock()
	}
	defer s.mu.Unlock()
	if !free {
		return s.owner, s.owner == buyer
	}
	s.owner = buyer
	return buyer, true
}

type reply struct{ Result, Owner, Receipt string }

func (s *store) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var out reply
	if r.URL.Path == "/read" {
		s.mu.Lock()
		out = reply{Result: "free"}
		if s.owner != "" {
			out = reply{Result: "owned", Owner: s.owner}
		}
		s.mu.Unlock()
	} else {
		owner, ok := s.reserve(r.URL.Query().Get("buyer"))
		out = reply{Result: "occupied", Owner: owner}
		if ok {
			out = reply{"confirmed", owner, "ticket-" + owner}
		}
	}
	_ = json.NewEncoder(w).Encode(out)
}

func run(bug bool) *capture.Recorder {
	s := &store{}
	if bug {
		var both sync.WaitGroup // hold each request between check and write until both have checked
		both.Add(2)
		s.split = func() { both.Done(); both.Wait() }
	}
	srv := httptest.NewServer(s)
	defer srv.Close()
	rec := capture.NewRecorder("seatservice", "show-01/A17", "examples/seatservice")

	send := func(c *capture.Call, path string) {
		var out reply
		res, err := http.Get(srv.URL + path)
		if err == nil {
			err = json.NewDecoder(res.Body).Decode(&out)
			res.Body.Close()
		}
		if err != nil {
			c.Observe("timeout", "", "") // the outcome is unknown, not a refusal
			return
		}
		c.Observe(out.Result, out.Owner, out.Receipt)
	}
	var wg sync.WaitGroup
	for _, buyer := range []string{"asha", "kabir"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			send(rec.Reserve(buyer, buyer, "req-"+buyer), "/reserve?buyer="+url.QueryEscape(buyer))
		}()
	}
	wg.Wait()
	send(rec.Read("mira", "read-final"), "/read")
	return rec
}

func main() {
	bug := flag.Bool("bug", false, "split the check from the write")
	flag.Parse()
	if err := run(*bug).Write(os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
