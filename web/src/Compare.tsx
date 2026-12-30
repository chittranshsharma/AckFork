import { useState } from 'react'
import { Diagram } from './Diagram.tsx'
import { dimensions, Verdict } from './Inspector.tsx'
import { Icon } from './icons.tsx'
import { Tickets } from './Story.tsx'
import { actionText, deciding, decisions, named, strategies, shell } from './text.ts'
import { divergence, person, seqAt } from './trace.ts'
import type { Clock } from './Transport.tsx'
import type { Exported, Pairing, Recipe, Review, Run, TestRun } from './types.ts'

interface Props {
  pair: Pairing
  full: Pairing
  reduced?: Pairing
  origin: string
  clock: Clock
  heartbeats: boolean
  zoom: number
  selected: [number, number]
  onSelect: (side: 0 | 1, seq: number) => void
  onSeek: (tick: number) => void
  aside: React.ReactNode
}

const decision = (r: Review) => decisions[r.decision] ?? { title: r.decision, tone: 'unsure' as const }

function Decision({ review }: { review: Review }) {
  const d = decision(review)
  return <span className={`chip ${d.tone}`}><Icon name={d.tone === 'good' ? 'check' : d.tone === 'bad' ? 'cross' : 'help'} size={13} />{d.title}</span>
}

export function Compare(p: Props) {
  const { review } = p.pair
  const head = deciding(p.full.review, p.reduced?.review)
  const d = decision(head)
  const runs: (Run | undefined)[] = [review.baseline && { trace: p.pair.baseline, side: review.baseline }, review.candidate && { trace: p.pair.candidate, side: review.candidate }]
  const split = p.pair.baseline && p.pair.candidate ? divergence(p.pair.baseline, p.pair.candidate) : 0
  const splitAt = split ? (p.pair.baseline.events[split - 1]?.at ?? 0) : 0
  return (
    <div className="compare">
      <section className={`decision ${d.tone}`} aria-labelledby="decision-title">
        <div>
          <h1 id="decision-title"><Icon name={d.tone === 'good' ? 'check' : d.tone === 'bad' ? 'cross' : 'help'} size={22} />{d.title}</h1>
          {p.reduced ? (
            <dl className="both">
              {([['Full case', p.full], ['Reduced case', p.reduced]] as const).map(([name, x]) => <div key={name}><dt>{name}</dt><dd><Decision review={x.review} /> {named(x.review.reasons.join(' '), x.baseline ?? { recipe: x.review.recipe })}</dd></div>)}
            </dl>
          ) : <p>{named(review.reasons.join(' '), p.pair.baseline ?? { recipe: review.recipe })}</p>}
          {p.reduced && p.full.review.decision !== 'fixed-on-this-case' && p.reduced.review.decision === 'fixed-on-this-case' && <p><b>Not a fix.</b> The reduced case passes only because it lost the evidence against the candidate.</p>}
          <p className="quiet">{review.separate ? 'Two separately built programs got the same recipe, each in its own process.' : 'One program ran two policies. This demonstrates the behavior. It is not a review of two builds.'} {p.origin}</p>
        </div>
        {review.baseline && review.candidate && (
          <table>
            {p.reduced && <caption>{p.pair === p.reduced ? 'Reduced case' : 'Full case'}</caption>}
            <thead><tr><th scope="col"><span className="sr">Check</span></th><th scope="col">{review.baseline.build.label}</th><th scope="col">{review.candidate.build.label}</th></tr></thead>
            <tbody>{dimensions.map((k) => <tr key={k.key}><th scope="row">{k.title}</th><td><Verdict value={k.of(review.baseline!)} /></td><td><Verdict value={k.of(review.candidate!)} /></td></tr>)}</tbody>
          </table>
        )}
      </section>
      <div className="split">
        <div className="stack">
          {split > 0 && <p className="diverge"><button className="link-button" onClick={() => p.onSeek(splitAt)}>First difference at {splitAt}.</button> Up to there both runs are the same, event for event.</p>}
          {runs.map((run, i) => run && (
            <section key={i} className="side" aria-label={i === 0 ? 'Baseline' : 'Candidate'}>
              <header>
                <h2><small>{i === 0 ? 'Baseline' : 'Candidate'}</small>{run.side.build.label}</h2>
                <Tickets run={run} selected={p.selected[i]!} onSelect={(s) => p.onSelect(i as 0 | 1, s)} />
              </header>
              <Diagram dense run={run} seq={seqAt(run.trace, p.clock.time)} time={p.clock.time} selected={p.selected[i]!} zoom={p.zoom} heartbeats={p.heartbeats}
                label={`${i === 0 ? 'Baseline' : 'Candidate'} trace`} onSeek={p.onSeek} onSelect={(s) => p.onSelect(i as 0 | 1, s)} />
            </section>
          ))}
        </div>
        <aside className="inspector">{p.aside}</aside>
      </div>
    </div>
  )
}

interface ReduceProps { pair: Pairing; full: Recipe; reduced: boolean; busy: string; names: string[]; strategy: string; onStrategy: (s: string) => void; onReduce?: () => void; onShow: (reduced: boolean) => void }

export function ReducePanel({ pair, full, reduced, busy, names, strategy, onStrategy, onReduce, onShow }: ReduceProps) {
  const d = pair.reduction
  const how = strategies[strategy] ?? { title: strategy, text: '', pair: true }
  const fixed = pair.review.decision === 'fixed-on-this-case'
  const form = onReduce && (
    <div className="reduce-form">
      <label className="select"><span>Method</span>
        <select value={strategy} disabled={!!busy} aria-describedby="method-help" onChange={(e) => onStrategy(e.target.value)}>{names.map((s) => <option key={s} value={s}>{strategies[s]?.title ?? s}</option>)}</select>
      </label>
      <button className="button prominent" disabled={!!busy || (how.pair && !fixed)} onClick={onReduce}>{busy === 'reduce' ? 'Minimizing…' : d ? 'Minimize Again' : 'Minimize'}</button>
      <p id="method-help" className="quiet">{how.text}{how.pair && !fixed && ' It needs a verified fix, and this comparison is not one.'}{!how.pair && ' The full case still decides.'}</p>
    </div>
  )
  if (!d) {
    return (
      <div className="evidence">
        <h2>Smallest Case That Still Counts</h2>
        <p>Removes inputs while the baseline still fails the same way. A smaller case shows a fix only if the candidate still passes everything too.</p>
        {form ?? <p className="hint">Minimizing needs the engine. This page is read-only.</p>}
      </div>
    )
  }
  const removed = full.actions.filter((a) => !d.reduced.actions.some((b) => b.id === a.id))
  return (
    <div className="evidence">
      <h2>{d.error ? 'Not Minimized' : d.oneMinimal && d.original.actions.length === d.reduced.actions.length ? `${d.original.actions.length} Inputs, None Can Go Alone` : `${d.original.actions.length} Inputs to ${d.reduced.actions.length}`}</h2>
      {d.error ? <p>{d.error}</p> : (
        <>
          <div className="segmented" role="radiogroup" aria-label="Case shown">
            <button role="radio" aria-checked={!reduced} onClick={() => onShow(false)}>Full Case</button>
            <button role="radio" aria-checked={reduced} onClick={() => onShow(true)}>Reduced Case</button>
          </div>
          <p>{removed.length ? `Removed ${removed.length} of ${d.original.actions.length} inputs.` : 'Nothing could go. Every input below matters.'} Baseline events went from {d.events[0]} to {d.events[1]}. {d.calls} engine runs with the {(strategies[d.strategy]?.title ?? d.strategy).toLowerCase()} method.</p>
          <p className="quiet">{d.oneMinimal ? 'No single unpinned input can be removed. Larger combinations were not all tried.' : `Not shown to be minimal. ${d.stop.charAt(0).toUpperCase()}${d.stop.slice(1).replace(/\.?$/, '.')}`}</p>
          <h3>Why each input stayed</h3>
          <ul className="kept">{d.kept.map((k) => { const a = d.reduced.actions.find((x) => x.id === k.id); return <li key={k.id}><b>{a ? actionText(a) : k.id}</b> {k.why}</li> })}</ul>
          {removed.length > 0 && <><h3>Removed</h3><ul className="kept gone">{removed.map((a) => <li key={a.id}>{actionText(a)}</li>)}</ul></>}
        </>
      )}
      {form}
    </div>
  )
}

export function Controls({ pair }: { pair: Pairing }) {
  const { controls } = pair.review
  return (
    <div className="evidence">
      <h2>Control Runs</h2>
      <p>The candidate also has to behave when nothing is wrong, when the other buyer comes first, and on a seed this case was not built from.</p>
      {controls.length === 0 ? <p className="hint">Controls run only after the candidate looks like a fix.</p> : (
        <ul className="plain">{controls.map((c) => <li key={c.name}><Icon name={c.ok ? 'check' : 'cross'} size={13} /> <b>{c.name.charAt(0).toUpperCase() + c.name.slice(1)}</b>: {c.winner ? `${person(c.winner)} won, everyone was answered.` : c.text}</li>)}</ul>
      )}
      <p className="quiet">Different winners are fine when both orders are legal. Matching answers would not prove anything either.</p>
    </div>
  )
}

interface ExportProps { name: string; ok: boolean; canVerify: boolean; readOnly: boolean; busy: string; made?: Exported; runs?: TestRun[]; onName: (s: string) => void; onExport: () => void; onVerify: () => void; onCase: () => void; onReport?: () => void }

export function ExportPanel(p: ExportProps) {
  const [copied, setCopied] = useState('')
  const valid = /^[a-z0-9]+(-[a-z0-9]+)*$/.test(p.name) && p.name.length <= 48
  return (
    <div className="evidence">
      <h2>Take It With You</h2>
      {!p.readOnly && (
        <>
          <label className="field">Test name
            <input name="test-name" autoComplete="off" spellCheck={false} value={p.name} aria-invalid={!valid} aria-describedby="name-help" onChange={(e) => p.onName(e.target.value)} />
          </label>
          <p id="name-help" className={valid ? 'quiet' : 'error'}>{valid ? 'Becomes a folder under regress/cases.' : 'Use lowercase words joined by dashes, for example last-seat.'}</p>
          <div className="row wrap">
            <button className="button prominent" disabled={!valid || !p.ok || !!p.busy} onClick={p.onExport}>{p.busy === 'export' ? 'Exporting…' : 'Export Go Test'}</button>
            {p.canVerify && <button className="button" disabled={!valid || !p.ok || !!p.busy} onClick={p.onVerify}>{p.busy === 'verify' ? 'Running go test…' : 'Export & Run It'}</button>}
          </div>
          {!p.ok && <p className="hint">A test needs a verified fix. This comparison is not one.</p>}
        </>
      )}
      {p.runs && (
        <>
          <h3>Same test, four builds</h3>
          <ul className="runs">{p.runs.map((r) => (
            <li key={r.target}><span className={`chip ${r.asExpected ? 'good' : 'bad'}`}><Icon name={r.passed ? 'check' : 'cross'} size={13} />{r.passed ? 'Passes' : 'Fails'}</span> <b>{r.target}</b>{r.asExpected ? ' as it should' : ', which is wrong'}{r.assertion && <code>{r.assertion.replace(/^ACKFORK /, '')}</code>}</li>
          ))}</ul>
        </>
      )}
      {p.made && !p.runs && <p className="ok" role="status">Saved {Object.keys(p.made.files).length} files. Unpack them in an AckFork checkout and run:</p>}
      {p.made && <ul className="commands">{p.made.commands.map((c) => shell(c, navigator.userAgent.includes('Windows'))).map((c) => <li key={c}><code>{c}</code><button className="button small" onClick={() => navigator.clipboard.writeText(c).then(() => setCopied(c))}>{copied === c ? 'Copied' : 'Copy'}</button></li>)}</ul>}
      <h3>Share the case</h3>
      <div className="row wrap">
        <button className="button" disabled={!!p.busy} onClick={p.onCase}><Icon name="save" />Case File</button>
        {p.onReport && <button className="button" disabled={!!p.busy} onClick={p.onReport}><Icon name="save" />Report Page</button>}
      </div>
      <p className="quiet">The case is data only. <code>ackfork verify</code> recomputes every verdict from the recorded observations.</p>
    </div>
  )
}
