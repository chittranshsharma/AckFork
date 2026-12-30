import { useEffect, useRef, useState, type MouseEvent } from 'react'
import { call } from './engine.ts'
import { Icon } from './icons.tsx'
import { actionText, eventText, pendingText } from './text.ts'
import { nodeName } from './trace.ts'
import type { Action, Cursor, Edit, Point, Run } from './types.ts'

type Side = 'before' | 'after'
interface Draft { key: string; actions: Action[]; edits: Edit[]; now: Action[] }

/** What to run. Without a cursor it is a plain change of later inputs, which any version can replay. */
export interface Plan { at: number; actions: Action[]; cursor?: Cursor; edits: Edit[]; now: Action[] }

interface Props { run: Run; policy: string; seq: number; time: number; still: boolean; busy: boolean; onJump: (seq: number) => void; onRun: (p: Plan) => void }

/** Edit what happens after one exact event, then run it as a new branch. */
export function Change({ run, policy, seq, time, still, busy, onJump, onRun }: Props) {
  const { recipe, events, digest } = run.trace
  const [side, setSide] = useState<Side>('after')
  const [here, setHere] = useState(false)
  const [node, setNode] = useState(1)
  const [found, setFound] = useState<{ key: string; point?: Point; error?: string }>()
  const event = events[seq - 1]!
  const key = `${digest}/${seq}/${side}`

  // Ask the engine what is under way here. A newer cursor makes an older answer useless.
  useEffect(() => {
    if (!still) return
    let current = true
    const id = setTimeout(() => {
      call<Point>('cursor', { recipe, policy, cursor: { parent: digest, seq, side, at: 0, event: '' } }).then(
        (point) => { if (current) setFound({ key, point }) },
        (e: Error) => { if (current) setFound({ key, error: e.message }) },
      )
    }, 120)
    return () => { current = false; clearTimeout(id) }
  }, [key, still]) // eslint-disable-line -- the key covers the rest

  const point = found?.key === key ? found.point : undefined
  const error = found?.key === key ? found.error : undefined
  const p = point?.position
  // The clock can stand in a quiet stretch after the event. New inputs then start from the clock.
  const base = side === 'after' ? Math.max(event.at, Math.min(Math.round(time), (events[seq]?.at ?? recipe.horizon) - 1)) : event.at
  const own = [...(recipe.actions ?? []), ...(recipe.cuts ?? []).flatMap((c) => c.do ?? [])]
  // An input of this very tick may still be ahead of the cursor. The engine knows.
  const ahead = new Set(point?.pending.filter((x) => x.kind === 'input').map((x) => x.id.slice(6)))
  const later = () => (recipe.actions ?? []).filter((a) => a.at > event.at || (a.at === event.at && ahead.has(a.id))).toSorted((a, b) => a.at - b.at)
  const [draft, setDraft] = useState<Draft>({ key, actions: later(), edits: [], now: [] })
  // Moving the cursor or the run starts a fresh draft. The past can never be edited.
  const d: Draft = draft.key === key ? draft : { key, actions: later(), edits: [], now: [] }
  const set = (next: Partial<Draft>) => setDraft({ ...d, ...next })
  const reset = () => setDraft({ key, actions: later(), edits: [], now: [] })

  // The button that was pressed goes away with its row. The keyboard moves on to the next one.
  const heading = useRef<HTMLHeadingElement>(null)
  const remove = (e: MouseEvent<HTMLButtonElement>, next: Partial<Draft>) => {
    const all = [...e.currentTarget.closest('ul')!.querySelectorAll<HTMLElement>('.icon-button')]
    const i = all.indexOf(e.currentTarget)
    ;(all[i + 1] ?? all[i - 1] ?? heading.current)?.focus()
    set(next)
  }

  const names = new Set([...own, ...d.actions, ...d.now].map((a) => a.id))
  const add = (a: Omit<Action, 'id' | 'at'>) => {
    let n = 1
    while (names.has(`${a.kind}-${n}`)) n++
    const x = { ...a, id: `${a.kind}-${n}` }
    if (here && p?.exact) set({ now: [...d.now, { ...x, at: event.at }] })
    else set({ actions: [...d.actions, { ...x, at: base + 1 }].toSorted((x, y) => x.at - y.at) })
  }
  const edit = (item: string, op: string, until?: number) => {
    const rest = d.edits.filter((e) => e.item !== item)
    set({ edits: op === '' ? rest : [...rest, { op, item, ...(op === 'hold' ? { until: Math.min(recipe.horizon, Math.max(event.at + 1, until ?? base + 60)) } : {}) }] })
  }

  const all = Array.from({ length: recipe.nodes }, (_, i) => i + 1)
  const n = nodeName(node)
  const changed = d.edits.length > 0 || d.now.length > 0 || JSON.stringify(d.actions) !== JSON.stringify(later())
  // At the end of a tick, with no work in flight touched, a plain recipe says it all.
  const plain = side === 'after' && (events[seq]?.at ?? Infinity) > event.at && !d.edits.length && !d.now.length && !recipe.cuts
  const start = () => onRun(plain ? { at: base, actions: d.actions, edits: [], now: [] } : { at: event.at, actions: d.actions, cursor: p!.cursor, edits: d.edits, now: d.now })
  const items = (point?.pending ?? []).filter((x) => x.kind !== 'input' && x.allowed.length > 0)
  const quiet = (x: (typeof items)[number]) => x.kind === 'timer' || (x.kind === 'message' && ((x.msg!.type === 'append' && !x.msg!.entries) || x.msg!.type === 'append-reply'))
  const row = (x: (typeof items)[number]) => {
    const e = d.edits.find((y) => y.item === x.id)
    const text = pendingText(x)
    return (
      <li key={x.id}>
        <span>{text} <span className="quiet">due {x.at}</span></span>
        <span className="row">
          <select aria-label={text} value={e?.op ?? ''} onChange={(ev) => edit(x.id, ev.target.value)}>
            <option value="">As Planned</option>
            {x.allowed.map((a) => <option key={a} value={a}>{{ now: 'Now', hold: 'Hold Until', lose: 'Lose' }[a]}</option>)}
          </select>
          {e?.op === 'hold' && <input key={e.until} type="number" inputMode="numeric" aria-label={`New tick for ${text}`} min={event.at + 1} max={recipe.horizon} defaultValue={e.until} onBlur={(ev) => edit(x.id, 'hold', Number(ev.target.value) || undefined)} />}
        </span>
      </li>
    )
  }

  return (
    <div className="change">
      <div>
        <h2>Event {seq}, Tick {event.at}</h2>
        <p className="quiet">{eventText(event)}.{p && p.ofTick > 1 ? ` It is number ${p.inTick} of ${p.ofTick} in this tick.` : ''}</p>
      </div>
      <div className="segmented" role="radiogroup" aria-label="Branch from">
        {(['before', 'after'] as const).map((s) => <button key={s} role="radio" aria-checked={side === s} onClick={() => setSide(s)}>{s === 'before' ? 'Before It' : 'After It'}</button>)}
      </div>
      {error && <p className="error" role="alert">{error}</p>}
      {!point && !error && <p className="hint" role="status">Looking at this point…</p>}
      {p && !p.exact && (
        <div className="note" role="status">
          <b>{p.first === p.last ? 'No branch from here' : `Events ${p.first} to ${p.last} are one step`}</b>
          <p>{p.reason}</p>
          <div className="row wrap">
            {p.kind !== 'boot' && p.kind !== 'close' && <button className="button small" onClick={() => { setSide('before'); onJump(p.first) }}>Before Event {p.first}</button>}
            {p.kind !== 'close' && <button className="button small" onClick={() => { setSide('after'); onJump(p.last) }}>After Event {p.last}</button>}
          </div>
        </div>
      )}
      {p?.exact && (
        <>
          {items.length > 0 && (
            <>
              <h3>Under Way Right Now</h3>
              <ul className="pending">{items.filter((x) => !quiet(x)).map(row)}</ul>
              {items.some(quiet) && <details><summary>Timers and heartbeats ({items.filter(quiet).length})</summary><ul className="pending">{items.filter(quiet).map(row)}</ul></details>}
            </>
          )}
          <h3 ref={heading} tabIndex={-1}>Later Inputs</h3>
          {d.now.length + d.actions.length > 0 ? (
            <ul className="inputs">
              {d.now.map((a) => (
                <li key={a.id}><b>Here</b><span>{actionText(a)}</span><button className="icon-button" aria-label={`Remove: ${actionText(a)}`} onClick={(e) => remove(e, { now: d.now.filter((x) => x.id !== a.id) })}><Icon name="cross" size={13} /></button></li>
              ))}
              {d.actions.map((a) => (
                <li key={a.id}>
                  <label><span className="sr">Tick for {actionText(a)}</span>
                    <input type="number" inputMode="numeric" min={base + 1} max={recipe.horizon} value={a.at} onChange={(e) => set({ actions: d.actions.map((x) => (x.id === a.id ? { ...x, at: Math.min(recipe.horizon, Math.max(base + 1, Number(e.target.value) || base + 1)) } : x)).toSorted((x, y) => x.at - y.at) })} />
                  </label>
                  <span>{actionText(a)}</span>
                  <button className="icon-button" aria-label={`Remove: ${actionText(a)}`} onClick={(e) => remove(e, { actions: d.actions.filter((x) => x.id !== a.id) })}><Icon name="cross" size={13} /></button>
                </li>
              ))}
            </ul>
          ) : <p className="hint">No inputs are left after this point.</p>}
          <fieldset>
            <legend>Add an Input</legend>
            <div className="row wrap">
              <div className="segmented" role="radiogroup" aria-label="When">
                <button role="radio" aria-checked={!here} onClick={() => setHere(false)}>Next Tick</button>
                <button role="radio" aria-checked={here} onClick={() => setHere(true)}>Right Here</button>
              </div>
              <div className="segmented" role="radiogroup" aria-label="Node">
                {all.map((i) => <button key={i} role="radio" aria-checked={node === i} onClick={() => setNode(i)}>{nodeName(i)}</button>)}
              </div>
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
            <button className="button prominent" disabled={busy} onClick={start}>{busy ? 'Running…' : 'Run Branch'}</button>
            {changed && <button className="button" onClick={reset}>Reset</button>}
          </div>
          <p className="quiet">Everything up to here stays as it was. The run you see is not changed.</p>
        </>
      )}
    </div>
  )
}
