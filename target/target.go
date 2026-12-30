// Package target is the narrow protocol between the reviewer and a separately
// built service binary. A build is asked for two things only:
//
//	<binary> describe        prints an Info
//	<binary> run < recipe    prints a trace
package target

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"runtime/debug"

	"ackfork/lab"
)

const Protocol = "ackfork.build/v1"

// Info is what a build says about itself.
type Info struct {
	Protocol string   `json:"protocol"`
	Recipe   string   `json:"recipe"`
	Recipes  []string `json:"recipes,omitempty"` // every recipe schema it runs. Older builds leave it out.
	Trace    string   `json:"trace"`
	Engine   string   `json:"engine"`
	Label    string   `json:"label"`
	Teaching bool     `json:"teaching"`
	Go       string   `json:"go"`
	Revision string   `json:"revision,omitempty"`
}

// Main runs the protocol for one responder and exits.
func Main(who lab.Responder, label string, teaching bool) {
	if err := serve(who, label, teaching); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func serve(who lab.Responder, label string, teaching bool) error {
	if len(os.Args) != 2 {
		return fmt.Errorf("usage: describe | run")
	}
	switch os.Args[1] {
	case "describe":
		i := Info{Protocol: Protocol, Recipe: lab.RecipeSchema, Recipes: []string{lab.RecipeSchema, lab.RecipeSchema2}, Trace: lab.TraceSchema, Engine: lab.Engine, Label: label, Teaching: teaching}
		if b, ok := debug.ReadBuildInfo(); ok {
			i.Go = b.GoVersion
			for _, s := range b.Settings {
				if s.Key == "vcs.revision" {
					i.Revision = s.Value
				}
			}
		}
		return json.NewEncoder(os.Stdout).Encode(i)
	case "run":
		b, err := io.ReadAll(io.LimitReader(os.Stdin, lab.MaxRecipe+1))
		if err != nil {
			return err
		}
		r, err := lab.DecodeRecipe(b)
		if err != nil {
			return err
		}
		t, err := lab.Run(r, who)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(t)
	}
	return fmt.Errorf("unknown command")
}
