package review

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"ackfork/lab"
)

func packed(t *testing.T, name string) []byte {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// These files were written by the version 1 program, commit c86a2d7. They keep
// their verdicts, also where version 2 has a new rule.
func TestVersion1Cases(t *testing.T) {
	for name, want := range map[string][2]string{
		"early-safe":   {Fixed, Fixed},
		"early-silent": {Stalled, Stalled},
		"silent-safe":  {BothLegal, ""},
	} {
		b := packed(t, name+".v1.json.gz")
		v := VerifyCase(b, true)
		if v.Status != "verified" || v.Decision != want[0] || v.Reduced != want[1] {
			t.Errorf("%s: %s %s %s %v", name, v.Status, v.Decision, v.Reduced, v.Discrepancies)
		}
		for _, schema := range []string{"ackfork.case/v3", "ackfork.case/v20", ""} {
			if v := VerifyCase(bytes.Replace(b, []byte(CaseSchema1), []byte(schema), 1), false); v.Status != "unsupported" {
				t.Errorf("%s as %q: %s", name, schema, v.Status)
			}
		}
	}
	v := Compare(recipe(t, "last-seat"), policy("silent"), policy("safe"))
	if v.Decision != Fixed || v.Baseline.Failure().Rule != Stranded {
		t.Errorf("version 2 sees a request left behind and a fix, got %s", v.Decision)
	}
}

// A schedule from the generator where the candidate has another bug. Only the
// shape of the disk failure shows it, and a reduction that watches the baseline
// alone throws that part away.
func TestFullFailsReducedPasses(t *testing.T) {
	r := lab.Generate("disk-failure", 56)
	b, c := policy("early"), policy("lost-write")
	full := Compare(r, b, c)
	if full.Decision != StillFailing {
		t.Fatalf("the full case is %s", full.Decision)
	}
	d := Reduce(r, b, c, BaselineOnly, Limits{Calls: 200})
	small := Compare(d.Reduced, b, c)
	if small.Decision != Fixed {
		t.Fatalf("the reduced case is %s, and this test needs it to look fixed", small.Decision)
	}
	if s := SignOff(full, small); s.OK || !strings.Contains(s.Text, StillFailing) {
		t.Errorf("sign off: %+v", s)
	}
	if _, err := Export("hidden", full, small); err == nil {
		t.Error("exported a test for something that is not fixed")
	}
	if p := Reduce(r, b, c, Paired, Limits{Calls: 200}); p.Error == "" {
		t.Error("paired reduction accepted a pair that does not exist")
	}
	js, err := json.Marshal(NewCase(full, &d, small))
	if err != nil {
		t.Fatal(err)
	}
	v := VerifyCase(js, true)
	if v.Status != "verified" || v.Decision != StillFailing || v.Reduced != Fixed || v.Signoff == nil || v.Signoff.OK {
		t.Errorf("the saved case reads %+v", v)
	}
	// Someone edits the headline of the saved case.
	lie := bytes.Replace(js, []byte(`"signoff":{"ok":false`), []byte(`"signoff":{"ok":true`), 1)
	if bytes.Equal(lie, js) {
		t.Fatal("nothing was changed")
	}
	if v := VerifyCase(lie, false); v.Status != "mismatch" {
		t.Errorf("an edited sign-off is %s", v.Status)
	}
}
