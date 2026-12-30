import { useRef, useState, type ReactNode } from 'react'
import { Icon } from './icons.tsx'
import { auditTitle, named, resultText } from './text.ts'
import { person } from './trace.ts'
import type { Audit as Report, HistoryFile, Row } from './types.ts'

const examples: { id: string; title: string; file?: string }[] = [
  { id: 'valid', title: 'One Winner' }, { id: 'violation', title: 'Two Winners' }, { id: 'incomplete', title: 'Cut Short' }, { id: 'malformed', title: 'Broken File' }, { id: 'real-service', title: 'Real Service', file: 'real-service.json' },
]

export interface Audited { name: string; report: Report; file?: HistoryFile }

interface Props { value?: Audited; busy: boolean; onText?: (name: string, text: string) => void; onCase?: () => void; onError: (m: string) => void; children?: ReactNode; before?: ReactNode }

export function Audit({ value, busy, onText, onCase, onError, children, before }: Props) {
  const picker = useRef<HTMLInputElement>(null)
  const [over, setOver] = useState(false)
  const read = (f?: File) => {
    if (!f || !onText) return
    if (f.size > 2_560_000) return onError('That file is larger than 2.5 MB, the most one audit accepts.')
    f.text().then((t) => onText(f.name, t))
  }
  const t = value && auditTitle(value.report)
  return (
    <div className="audit">
      {onText && (
        <section className={`drop ${over ? 'over' : ''}`} aria-labelledby="audit-title"
          onDragOver={(e) => { e.preventDefault(); setOver(true) }} onDragLeave={() => setOver(false)} onDrop={(e) => { e.preventDefault(); setOver(false); read(e.dataTransfer.files[0]) }}>
          <div>
            <h1 id="audit-title">Audit a Client History</h1>
            <p>Give it a JSONL recording of what your clients sent and saw, or the evidence file of a service test. No servers, logs or credentials are needed, and nothing leaves this computer.</p>
          </div>
          <div className="row wrap">
            <input ref={picker} type="file" accept=".json,.jsonl,.ndjson,.txt" className="sr" tabIndex={-1} aria-label="History file" onChange={(e) => { read(e.target.files?.[0]); e.target.value = '' }} />
            <button className="button prominent" disabled={busy} onClick={() => picker.current!.click()}><Icon name="open" />Choose File</button>
            <span className="quiet">or try</span>
            {examples.map((x) => (
              <button key={x.id} className="button" disabled={busy} onClick={() => fetch(`examples/${x.file ?? x.id + '.jsonl'}`).then((r) => (r.ok ? r.text() : Promise.reject())).then((text) => onText(x.file ?? `${x.id}.jsonl`, text)).catch(() => onError('That example is missing from this build.'))}>{x.title}</button>
            ))}
          </div>
        </section>
      )}
      {before}
      {children}
      {!children && value && t && (
        <>
          <section className={`decision ${t.tone}`} aria-live="polite">
            <div>
              <h2><Icon name={t.tone === 'good' ? 'check' : t.tone === 'bad' ? 'cross' : 'help'} size={22} />{t.title}</h2>
              {value.report.error && <p>{value.report.error}</p>}
              {value.report.findings.map((f) => <p key={f.rule + f.text}><b>{f.breaks ? '' : 'Note: '}</b>{value.file ? named(f.text, value.file) : f.text} <code>{f.records.join(', ')}</code></p>)}
              {value.report.status === 'inconclusive' && <p>{value.report.checker.note ?? 'No contradiction was found, and no clean bill of health is possible.'}</p>}
              <p className="quiet">{value.name}</p>
            </div>
            {onCase && value.file && <button className="button" onClick={onCase}><Icon name="save" />Case File</button>}
          </section>
          {value.file && (
            <div className="audit-body">
              <Timeline file={value.file} marked={new Set(value.report.findings.filter((f) => f.breaks).flatMap((f) => f.records))} />
              <div className="cards">
                <section>
                  <h2>Attempts</h2>
                  <div className="scroll" tabIndex={0} role="region" aria-label="Attempts table">
                    <table>
                      <thead><tr><th scope="col">Attempt</th><th scope="col">Request</th><th scope="col">Buyer</th><th scope="col">Client saw</th></tr></thead>
                      <tbody>{value.report.attempts.map((a) => <tr key={a.id}><td><code>{a.id}</code></td><td><code>{a.request}</code></td><td>{a.buyer ? person(a.buyer) : 'Read'}</td><td>{a.results.map(resultText).join(', then ') || 'Nothing recorded'}</td></tr>)}</tbody>
                    </table>
                  </div>
                </section>
                <section>
                  <h2>What This Cannot Show</h2>
                  <ul className="plain">
                    {value.report.gaps.map((g) => <li key={g.text}><Icon name="help" size={13} /> {g.text}</li>)}
                    {value.report.unresolved.map((u) => <li key={u}><Icon name="clock" size={13} /> {u} never got a definitive answer. It may or may not have succeeded.</li>)}
                    <li><Icon name="minus" size={13} /> Why it happened. A client history says nothing about servers, majorities or messages.</li>
                    <li><Icon name="minus" size={13} /> Whether a change fixed it. That takes a run of both versions.</li>
                  </ul>
                  <p className="quiet">Checked by {value.report.checker.engines?.join(' and ') ?? 'the rules above'}. Order taken from: {value.file.envelope.ordering.source.replaceAll('-', ' ')}.</p>
                </section>
              </div>
            </div>
          )}
        </>
      )}
    </div>
  )
}

/** Client lanes only. There is no server evidence to draw. */
export function Timeline({ file, marked }: { file: HistoryFile; marked: Set<string> }) {
  const rows = file.rows
  if (rows.length > 400) return <p className="hint">{rows.length} records are too many to draw. The attempts table lists them all.</p>
  const order = file.envelope.ordering.source === 'single-monotonic-recorder' ? rows.toSorted((a, b) => (a.ord ?? 0) - (b.ord ?? 0)) : rows
  const x = new Map(order.map((r, i) => [r.id, i]))
  const calls = new Map<string, Row>()
  for (const r of rows) if (r.type === 'invoke') calls.set(r.attempt, r)
  const clients = [...new Set([...calls.values()].map((r) => r.client!))]
  const unknown = rows.some((r) => r.type === 'observe' && !calls.has(r.attempt))
  const lanes = unknown ? [...clients, '?'] : clients
  const lane = (r: Row) => lanes.indexOf(calls.get(r.attempt)?.client ?? '?')
  const step = Math.max(78, 860 / Math.max(1, rows.length))
  return (
    <section>
      <h2>What Clients Saw</h2>
      <div className="diagram">
        <div className="gutter">{lanes.map((c) => <div key={c} className="lane-name" style={{ height: 58 }}><strong>{c === '?' ? 'Unknown' : person(c)}</strong><span>client</span></div>)}</div>
        <div className="plot" tabIndex={0} role="region" aria-label="Client timeline, scrollable">
          <svg width={rows.length * step + 60} height={lanes.length * 58} role="img" aria-label={`${rows.length} client records in recorded order`}>
            {lanes.map((c, i) => <line key={c} className="lane client" x1={0} x2={rows.length * step + 60} y1={i * 58 + 34} y2={i * 58 + 34} />)}
            {rows.filter((r) => r.type === 'observe' && calls.has(r.attempt)).map((r) => <line key={r.id} className="interval" x1={x.get(calls.get(r.attempt)!.id)! * step + 20} x2={x.get(r.id)! * step + 20} y1={lane(r) * 58 + 34} y2={lane(r) * 58 + 34} />)}
            {rows.map((r) => {
              const [cx, cy] = [x.get(r.id)! * step + 20, lane(r) * 58 + 34]
              return (
                <g key={r.id} className={`answer ${r.type === 'invoke' ? 'call-start' : r.result} ${marked.has(r.id) ? 'unsupported' : ''}`}>
                  {marked.has(r.id) && <circle className="ring" cx={cx} cy={cy} r={12} />}
                  <circle cx={cx} cy={cy} r={r.type === 'invoke' ? 3.5 : 6} />
                  <text x={cx - 6} y={cy - 14}>{r.type === 'invoke' ? (r.op === 'read' ? 'Reads' : 'Claims') : resultText(r.result!)}</text>
                  <title>{r.id}</title>
                </g>
              )
            })}
          </svg>
        </div>
      </div>
      <p className="quiet">{file.envelope.ordering.source === 'single-monotonic-recorder' ? 'Evenly spaced in recorded order. Distance does not show how long anything took.' : 'Shown in file order. No trusted clock orders these records.'}</p>
    </section>
  )
}
