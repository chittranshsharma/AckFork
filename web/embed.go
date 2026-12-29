// Package web carries the built viewer.
package web

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// Site is the static viewer. Report is the self-contained page that a case is
// written into.
func Site() fs.FS {
	f, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	return f
}

func Report() ([]byte, error) { return dist.ReadFile("dist/report.html") }

const slot = `id="ackfork-case">__ACKFORK_CASE__<`

// Fill writes a case into the report page as inert data. Re-encoding escapes
// <, > and &, so no text in the case can end the script element that holds it.
func Fill(caseJSON []byte) ([]byte, error) {
	page, err := Report()
	if err != nil {
		return nil, err
	}
	var v any
	if err := json.Unmarshal(caseJSON, &v); err != nil {
		return nil, err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if bytes.Count(page, []byte(slot)) != 1 {
		return nil, errors.New("report page has no slot for the case, rebuild the web app")
	}
	return bytes.Replace(page, []byte(slot), append(append([]byte(`id="ackfork-case">`), b...), '<'), 1), nil
}
