package bench

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"ackfork/lab"
	"ackfork/teaching"
)

// LoadCorpus reads frozen cases and refuses any file the manifest does not
// describe exactly. It returns the manifest's own hash.
func LoadCorpus(dir string) ([]Failure, string, error) {
	b, err := os.ReadFile(filepath.Join(dir, "MANIFEST.json"))
	if err != nil {
		return nil, "", err
	}
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	sum := sha256.Sum256(b)
	var m struct {
		Set   string                          `json:"set"` // the first corpus has none
		Files []struct{ Name, SHA256 string } `json:"files"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, "", err
	}
	found, err := filepath.Glob(filepath.Join(dir, "[0-9]*.json"))
	if err != nil || len(found) != len(m.Files) || len(found) == 0 {
		return nil, "", fmt.Errorf("the manifest lists %d cases, %d are here", len(m.Files), len(found))
	}
	if m.Set == "" {
		m.Set = "held-out"
	}
	var out []Failure
	for _, f := range m.Files {
		if strings.ContainsFunc(f.Name, func(r rune) bool { return !unicode.IsDigit(r) && !strings.ContainsRune(".json", r) }) {
			return nil, "", fmt.Errorf("case name %q", f.Name)
		}
		b, err := os.ReadFile(filepath.Join(dir, f.Name))
		if err != nil {
			return nil, "", err
		}
		b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")) // a checkout on Windows may add these
		if s := sha256.Sum256(b); hex.EncodeToString(s[:]) != f.SHA256 {
			return nil, "", fmt.Errorf("%s changed after the corpus was frozen", f.Name)
		}
		var c struct {
			Baseline string          `json:"baseline"`
			Family   string          `json:"family"`
			Recipe   json.RawMessage `json:"recipe"`
		}
		if err := json.Unmarshal(b, &c); err != nil {
			return nil, "", err
		}
		r, err := lab.DecodeRecipe(c.Recipe)
		if err != nil || teaching.All[c.Baseline] == nil {
			return nil, "", fmt.Errorf("%s: %v, baseline %q", f.Name, err, c.Baseline)
		}
		out = append(out, Failure{m.Set, c.Family, c.Baseline, r})
	}
	return out, hex.EncodeToString(sum[:]), nil
}
