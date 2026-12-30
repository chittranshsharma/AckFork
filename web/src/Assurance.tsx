import { useState } from 'react'
import { Icon } from './icons.tsx'
import { levels, levelWords } from './text.ts'
import type { Assured } from './types.ts'

/** One line per claim. There is no overall mark, because no single word would be true. */
export function Assurance({ value, name, busy, onTrust }: { value: Assured; name: string; busy: boolean; onTrust: (key: string) => void }) {
  const [key, setKey] = useState('')
  const s = value.manifest?.stable
  return (
    <section className="assurance" aria-labelledby="assurance-title">
      <h2 id="assurance-title">What Was Checked in This File</h2>
      <p className="quiet" role="status">Opened {name}. Its records were judged again.</p>
      <dl>
        {value.levels.map((l) => {
          const w = levelWords[l.status] ?? { word: l.status, tone: 'unsure' as const }
          return <div key={l.name}><dt>{levels[l.name] ?? l.name}</dt><dd><span className={`chip ${w.tone}`}><Icon name={w.tone === 'good' ? 'check' : w.tone === 'bad' ? 'cross' : 'help'} size={13} />{w.word}</span><span>{l.text}</span></dd></div>
        })}
      </dl>
      {s && (
        <details>
          <summary>Manifest and signature</summary>
          <dl className="files">
            <div><dt>Source, stated by the author</dt><dd><code>{s.source.revision}</code> {s.source.state}, {s.source.files} files, <code>{s.source.tree}</code></dd></div>
            <div><dt>Built with</dt><dd>{s.toolchain} for {s.target}</dd></div>
            {Object.entries(s.artifacts).map(([id, sum]) => <div key={id}><dt>Build {id}</dt><dd><code>{sum}</code></dd></div>)}
            {Object.entries(s.exports).map(([f, sum]) => <div key={f}><dt>{f}</dt><dd><code>{sum}</code></dd></div>)}
            {value.signer && <div><dt>Signing key</dt><dd><code>{value.signer}</code></dd></div>}
          </dl>
          <label className="field">Public key you trust
            <textarea rows={3} spellCheck={false} autoComplete="off" value={key} aria-describedby="key-help" onChange={(e) => setKey(e.target.value)} />
          </label>
          <p id="key-help" className="quiet">Paste an Ed25519 key in PEM form that you got from the publisher some other way. A key that comes with the file proves nothing. It is not stored.</p>
          <button className="button" disabled={busy || !key.trim()} onClick={() => onTrust(key)}>Check Signature</button>
        </details>
      )}
    </section>
  )
}
