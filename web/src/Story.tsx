import { memo, type ReactNode } from 'react'
import { confirmations, nodeName, person, seat } from './trace.ts'
import { because, headline, resultText } from './text.ts'
import type { Reply, Run } from './types.ts'

/** The outcome in a sentence, and what each buyer is holding. */
export function Story({ run, selected, onSelect, children }: { run: Run; selected: number; onSelect: (seq: number) => void; children?: ReactNode }) {
  return (
    <section className="story" aria-labelledby="story-title">
      <div className="story-text">
        <h1 id="story-title">{headline(run.trace, run.side)}</h1>
        <p>{because(run.trace, run.side)}</p>
        <div className="row">{children}</div>
      </div>
      <Tickets run={run} selected={selected} onSelect={onSelect} />
    </section>
  )
}

export const Tickets = memo(function Tickets({ run, selected, onSelect }: { run: Run; selected: number; onSelect: (seq: number) => void }) {
  // One per claim: the confirmation if there was one, otherwise the final word.
  const held = confirmations(run.side)
  const others = run.side.contract.operations.filter((o) => o.kind === 'reserve' && !held.some((h) => h.request === o.request && h.owner === o.buyer))
  const unique = held.filter((h, i) => held.findIndex((x) => x.request === h.request && x.owner === h.owner) === i)
  // Buyers keep their place, so two versions can be read side by side.
  const place = (buyer = '') => (run.trace.recipe.actions ?? []).findIndex((a) => a.buyer === buyer) // an old file may hold no list
  const cards = [
    ...unique.map((r) => ({ at: place(r.owner), card: <Ticket key={r.seen} run={run} r={r} on={selected === r.seen} onSelect={onSelect} /> })),
    ...others.map((o) => {
      const r = run.side.replies.find((x) => x.request === o.request && x.result === o.result)
      return {
        at: place(o.buyer),
        card: (
          <button key={o.id} className="ticket ghost" aria-pressed={!!r && selected === r.seen} disabled={!r} onClick={() => r && onSelect(r.seen)}>
            <span className="seat">{seat(run.trace.recipe.resource)}</span>
            <span className="who"><b>{person(o.buyer ?? '')}</b><small>{resultText(o.result)}</small></span>
            <span className="stub"><small>{r ? `at ${run.trace.events[r.seen - 1]!.at}` : 'No answer'}</small></span>
          </button>
        ),
      }
    }),
  ]
  return <div className="tickets">{cards.toSorted((a, b) => a.at - b.at).map((c) => c.card)}</div>
})

function Ticket({ run, r, on, onSelect }: { run: Run; r: Reply; on: boolean; onSelect: (seq: number) => void }) {
  const total = run.trace.recipe.nodes
  return (
    <button className={`ticket ${r.supported ? '' : 'unsupported'}`} aria-pressed={on} onClick={() => onSelect(r.seen)}>
      <span className="seat">{seat(run.trace.recipe.resource)}</span>
      <span className="who"><b>{person(r.owner)}</b><small>Confirmed</small><code>{r.receipt}</code></span>
      <span className="stub">
        <Disks stored={r.stored} total={total} />
        <small>{r.supported ? 'Majority had it' : `Needed ${r.need},\nhad ${r.stored.length}`}</small>
      </span>
    </button>
  )
}

/** Which disks held the claim when the answer left. */
export function Disks({ stored, total }: { stored: number[]; total: number }) {
  return (
    <span className="disks" role="img" aria-label={`On disk at ${stored.length ? stored.map(nodeName).join(', ') : 'no node'}, of ${total}`}>
      {Array.from({ length: total }, (_, i) => <i key={i} className={stored.includes(i + 1) ? 'full' : ''}>{nodeName(i + 1)}</i>)}
    </span>
  )
}
