package lab_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"ackfork/lab"
	"ackfork/teaching"
)

// The digests in testdata were written by version 1 before the scheduler was cut
// into resumable units. Every old recipe must still give the same run.
func TestVersionOneRunsAreUnchanged(t *testing.T) {
	b, err := os.ReadFile("testdata/v1-digests.json")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	if err := json.Unmarshal(b, &want); err != nil {
		t.Fatal(err)
	}
	if len(want) != 65 {
		t.Fatalf("%d entries, version 1 wrote 65", len(want))
	}
	var wg sync.WaitGroup
	for name, digest := range want {
		wg.Add(1)
		go func() {
			defer wg.Done()
			policy, rest, _ := strings.Cut(name, " ")
			who := teaching.All[policy]
			if id, ok := strings.CutPrefix(rest, "scenario "); ok {
				r, _ := lab.Scenario(id)
				if tr, err := lab.Run(r, who); err != nil || tr.Digest != digest {
					t.Errorf("%s changed: %v", name, err)
				}
				return
			}
			h := sha256.New()
			for seed := int64(1); seed <= 150; seed++ {
				tr, err := lab.Run(lab.Generate(rest, seed), who)
				if err != nil {
					t.Error(err)
					return
				}
				fmt.Fprintln(h, tr.Digest)
			}
			if got := fmt.Sprintf("%x", h.Sum(nil)); got != digest {
				t.Errorf("%s: some of 150 runs changed", name)
			}
		}()
	}
	wg.Wait()
}
