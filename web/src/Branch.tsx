import { useEffect, useState } from 'react'
import { call } from './engine.ts'
import { eventText, person, pointText, resultText } from './text.ts'
import type { Answer, Divergence, Run } from './types.ts'

export interface Relative { id: string; name: string; run: Run }

interface Props { run: Run; policy: string; relatives: Relative[]; onJump: (seq: number) => void; onOpen: (id: string) => void }

const said = ([result, owner, receipt]: Answer['a']) => (result ? `${resultText(result)}${owner && result === 'owned' ? ` by ${person(owner)}` : ''}${receipt ? ` ${receipt}` : ''}` : 'No answer')

/** What a branch changed, where it parted from another run, and what clients were told. */
export function Branch({ run, policy, relatives, onJump, onOpen }: Props) {
  const { parent } = run.trace.recipe
  const [pick, setPick] = useState('')
  const other = relatives.find((r) => r.id === pick) ?? relatives[0]
  const [found, setFound] = useState<{ key: string; change?: Divergence; error?: string }>()
  const key = `${other?.id}/${run.trace.digest}`
  const known = run.change && other?.run.trace.digest === parent?.digest ? run.change : undefined
  useEffect(() => {
    if (!other || known) return
    let current = true
    call<Divergence>('diverge', { recipe: other.run.trace.recipe, other: run.trace.recipe, policy }).then(
      (change) => { if (current) setFound({ key, change }) },
      (e: Error) => { if (current) setFound({ key, error: e.message }) },
    )
    return () => { current = false }
  }, [key]) // eslint-disable-line -- the key covers the rest
  if (!parent) return null
  const change = known ?? (found?.key === key ? found.change : undefined)
  const how = run.restore
  const line = (r: Run, seq: number, name: string) => {
    const e = r.trace.events[seq - 1]
    return <li key={name + seq}><b>{name}</b>{e ? (r === run ? <button className="link-button" onClick={() => onJump(seq)}>Event {seq} at {e.at}: {eventText(e)}</button> : <span>Event {seq} at {e.at}: {eventText(e)}</span>) : <span>Nothing more happens.</span>}</li>
  }
  return (
    <div className="evidence branch">
      <div>
        <h2>Branched {pointText(parent)}</h2>
        <p className="quiet">From run <code>{parent.digest.slice(0, 12)}</code>{(run.trace.recipe.cuts?.length ?? 0) > 1 ? `, itself a branch. ${run.trace.recipe.cuts!.length} exact changes in all` : ''}.</p>
      </div>
      {!other && <p className="hint">The run it came from is not open here, so there is nothing to compare with.</p>}
      {other && (
        <>
          <label className="select"><span>Compare with</span>
            <select value={other.id} onChange={(e) => setPick(e.target.value)}>{relatives.map((r) => <option key={r.id} value={r.id}>{r.name}</option>)}</select>
          </label>
          {found?.key === key && found.error && <p className="error" role="alert">{found.error}</p>}
          {!change && !found?.error && <p className="hint" role="status">Comparing…</p>}
        </>
      )}
      {other && change && (
        <>
          <p>The first {change.shared} events are identical.</p>
          {change.edits.length > 0 && <><h3>Changed by Hand</h3><ul className="kept">{change.edits.map((s) => line(run, s, ''))}</ul></>}
          {change.gone.length > 0 && <><h3>Only in the Other Run</h3><ul className="kept">{change.gone.map((s) => line(other.run, s, ''))}</ul></>}
          <h3>First Consequence</h3>
          {change.a || change.b ? <ul className="kept">{line(other.run, change.a, other.name)}{line(run, change.b, 'This branch')}</ul> : <p>None. The same events follow in the same order.</p>}
          <h3>What Clients Were Told</h3>
          {change.answers.length ? (
            <div className="scroll"><table>
              <thead><tr><th scope="col">Request</th><th scope="col">{other.name}</th><th scope="col">This branch</th></tr></thead>
              <tbody>{change.answers.map((a) => <tr key={a.request}><th scope="row">{person(a.client)} <code>{a.request}</code></th><td>{said(a.a)}</td><td>{said(a.b)}</td></tr>)}</tbody>
            </table></div>
          ) : <p>Every client got the same final answer.</p>}
          <button className="button" onClick={() => onOpen(other.id)}>Open {other.name}</button>
        </>
      )}
      {how && <p className="quiet">{how.mode === 'warm' ? `Continued from a checkpoint in memory. ${how.skipped} steps did not run again, ${how.advanced} did.` : `The earlier run was not in memory, so it ran once more (${how.built} steps). The next branch will start from a checkpoint.`}</p>}
    </div>
  )
}
