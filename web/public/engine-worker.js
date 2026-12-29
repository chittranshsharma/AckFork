// Runs the Go engine off the main thread. One request at a time, in order.
importScripts('wasm_exec.js')
const go = new Go()
const ready = fetch('ackfork.wasm')
  .then((r) => (r.ok ? r.arrayBuffer() : Promise.reject(new Error('ackfork.wasm: HTTP ' + r.status))))
  .then((b) => WebAssembly.instantiate(b, go.importObject))
  .then((m) => void go.run(m.instance))
onmessage = async ({ data: { id, path, body } }) => {
  try {
    await ready
    postMessage({ id, text: self.ackforkHandle(path, body) })
  } catch (e) {
    postMessage({ id, text: JSON.stringify({ error: 'The browser engine did not start: ' + e.message }) })
  }
}
