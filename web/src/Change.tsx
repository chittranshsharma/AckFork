import { useState } from 'react'
import { Icon } from './icons.tsx'
import { actionText } from './text.ts'
import { nodeName } from './trace.ts'
import type { Action, Run } from './types.ts'

interface Draft { key: string; actions: Action[] }

/** Edit what happens after the cursor, then run it as a new branch. */
export function Change({ run, at, busy, onFork }: { run: Run; at: number; busy: boolean; onFork: (at: number, actions: Action[]) => void }) {
  const { recipe } = run.trace
  const key = `${run.trace.digest}@${at}`
  const later = () => recipe.actions.filter((a) => a.at > at).toSorted((a, b) => a.at - b.at)
  const [draft, setDraft] = useState<Draft>({ key, actions: later() })
  const [node, setNode] = useState(1)
  // Moving the cursor or the run starts a fresh draft. The past can never be edited.
  const actions = draft.key === key ? draft.actions : later()
  const set = (next: Action[]) => setDraft({ key, actions: next.toSorted((a, b) => a.at - b.at) })
  const names = new Set(recipe.actions.map((a) => a.id).concat(actions.map((a) => a.id)))
  const add = (a: Omit<Action, 'id' | 'at'>) => {
    let n = 1
    while (names.has(`${a.kind}-${n}`)) n++
    set([...actions, { ...a, id: `${a.kind}-${n}`, at: at + 1 }])
  }
  const all = Array.from({ length: recipe.nodes }, (_, i) => i + 1)
  const n = nodeName(node)
  const changed = JSON.stringify(actions) !== JSON.stringify(later())
  return (
    <div className="change">
      <h2>After Tick {at}</h2>
      <p className="quiet">Everything up to here stays as it was. Your edits run as a new branch.</p>
      {actions.length > 0 ? (
        <ul className="inputs">
          {actions.map((a) => (
            <li key={a.id}>
              <label><span className="sr">Tick for {actionText(a)}</span>
                <input type="number" inputMode="numeric" min={at + 1} max={recipe.horizon} value={a.at} onChange={(e) => set(actions.map((x) => (x.id === a.id ? { ...x, at: Math.min(recipe.horizon, Math.max(at + 1, Number(e.target.value) || at + 1)) } : x)))} />
              </label>
              <span>{actionText(a)}</span>
              <button className="icon-button" aria-label={`Remove: ${actionText(a)}`} onClick={() => set(actions.filter((x) => x.id !== a.id))}><Icon name="cross" size={13} /></button>
            </li>
          ))}
        </ul>
      ) : <p className="hint">No inputs are left after this tick.</p>}
      <fieldset>
        <legend>Add at {at + 1}</legend>
        <div className="segmented" role="radiogroup" aria-label="Node">
          {all.map((i) => <button key={i} role="radio" aria-checked={node === i} onClick={() => setNode(i)}>{nodeName(i)}</button>)}
        </div>
        <div className="row wrap">
          <button className="button small" onClick={() => add({ kind: 'partition', groups: [[node], all.filter((x) => x !== node)] })}>Isolate {n}</button>
          <button className="button small" onClick={() => add({ kind: 'heal' })}>Heal</button>
          <button className="button small" onClick={() => add({ kind: 'crash', node })}>Stop {n}</button>
          <button className="button small" onClick={() => add({ kind: 'restart', node })}>Restart {n}</button>
          <button className="button small" onClick={() => add({ kind: 'campaign', node })}>Elect {n}</button>
          <button className="button small" onClick={() => add({ kind: 'drop-replies', node, duration: 200 })}>Lose Answers</button>
          <button className="button small" onClick={() => add({ kind: 'degrade', duration: 300, extra: 60, loss: 50 })}>Slow Network</button>
        </div>
      </fieldset>
      <div className="row">
        <button className="button prominent" disabled={busy} onClick={() => onFork(at, actions)}>{busy ? 'Running…' : 'Run Branch'}</button>
        {changed && <button className="button" onClick={() => setDraft({ key, actions: later() })}>Reset</button>}
      </div>
    </div>
  )
}
