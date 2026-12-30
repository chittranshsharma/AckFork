//go:build js && wasm

// Command wasm exposes the same engine to the static viewer. It has no builds,
// no files and no network.
package main

import (
	"context"
	"encoding/json"
	"syscall/js"

	"ackfork/api"
)

func main() {
	g := &api.Engine{}
	js.Global().Set("ackforkHandle", js.FuncOf(func(_ js.Value, a []js.Value) any {
		v, err := g.Handle(context.Background(), a[0].String(), []byte(a[1].String()))
		if err != nil {
			b, _ := json.Marshal(map[string]string{"error": err.Error()})
			return string(b)
		}
		b, err := json.Marshal(v)
		if err != nil {
			panic(err)
		}
		return string(b)
	}))
	select {}
}
