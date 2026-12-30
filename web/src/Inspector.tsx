import { memo, useDeferredValue, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Icon } from './icons.tsx'
import { Disks } from './Story.tsx'
import { chain, eventText, named, nodes, resultText } from './text.ts'
import { person } from './trace.ts'
import type { Event, Run } from './types.ts'

interface Tab { id: string; title: string; body: ReactNode }

export function Tabs({ tabs, value, onChange, label }: { tabs: Tab[]; value: string; onChange: (id: string) => void; label: string }) {
  const shown = tabs.find((t) => t.id === value) ?? tabs[0]!
  const move = (d: number) => {
    const next = tabs[(tabs.indexOf(shown) + d + tabs.length) % tabs.length]!
    onChange(next.id)
    document.getElementById(`tab-${next.id}`)?.focus()
  }
  return (
    <>
      <div className="segmented" role="tablist" aria-label={label} onKeyDown={(e) => { const d = { ArrowRight: 1, ArrowLeft: -1 }[e.key]; if (d) { e.preventDefault(); e.stopPropagation(); move(d) } }}>
        {tabs.map((t) => (
          <button key={t.id} id={`tab-${t.id}`} role="tab" aria-selected={t === shown} aria-controls={`panel-${t.id}`} tabIndex={t === shown ? 0 : -1} onClick={() => onChange(t.id)}>{t.title}</button>
        ))}
      </div>
      <div className="panel" role="tabpanel" id={`panel-${shown.id}`} aria-labelledby={`tab-${shown.id}`}>{shown.body}</div>
    </>
  )
}

/** Why the selected answer can or cannot be trusted. */
export function Evidence({ run, selected, onJump }: { run: Run; selected: number; onJump: (seq: number) => void }) {
  const r = run.side.replies.find((x) => x.seen === selected)
  if (!r) return <p className="hint">Select a receipt, or an answer on a client lane, to see what stood behind it.</p>
  const steps = chain(run.trace, r)
  return (
    <div className="evidence">
      <h2>{person(r.client)}: {resultText(r.result)}</h2>
      <p className={`verdict ${r.supported ? 'good' : 'bad'}`}><Icon name={r.supported ? 'check' : 'cross'} />{r.supported ? 'A majority stood behind this answer.' : r.index ? `This answer left before a majority had the entry.` : 'No majority was asked.'}</p>
      <ol className="steps">
        {steps.map((s, i) => (
          <li key={i} className={s.state}>
            <span className="mark"><Icon name={s.state === 'yes' ? 'check' : s.state === 'late' ? 'clock' : 'cross'} size={13} /></span>
            <button onClick={() => onJump(s.seq)} title={`Go to event ${s.seq}`}><b>{s.title}</b><span>{s.text}</span></button>
          </li>
        ))}
      </ol>
      {r.index > 0 && <p className="fact"><Disks stored={r.stored} total={run.trace.recipe.nodes} /> held entry {r.index}, term {r.term}, when the answer left.</p>}
      {run.side.contract.findings.filter((f) => f.records.includes(r.row)).map((f) => (
        <div key={f.rule + f.text} className={`note ${f.breaks ? 'bad' : ''}`}>
          <b>{f.breaks ? 'Contract broken' : 'Worth noting'}</b>
          <p>{named(f.text, run.trace)}</p>
          {f.assumes && <p className="quiet">Assumes: {f.assumes}</p>}
        </div>
      ))}
      <p className="quiet">Steps come from recorded lab events. The contract verdict uses only what clients sent and saw.</p>
    </div>
  )
}

const major = new Set(['reply-received', 'client-timeout', 'request-sent', 'partition', 'heal', 'crash', 'start', 'role', 'propose', 'commit', 'restore', 'compact', 'reply-lost', 'edit', 'skipped', 'still-waiting', 'degrade', 'drop-replies', 'slow-replies', 'disk-failing', 'write-lost', 'lose', 'fenced'])

/** The same trace as a list. Rows stay light with content-visibility. */
export const Events = memo(function Events({ run, seq, all, onAll, onJump }: { run: Run; seq: number; all: boolean; onAll: (v: boolean) => void; onJump: (seq: number) => void }) {
  const rows = useMemo(() => (all ? run.trace.events : run.trace.events.filter((e) => major.has(e.kind) && !(e.kind === 'commit' && !e.quorum) && !(e.kind === 'start' && !e.at))), [run, all])
  const near = useDeferredValue(seq)
  const current = rows.findLast((e) => e.seq <= near)?.seq ?? 0
  const list = useRef<HTMLOListElement>(null)
  useEffect(() => {
    const box = list.current!
    const row = box.querySelector<HTMLElement>(`[data-seq="${current}"]`)
    if (row) box.scrollTop = row.offsetTop - box.clientHeight / 2
  }, [current])
  return (
    <div className="events">
      <label className="check"><input type="checkbox" checked={all} onChange={(e) => onAll(e.target.checked)} /> Show all {run.trace.events.length} events</label>
      <ol ref={list} tabIndex={0} aria-label="Events">
        {rows.map((e) => <EventRow key={e.seq} e={e} on={e.seq === current} later={e.seq > near} onJump={onJump} />)}
      </ol>
    </div>
  )
})

const EventRow = memo(function EventRow({ e, on, later, onJump }: { e: Event; on: boolean; later: boolean; onJump: (seq: number) => void }) {
  return (
    <li data-seq={e.seq} className={`${on ? 'on' : ''} ${later ? 'later' : ''}`}>
      <button aria-current={on || undefined} onClick={() => onJump(e.seq)}><time>{e.at}</time><span>{eventText(e)}</span></button>
    </li>
  )
})

export function Facts({ run }: { run: Run }) {
  const { side, trace } = run
  const [open, setOpen] = useState(false)
  return (
    <div className="evidence">
      <h2>Separate Checks</h2>
      <Checks side={side} />
      {side.progress.checks.length > 0 && (
        <details open={open} onToggle={(e) => setOpen(e.currentTarget.open)}>
          <summary>What this run had to finish</summary>
          <ul className="plain">{side.progress.checks.map((c) => <li key={c.name}><Icon name={c.ok ? 'check' : 'cross'} size={13} /> {named(c.text, run.trace)}</li>)}</ul>
        </details>
      )}
      <dl className="meta">
        <dt>Policy</dt><dd>{side.build.label || side.build.id}{side.build.teaching ? ', wrong on purpose' : ''}</dd>
        <dt>Seed</dt><dd>{trace.recipe.seed}</dd>
        <dt>Members</dt><dd>{nodes(Array.from({ length: trace.recipe.nodes }, (_, i) => i + 1))}</dd>
        <dt>Digest</dt><dd><code>{trace.digest}</code></dd>
      </dl>
      <p className="quiet">Network, clock, disks and faults are simulated on one machine. Consensus, storage rules and client histories are computed.</p>
    </div>
  )
}

const tone: Record<string, string> = { legal: 'good', satisfied: 'good', passed: 'good', complete: 'good', violated: 'bad', failed: 'bad', violation: 'bad', none: 'good', sent: 'bad' }
const word: Record<string, string> = { legal: 'Kept', violated: 'Broken', inconclusive: 'Unclear', satisfied: 'Finished', failed: 'Did not finish', unknown: 'Unknown', passed: 'Held', violation: 'Broken', complete: 'Complete', partial: 'Partial', incompatible: 'Not comparable', invalid: 'Invalid', none: 'None', sent: 'Sent' }

export function Verdict({ value }: { value: string }) {
  const t = tone[value] ?? 'unsure'
  return <span className={`chip ${t}`}><Icon name={t === 'good' ? 'check' : t === 'bad' ? 'cross' : 'help'} size={13} />{word[value] ?? value}</span>
}

export const dimensions = [
  { key: 'contract', title: 'Client contract', of: (s: Run['side']) => s.contract.contract },
  { key: 'progress', title: 'Progress', of: (s: Run['side']) => s.progress.status },
  { key: 'protocol', title: 'Protocol rules', of: (s: Run['side']) => s.invariants.status },
  { key: 'answers', title: 'Unsupported answers', of: (s: Run['side']) => (s.landmarks.unsupported ? 'sent' : 'none') },
  { key: 'evidence', title: 'Evidence', of: (s: Run['side']) => s.evidence.status },
] as const

function Checks({ side }: { side: Run['side'] }) {
  return <dl className="checks">{dimensions.map((d) => <div key={d.key}><dt>{d.title}</dt><dd><Verdict value={d.of(side)} /></dd></div>)}</dl>
}
