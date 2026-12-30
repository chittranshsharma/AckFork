import { useEffect, useRef, useState } from 'react'
import { Timeline } from './Audit.tsx'
import { call } from './engine.ts'
import { Icon } from './icons.tsx'
import { named, outsideTitles } from './text.ts'
import type { Audit, HistoryFile, OutsideEvidence } from './types.ts'

const words: Record<string, string> = { kept: 'Kept the contract', broke: 'Broke the contract', silent: 'Left a request unanswered', unusable: 'Cannot be used' }
const modes: Record<string, string> = { coordinated: 'Calls held at the barrier', free: 'Calls not held' }

/** A real service, judged from what its clients saw. Nothing here comes from inside the service. */
export function Outside({ value, name, onError }: { value: OutsideEvidence; name: string; onError: (m: string) => void }) {
  const { evidence: e, outcomes, unavailable } = value
  const d = outsideTitles[e.verdict.status] ?? { title: e.verdict.status, tone: 'unsure' as const }
  const [run, setRun] = useState(() => Math.max(0, outcomes.findIndex((o) => o.result === 'broke')))
  const [seen, setSeen] = useState<{ run: number; report: Audit; file?: HistoryFile }>()
  const latest = useRef(run)
  useEffect(() => {
    latest.current = run
    call<{ report: Audit; file?: HistoryFile }>('audit', e.runs[run]!.history).then((r) => { if (latest.current === run) setSeen({ run, ...r }) }, (x: Error) => onError(x.message))
  }, [e, run, onError])
  const o = outcomes[run]!
  return (
    <>
      <section className={`decision ${d.tone}`} aria-live="polite">
        <div>
          <h2><Icon name={d.tone === 'good' ? 'check' : d.tone === 'bad' ? 'cross' : 'help'} size={22} />{d.title}</h2>
          {e.verdict.reasons.map((r) => <p key={r}>{r}</p>)}
          <p className="quiet">{name}: {e.experiment.name}. Judged again here from its {e.runs.length} recorded runs. The service itself did not run.</p>
        </div>
      </section>
      <div className="audit-body">
        <div className="cards">
          <section>
            <h2>What Happened in Every Run</h2>
            <div className="scroll" tabIndex={0} role="region" aria-label="Outcomes table">
              <table className="tally">
                <thead><tr><th scope="col">Version</th><th scope="col">Runs</th><th scope="col">Kept</th><th scope="col">Broke</th><th scope="col">No answer</th><th scope="col">Unusable</th></tr></thead>
                <tbody>{e.verdict.tallies.map((t) => (
                  <tr key={t.target + t.mode}>
                    <th scope="row"><b>{t.target}</b> {(t.target === e.baseline.id ? e.baseline : e.candidate).label}<small>{modes[t.mode] ?? t.mode}</small></th>
                    <td>{t.runs}</td><td>{t.kept}</td><td>{t.broke}</td><td>{t.silent}</td><td>{t.unusable}</td>
                  </tr>
                ))}</tbody>
              </table>
            </div>
          </section>
          <section>
            <h2>Not Available Here</h2>
            <ul className="plain">{unavailable.map((u) => <li key={u}><Icon name="minus" size={13} /> {u}.</li>)}</ul>
          </section>
        </div>
        <section>
          <h2>One Run at a Time</h2>
          <label className="select"><span>Run</span>
            <select value={run} onChange={(x) => setRun(Number(x.target.value))}>
              {e.verdict.tallies.map((t) => (
                <optgroup key={t.target + t.mode} label={`${t.target}, ${(modes[t.mode] ?? t.mode).toLowerCase()}`}>
                  {outcomes.map((x, i) => x.target === t.target && x.mode === t.mode && <option key={i} value={i}>{x.target} run {x.n}: {(words[x.result] ?? x.result).toLowerCase()}</option>)}
                </optgroup>
              ))}
            </select>
          </label>
          {e.runs[run]!.losses?.map(({ step, fault }) => <p key={step}>Step {step} · {fault === 'drop-request' ? 'Request withheld before delivery' : 'Reply withheld after the service answered'}</p>)}
          <p role="status">{seen?.run === run && seen.file ? named(o.why, seen.file) : o.why}{o.result === 'broke' && !o.planned && ' The planned schedule did not happen in this run.'}</p>
        </section>
        {seen?.run === run && seen.file && <Timeline file={seen.file} marked={new Set(seen.report.findings.filter((f) => f.breaks).flatMap((f) => f.records))} />}
        <section>
          <details>
            <summary>Files behind each version</summary>
            {[e.baseline, e.candidate].map((t) => (
              <div key={t.id}>
                <h3>{t.id}: {t.service.name} {t.service.version}</h3>
                <dl className="files">{Object.entries(t.files).map(([f, sum]) => <div key={f}><dt>{f}</dt><dd><code>{sum}</code></dd></div>)}</dl>
              </div>
            ))}
            <p className="quiet">SHA-256 of the files the owner listed, recorded on {e.system}. A digest shows which files were named. It does not prove who made them.</p>
          </details>
        </section>
      </div>
    </>
  )
}
