import type { Case } from './types.ts'

/** local: the Go server. browser: the same engine compiled to WebAssembly. report: a read-only page. */
export type Mode = 'local' | 'browser' | 'report'

export const mode = (document.querySelector<HTMLMetaElement>('meta[name="ackfork-engine"]')?.content ?? 'browser') as Mode

let worker: Worker | undefined
let next = 0
const waiting = new Map<number, (text: string) => void>()

const stopped = 'Stopped. What is on screen is from before.'
let leave: AbortController | undefined

/** Ends the request under way. The server stops working on it, and a browser engine starts afresh. */
export function stop() {
  leave?.abort()
  worker?.terminate()
  worker = undefined
  for (const done of waiting.values()) done(JSON.stringify({ error: stopped }))
  waiting.clear()
}

function inBrowser(path: string, body: string): Promise<string> {
  worker ??= new Worker('engine-worker.js')
  worker.onmessage = ({ data }: MessageEvent<{ id: number; text: string }>) => {
    waiting.get(data.id)?.(data.text)
    waiting.delete(data.id)
  }
  worker.onerror = () => {
    for (const done of waiting.values()) done('{"error":"The browser engine did not load. Serve this folder over HTTP and reload."}')
    waiting.clear()
  }
  const id = ++next
  return new Promise((done) => {
    waiting.set(id, done)
    worker!.postMessage({ id, path, body })
  })
}

/** Sends one request to the engine. Rejects with a sentence that can be shown as is. */
export async function call<T>(path: string, body: unknown): Promise<T> {
  if (mode === 'report') throw new Error('This page is a read-only report. Open the workbench to run anything.')
  const text = typeof body === 'string' ? body : JSON.stringify(body)
  let reply: string
  if (mode === 'local') {
    const { signal } = (leave = new AbortController())
    const res = await fetch(`/api/${path}`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: text, signal }).then((r) => r.text()).catch(() => {
      throw new Error(signal.aborted ? stopped : 'The local engine stopped answering. Start it again with: go run ./cmd/ackfork serve')
    })
    reply = res
  } else reply = await inBrowser(path, text)
  const value = JSON.parse(reply)
  if (value && typeof value === 'object' && 'error' in value && Object.keys(value).length === 1) throw new Error(value.error)
  return value as T
}

/** The recorded example, or the case inside a report page. Needs no engine. */
export async function recorded(): Promise<Case> {
  if (mode === 'report') return JSON.parse(document.getElementById('ackfork-case')!.textContent!)
  const res = await fetch('examples/last-seat.case.json')
  if (!res.ok) throw new Error('The recorded example is missing from this build.')
  return res.json()
}

export function download(name: string, content: string, type = 'application/json') {
  const a = document.createElement('a')
  a.href = URL.createObjectURL(new Blob([content], { type }))
  a.download = name
  a.click()
  setTimeout(() => URL.revokeObjectURL(a.href), 1000)
}

/** Writes a case into the one-file report page, the same way the CLI does. */
export async function reportPage(c: Case): Promise<string> {
  const res = await fetch('report.html')
  if (!res.ok) throw new Error('The report page is missing from this build.')
  const data = JSON.stringify(c).replace(/[<>&\u2028\u2029]/g, (x) => '\\u' + x.charCodeAt(0).toString(16).padStart(4, '0'))
  return (await res.text()).replace('__ACKFORK_CASE__', () => data)
}
