import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Assurance } from './Assurance.tsx'
import { Audit, type Audited } from './Audit.tsx'
import { Branch } from './Branch.tsx'
import { Change, type Plan } from './Change.tsx'
import { Compare, Controls, ExportPanel, ReducePanel } from './Compare.tsx'
import { Diagram } from './Diagram.tsx'
import { call, download, mode, recorded, reportPage, stop } from './engine.ts'
import { Icon } from './icons.tsx'
import { Events, Evidence, Facts, Tabs } from './Inspector.tsx'
import { Outside } from './Outside.tsx'
import { formatLink, parseLink, type Link } from './link.ts'
import { Story } from './Story.tsx'
import { deciding, decisions, headline, pointText } from './text.ts'
import { confirmations, seqAt } from './trace.ts'
import { Transport, usePlayback, type Clock } from './Transport.tsx'
import type { Assured, Audit as Report, Case, Exported, HistoryFile, Info, OutsideEvidence, Pairing, Recipe, Run, TestRun } from './types.ts'
import { zip } from './zip.ts'

type ViewName = Link['view']
/** Where the shown run came from. The badge always says so. */
interface Origin { kind: 'recorded' | 'live' | 'branch' | 'imported'; scenario?: string; profile?: string; seed?: number }
interface Shown { run: Run; origin: Origin; policy: string; parent?: Shown }

const here = mode === 'local' ? 'on this computer' : 'in this browser'
const titles: Record<ViewName, string> = { explore: 'Explore the Lab', compare: 'Review a Change', audit: 'Audit a History' }

function badge(o: Origin, run?: Run): string {
  switch (o.kind) {
    case 'recorded': return `Recorded example${run?.side.build.teaching ? ` · ${run.side.build.label.toLowerCase()} enabled` : ''}`
    case 'live': return `Ran ${here}${run?.side.build.teaching ? ' · teaching fault' : ''}`
    case 'branch': return `Branch ${run?.trace.recipe.parent ? pointText(run.trace.recipe.parent) : ''} · ran ${here}`
    case 'imported': return 'Imported run'
  }
}

/** The moment worth opening on: the contradiction, else the last answer to a claim. */
const opening = (r: Run) => r.side.landmarks.contradiction || confirmations(r.side).at(-1)?.seen || r.trace.events.length

export function App() {
  const [view, setView] = useState<ViewName>('explore')
  const [info, setInfo] = useState<Info>()
  const [shown, setShown] = useState<Shown>()
  const [branches, setBranches] = useState<Shown[]>([]) // made in this visit, newest first
  const [pairs, setPairs] = useState<{ full: Pairing; reduced?: Pairing; origin: Origin; policy: string; candidate: string }>()
  const [useReduced, setUseReduced] = useState(false)
  const [audited, setAudited] = useState<Audited>()
  const [outside, setOutside] = useState<{ name: string; value: OutsideEvidence }>()
  const [strategy, setStrategy] = useState('hybrid')
  const [opened, setOpened] = useState<{ name: string; text: string; value: Assured; view: ViewName }>() // the file on screen, until something else runs
  const [clock, setClock] = useState<Clock>({ seq: 0, time: 0 })
  const [selected, setSelected] = useState(0)
  const [pairSelected, setPairSelected] = useState<[number, number]>([0, 0])
  const [playing, setPlaying] = useState(false)
  const [speed, setSpeed] = useState(1)
  const [zoom, setZoom] = useState(1)
  const [heartbeats, setHeartbeats] = useState(false)
  const [allEvents, setAllEvents] = useState(false)
  const [tab, setTab] = useState('evidence')
  const [side, setSide] = useState('reduce')
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const [said, setSaid] = useState('')
  const [separate, setSeparate] = useState(false)
  const [testName, setTestName] = useState('last-seat')
  const [exported, setExported] = useState<{ made: Exported; runs?: TestRun[] }>()
  const help = useRef<HTMLDialogElement>(null)
  const file = useRef<HTMLInputElement>(null)

  /** Runs one engine request at a time and turns a failure into a message. */
  const work = useCallback(async <T,>(name: string, job: () => Promise<T>): Promise<T | undefined> => {
    const from = document.activeElement as HTMLElement | null
    setBusy(name)
    setError('')
    try {
      return await job()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy('')
      // The control that was used can be gone or disabled by now. The keyboard must not start over from the top.
      setTimeout(() => {
        if (!from || from === document.body || (document.activeElement && document.activeElement !== document.body)) return
        from.focus({ preventScroll: true })
        if (document.activeElement !== from) document.getElementById('main')?.focus({ preventScroll: true })
      })
    }
  }, [])

  const show = useCallback((next: Shown, at?: Partial<Link>) => {
    const seq = Math.min(at?.event || opening(next.run), next.run.trace.events.length)
    setShown(next)
    setPlaying(false)
    setClock({ seq, time: next.run.trace.events[seq - 1]?.at ?? 0 })
    const first = next.run.side.replies.find((r) => !r.supported) ?? confirmations(next.run.side)[0]
    setSelected(at?.selected ?? first?.seen ?? 0)
  }, [])

  const showPair = useCallback((full: Pairing, origin: Origin, policy: string, candidate: string, reduced?: Pairing) => {
    setPairs({ full, reduced, origin, policy, candidate })
    setUseReduced(false)
    setExported(undefined)
    setOpened(undefined)
    const pick = (s?: Run['side']) => (s?.replies.find((r) => !r.supported) ?? (s && confirmations(s)[0]))?.seen ?? 0
    setPairSelected([pick(full.review.baseline), pick(full.review.candidate)])
    const at = full.review.baseline?.landmarks.contradiction
    if (at) setClock({ seq: at, time: full.baseline.events[at - 1]!.at })
  }, [])

  const openCase = useCallback((c: Case, origin: Origin, at?: Partial<Link>) => {
    if (c.import && c.audit) {
      setAudited({ name: c.name, report: c.audit, file: c.import })
      auditCase.current = c
      setOutside(undefined)
      setView('audit')
      return
    }
    if (!c.full || !c.review?.baseline || !c.review.candidate) throw new Error('This case holds no runs to show.')
    const { baseline, candidate } = c.full
    const small = c.reduced && c.reducedReview ? { review: c.reducedReview, ...c.reduced, reduction: c.reduction } : undefined
    showPair({ review: c.review, baseline, candidate, reduction: c.reduction }, origin, baseline.policy, candidate.policy, small)
    show({ run: { trace: baseline, side: c.review.baseline }, origin, policy: baseline.policy }, at)
  }, [show, showPair])

  // Startup: the recorded example first, so there is something true on screen before any engine loads.
  const started = useRef(false)
  useEffect(() => {
    if (started.current) return
    started.current = true
    void (async () => {
      let damaged = false
      const link = await parseLink(location.hash).catch(() => { damaged = true; return { view: 'explore' } as Link })
      const known = await work('start', async () => {
        const c = await recorded()
        openCase(c, mode === 'report' ? { kind: 'imported' } : { kind: 'recorded', scenario: 'last-seat' }, link)
        if (mode === 'report') setView(c.import ? 'audit' : 'compare')
        else setView(link.view)
        return true
      })
      if (mode === 'report') return
      const i = await work('engine', () => call<Info>('info', {}))
      if (!i) return
      setInfo(i)
      if (damaged) setError('That link is damaged. Showing the recorded example instead.')
      setSeparate(i.builds.length > 1)
      const own = !known || link.recipe || link.profile || (link.scenario && link.scenario !== 'last-seat') || (link.policy && link.policy !== 'early') || link.candidate
      if (!own) return
      await work('run', async () => {
        const recipe = link.recipe ?? (link.profile ? await call<Recipe>('generate', { profile: link.profile, seed: link.seed ?? 1 }) : i.scenarios.find((s) => s.name === (link.scenario ?? 'last-seat')))
        if (!recipe) throw new Error(`There is no scenario called “${link.scenario}”. Showing the recorded example instead.`)
        const policy = link.policy ?? (known ? 'safe' : 'early')
        const origin: Origin = recipe.parent ? { kind: 'branch' } : { kind: 'live', scenario: link.recipe ? undefined : (link.scenario ?? (link.profile ? undefined : 'last-seat')), profile: link.profile, seed: link.seed }
        if (link.view === 'compare') {
          const candidate = link.candidate ?? 'safe'
          const p = await call<Pairing>('review', { recipe: { ...recipe, parent: undefined }, baseline: policy, candidate, separate: i.builds.length > 1 })
          showPair(p, origin, policy, candidate)
        }
        show({ run: await call<Run>('run', { recipe, policy }), origin, policy }, link)
      })
    })()
  }, [work, openCase, show, showPair])

  const trace = shown?.run.trace
  const pair = useReduced && pairs?.reduced ? pairs.reduced : pairs?.full
  const active = view === 'compare' ? pair?.baseline : trace

  const seek = useCallback((tick: number) => { if (active) setClock({ time: tick, seq: seqAt(active, tick) }) }, [active])
  const jump = useCallback((seq: number) => {
    if (!active) return
    const s = Math.min(active.events.length, Math.max(1, seq))
    setPlaying(false)
    setClock({ seq: s, time: active.events[s - 1]!.at })
    const own = view === 'compare' ? pair?.review.baseline : shown?.run.side
    if (own?.replies.some((r) => r.seen === s)) view === 'compare' ? setPairSelected((p) => [s, p[1]]) : setSelected(s)
  }, [active, view, pair, shown])
  const step = useCallback((d: number) => jump(clock.seq + d), [jump, clock.seq])
  const play = useCallback(() => {
    if (!playing && active && clock.time >= active.recipe.horizon) setClock({ seq: 1, time: 0 })
    setPlaying(!playing)
  }, [playing, active, clock.time])

  usePlayback(playing, speed, active?.recipe.horizon ?? 0, (ticks) => {
    if (!active) return
    const time = Math.min(active.recipe.horizon, clock.time + ticks)
    setClock({ time, seq: seqAt(active, time) })
    if (time >= active.recipe.horizon) setPlaying(false)
  })

  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement
      if (e.ctrlKey || e.metaKey || e.altKey || t.closest('input:not([type=range]), select, textarea, dialog[open]') || view === 'audit' || !active) return
      const marks = (view === 'compare' ? pair?.review.baseline : shown?.run.side)?.landmarks
      const act: Record<string, () => void> = {
        ' ': play, ArrowRight: () => step(e.shiftKey ? 20 : 1), ArrowLeft: () => step(e.shiftKey ? -20 : -1), Home: () => jump(1), End: () => jump(active.events.length),
        1: () => marks?.unsupported && jump(marks.unsupported), 2: () => marks?.contradiction && jump(marks.contradiction), 3: () => marks?.agreed && jump(marks.agreed),
        '?': () => help.current?.showModal(),
      }
      if (e.key === ' ' && t.closest('button, a, summary, [role=button]')) return
      if (act[e.key]) { e.preventDefault(); act[e.key]!() }
    }
    window.addEventListener('keydown', key)
    return () => window.removeEventListener('keydown', key)
  }, [play, step, jump, view, active, pair, shown])

  // A link pasted into this tab changes only the part after #, which does not reload by itself.
  useEffect(() => {
    const open = () => location.reload()
    window.addEventListener('hashchange', open)
    return () => window.removeEventListener('hashchange', open)
  }, [])

  // Derive a link for this render. Copy must not read the previous event
  // from the address bar during the debounce or while playing.
  const currentLink = useMemo((): Link | undefined => {
    if (!shown || mode === 'report') return
    const o = view === 'compare' ? pairs?.origin : shown.origin
    if (!o) return
    const known = o.scenario || o.profile
    return view === 'compare'
      ? { view, scenario: o.scenario, profile: o.profile, seed: o.seed, policy: pairs!.policy, candidate: o.kind === 'recorded' ? undefined : pairs!.candidate, recipe: known ? undefined : pairs!.full.review.recipe }
      : { view, scenario: o.scenario, profile: o.profile, seed: o.seed, policy: shown.policy, recipe: known ? undefined : shown.run.trace.recipe, event: clock.seq, selected }
  }, [view, shown, pairs, clock.seq, selected])

  useEffect(() => {
    if (playing || busy === 'start' || !currentLink) return
    let current = true
    const id = setTimeout(() => void formatLink(currentLink).then((h) => {
      if (current) history.replaceState(null, '', h)
    }).catch(() => { if (current) setError('This view could not be linked. Save the run instead.') }), 150)
    return () => { current = false; clearTimeout(id) }
  }, [currentLink, playing, busy])

  const copyLink = async () => {
    if (!currentLink) return
    try {
      const url = new URL(location.href)
      url.hash = await formatLink(currentLink)
      await navigator.clipboard.writeText(url.href)
      setSaid('Link copied.')
    } catch {
      setError('Could not copy. Pause playback and copy the link from the address bar.')
    }
  }

  const runRecipe = (recipe: Recipe, policy: string, origin: Origin) => work('run', async () => show({ run: await call<Run>('run', { recipe, policy }), origin, policy }))
  const pick = async (o: { scenario?: string; profile?: string; seed?: number }, policy: string) => {
    const recipe = o.profile ? await work('run', () => call<Recipe>('generate', { profile: o.profile, seed: o.seed })) : info?.scenarios.find((s) => s.name === o.scenario)
    if (recipe) await runRecipe(recipe, policy, { kind: 'live', ...o })
  }
  const review = (recipe: Recipe, baseline: string, candidate: string, origin: Origin) => work('review', async () => {
    showPair(await call<Pairing>('review', { recipe: { ...recipe, parent: undefined }, baseline, candidate, separate }), origin, baseline, candidate)
  })
  const compareSafe = async () => {
    if (!shown) return
    const same = pairs && pairs.full.baseline.digest === shown.run.trace.digest && pairs.candidate === 'safe'
    setView('compare')
    if (!same) await review(shown.run.trace.recipe, shown.policy, 'safe', { ...shown.origin, kind: 'live' })
  }
  const minimize = () => pairs && work('reduce', async () => {
    const { reduced, ...full } = await call<Pairing>('review', { recipe: pairs.full.review.recipe, baseline: pairs.policy, candidate: pairs.candidate, separate, reduce: true, strategy })
    setOpened(undefined)
    setPairs({ ...pairs, full, reduced: reduced && { ...reduced, reduction: full.reduction } })
    setExported(undefined)
  })
  const branch = (p: Plan) => shown && work('run', async () => {
    const { recipe } = shown.run.trace
    const run = p.cursor
      ? await call<Run>('branch', { recipe, policy: shown.policy, cursor: p.cursor, change: { edits: p.edits, do: p.now, future: p.actions } })
      : await call<Run>('fork', { recipe, policy: shown.policy, at: p.at, actions: p.actions })
    const next: Shown = { run, origin: { kind: 'branch' }, policy: shown.policy, parent: shown }
    show(next)
    setTab('branch')
    setBranches((all) => [next, ...all.filter((b) => b.run.trace.digest !== run.trace.digest)].slice(0, 12))
    setSaid(`New branch. The first ${run.shared} events are identical to the parent, which is unchanged.`)
  })
  const name = (r: Run) => `Branch ${pointText(r.trace.recipe.parent!)} (${r.trace.digest.slice(0, 4)})`
  const relatives = shown?.run.trace.recipe.parent ? [
    ...(shown.parent ? [{ id: shown.parent.run.trace.digest, name: 'Parent', run: shown.parent.run, open: shown.parent }] : []),
    ...branches.filter((b) => b.policy === shown.policy && b.run.trace.digest !== shown.run.trace.digest && b.run.trace.recipe.parent!.digest === shown.run.trace.recipe.parent!.digest).map((b) => ({ id: b.run.trace.digest, name: name(b.run), run: b.run, open: b })),
  ] : []
  const body = () => ({ recipe: pairs!.full.review.recipe, baseline: pairs!.policy, candidate: pairs!.candidate, separate, reduce: !!pairs!.reduced, strategy: pairs!.reduced?.reduction?.strategy })
  const exportTest = (verify: boolean) => work(verify ? 'verify' : 'export', async () => {
    if (verify) {
      const r = await call<{ export: Exported; outcomes: TestRun[] }>('export/verify', { ...body(), name: testName })
      setExported({ made: r.export, runs: r.outcomes })
    } else {
      const made = await call<Exported>('export', { ...body(), name: testName })
      setExported({ made })
      const url = URL.createObjectURL(zip(made.files))
      Object.assign(document.createElement('a'), { href: url, download: `${made.slug}-regression.zip` }).click()
      setTimeout(() => URL.revokeObjectURL(url), 1000)
    }
  })
  /** The recorded pair is exported as it is. A live one is packed by the engine. */
  const makeCase = async (): Promise<Case> => {
    const p = pairs!
    if (mode === 'report') return recorded()
    if (p.origin.kind === 'recorded' && !p.reduced) return recorded()
    return call<Case>('case', body())
  }
  const saveCase = () => work('save', async () => download(`${testName}.case.json`, JSON.stringify(await makeCase())))
  const saveReport = () => work('save', async () => download(`${testName}-report.html`, await reportPage(await makeCase()), 'text/html'))
  const auditText = async (name: string, text: string) => {
    const r = await call<{ report: Report; file?: HistoryFile; case?: Case }>('audit', text)
    setAudited({ name, report: r.report, file: r.file })
    setOutside(undefined)
    setOpened(undefined)
    auditCase.current = r.case
    setView('audit')
  }
  const auditCase = useRef<Case>(undefined)

  /** A file that cannot be used must not leave an older answer standing below its error. */
  const attempt = (name: string, text: string, other: () => unknown) => openText(name, text, other).catch((e) => {
    setAudited(undefined)
    setOutside(undefined)
    setOpened((o) => (o?.view === 'audit' ? undefined : o))
    throw new Error(`${name}: ${e instanceof Error ? e.message : e}`)
  })
  const openFile = (f?: File) => f && work('open', async () => attempt(f.name, await f.text(), () => { throw new Error('This is not an AckFork case, run, recipe, history or evidence file.') }))
  const openText = async (name: string, text: string, other: () => unknown) => {
    let value: { schema?: string } | undefined
    try { value = JSON.parse(text) } catch { /* JSONL is not one JSON value */ }
    let schema = value?.schema ?? ''
    let v: Assured | undefined
    if (/^ackfork\.(sealed|case|external-evidence)\//.test(schema)) {
      v = await call<Assured>('verify', text)
      if (!v.consistent) throw new Error(`This file does not match its own records: ${v.discrepancies[0]}.`)
      if (schema.startsWith('ackfork.sealed/')) schema = (value = (value as { subject?: { schema?: string } }).subject)?.schema ?? ''
    }
    const known = (view: ViewName) => setOpened({ name, text, value: v!, view })
    if (schema.startsWith('ackfork.case/') && v) {
      openCase(value as Case, { kind: 'imported' })
      if ((value as Case).full) setView('compare')
      known((value as Case).full ? 'compare' : 'audit')
    } else if (schema.startsWith('ackfork.trace/')) {
      const run = await call<Run>('trace', text)
      show({ run, origin: { kind: 'imported' }, policy: run.trace.policy })
      setView('explore')
      setSaid(run.trace.schema === 'ackfork.trace/v1' ? 'Legacy run opened. Its digest covers events but not the policy name.' : 'Run opened. Its digest matches and it was judged again.')
    } else if (schema.startsWith('ackfork.recipe/')) {
      show({ run: await call<Run>('run', { recipe: value, policy: 'safe' }), origin: { kind: 'live' }, policy: 'safe' })
      setView('explore')
    } else if (schema.startsWith('ackfork.external-evidence/')) {
      setOutside({ name, value: await call<OutsideEvidence>('external', JSON.stringify(value)) })
      known('audit')
      setView('audit')
    } else if (/^\s*\{[^\n]*"ackfork\.history\//.test(text)) await auditText(name, text)
    else await other()
  }

  const trust = (key: string) => opened && work('open', async () => setOpened({ ...opened, value: await call<Assured>('assure', { file: opened.text, trust: key }) }))
  const assurance = opened?.view === view && <Assurance value={opened.value} name={opened.name} busy={!!busy} onTrust={trust} />

  const evidence = useMemo(() => shown && ({ run: shown.run, selected }), [shown, selected])
  const policies = info?.policies ?? []
  const o = shown?.origin
  const choice = o?.profile ? `g:${o.profile}` : o?.scenario ? `s:${o.scenario}` : ''
  const lab = mode !== 'report'

  const scenarioPicker = (value: string, seed: number | undefined, onPick: (x: { scenario?: string; profile?: string; seed?: number }) => void) => (
    <>
      <label className="select"><span>Scenario</span>
        <select value={value} disabled={!info || !!busy} onChange={(e) => onPick(e.target.value.startsWith('g:') ? { profile: e.target.value.slice(2), seed: seed ?? 1 } : { scenario: e.target.value.slice(2) })}>
          {!value && <option value="">Custom</option>}
          <optgroup label="Shipped">{(info?.scenarios ?? [{ name: 'last-seat' }]).map((s) => <option key={s.name} value={`s:${s.name}`}>{s.name.replaceAll('-', ' ')}</option>)}</optgroup>
          <optgroup label="Generated from a seed">{(info?.profiles ?? []).map((p) => <option key={p} value={`g:${p}`}>{p.replaceAll('-', ' ')}</option>)}</optgroup>
        </select>
      </label>
      {value.startsWith('g:') && <SeedField key={seed ?? 1} seed={seed ?? 1} disabled={!!busy} onSeed={(n) => onPick({ profile: value.slice(2), seed: n })} />}
    </>
  )
  const policyPicker = (name: string, value: string, onPick: (id: string) => void) => (
    <label className="select"><span>{name}</span>
      <select value={value} disabled={!info || !!busy} onChange={(e) => onPick(e.target.value)}>
        {(policies.length ? policies : [{ id: value, label: value, teaching: false }]).map((p) => <option key={p.id} value={p.id}>{p.label}{p.teaching ? ' (fault)' : ''}</option>)}
      </select>
    </label>
  )

  return (
    <>
      <button className="skip" onClick={() => document.getElementById('main')!.focus()}>Skip to Content</button>
      <header className="toolbar">
        <strong className="brand">AckFork</strong>
        <nav className="segmented" aria-label="Tasks">
          {(['explore', 'compare', 'audit'] as const).filter((v) => lab || (v === 'audit' ? !!audited : !!shown)).map((v) => (
            <button key={v} aria-current={view === v ? 'page' : undefined} title={titles[v]} onClick={() => { setPlaying(false); setView(v) }}>{v.charAt(0).toUpperCase() + v.slice(1)}</button>
          ))}
        </nav>
        <span className="origin" title={lab ? undefined : 'Recorded when the report was written'}>{lab ? (view === 'explore' && o ? badge(o, shown!.run) : view === 'compare' && pairs ? badge(pairs.origin) : view === 'audit' && (outside || audited) ? 'Imported evidence' : '') : 'Report · recorded evidence, read-only'}</span>
        <span className="grow" />
        {busy && busy !== 'start' && <span className="busy" role="status">{busy === 'engine' ? 'Loading engine…' : 'Working…'}</span>}
        {['review', 'reduce', 'verify'].includes(busy) && <button className="button" onClick={stop}>Stop</button>}
        {lab && <button className="button" onClick={() => file.current!.click()}><Icon name="open" />Open</button>}
        {lab && <input ref={file} type="file" className="sr" tabIndex={-1} accept=".json,.jsonl" aria-label="Open a case, run, recipe, history or evidence" onChange={(e) => { openFile(e.target.files?.[0]); e.target.value = '' }} />}
        {lab && view !== 'audit' && <button className="button copy-link" aria-label="Copy Link" title="Copy Link" disabled={!currentLink} onClick={copyLink}><Icon name="link" /><span>Copy Link</span></button>}
        <button className="icon-button" aria-label="Keyboard shortcuts" onClick={() => help.current!.showModal()}><Icon name="help" size={18} /></button>
      </header>

      {error && <div className="banner bad" role="alert"><span>{error}</span><button className="icon-button" aria-label="Dismiss" onClick={() => { setError(''); document.getElementById('main')!.focus({ preventScroll: true }) }}><Icon name="cross" /></button></div>}
      {said && <div className="banner" role="status"><span>{said}</span><button className="icon-button" aria-label="Dismiss" onClick={() => { setSaid(''); document.getElementById('main')!.focus({ preventScroll: true }) }}><Icon name="cross" /></button></div>}

      <main id="main" tabIndex={-1} className={view}>
        <p className="sr" role="status">{busy || view === 'audit' ? '' : view === 'compare' ? pairs && (decisions[deciding(pairs.full.review, pairs.reduced?.review).decision]?.title ?? '') : shown && headline(shown.run.trace, shown.run.side)}</p>
        {!shown && !audited && !error && <p className="hint loading" role="status">Loading the recorded example…</p>}

        {view === 'explore' && shown && trace && evidence && (
          <>
            <Story run={shown.run} selected={selected} onSelect={(s) => { setSelected(s); setTab('evidence') }}>
              {lab && shown.policy !== 'safe' && !trace.recipe.cuts && <button className="button prominent" disabled={!!busy && busy !== 'engine'} onClick={compareSafe}>Compare Safe Run</button>}
              {lab && shown.policy === 'safe' && !trace.recipe.cuts && <button className="button" disabled={!info || !!busy} onClick={() => runRecipe(trace.recipe, 'early', { ...shown.origin, kind: 'live' })}>Try Early Confirmation</button>}
              <button className="button" onClick={() => { setClock({ seq: 1, time: 0 }); setPlaying(true) }}><Icon name="play" />Replay from Start</button>
              {shown.parent && <button className="button" onClick={() => show(shown.parent!)}>Back to Parent</button>}
            </Story>
            <div className="workbench">
              <section className="surface" aria-label="Trace">
                <div className="bar">
                  {lab && scenarioPicker(choice, o?.seed, (x) => pick(x, shown.policy))}
                  {lab && policyPicker('Replies', shown.policy, (id) => runRecipe(trace.recipe, id, { ...shown.origin, kind: shown.origin.kind === 'branch' ? 'branch' : 'live' }))}
                  <span className="grow" />
                  <ViewOptions heartbeats={heartbeats} onHeartbeats={setHeartbeats} zoom={zoom} onZoom={setZoom} />
                </div>
                <Diagram run={shown.run} seq={clock.seq} time={clock.time} selected={selected} zoom={zoom} heartbeats={heartbeats} label="Trace" onSeek={(t) => { setPlaying(false); seek(t) }} onSelect={(s) => { setSelected(s); setTab('evidence') }} />
                <Transport trace={trace} clock={clock} playing={playing} speed={speed} landmarks={shown.run.side.landmarks} onPlay={play} onSpeed={setSpeed} onStep={step} onSeek={(t) => { setPlaying(false); seek(t) }} onJump={jump}>
                  <button className="button small" onClick={() => download(`${trace.recipe.name.replaceAll(' ', '-')}.trace.json`, JSON.stringify(trace))}><Icon name="save" size={14} />Save Run</button>
                </Transport>
              </section>
              <aside className="inspector">
                <Tabs label="Inspector" value={tab} onChange={setTab} tabs={[
                  { id: 'evidence', title: 'Evidence', body: <Evidence {...evidence} onJump={jump} /> },
                  { id: 'events', title: 'Events', body: <Events run={shown.run} seq={clock.seq} all={allEvents} onAll={setAllEvents} onJump={jump} /> },
                  ...(lab ? [{ id: 'change', title: 'Change', body: <Change run={shown.run} policy={shown.policy} seq={Math.max(1, clock.seq)} time={clock.time} still={!playing && !!info} busy={!info || !!busy} onJump={jump} onRun={branch} /> }] : []),
                  ...(lab && trace.recipe.parent ? [{ id: 'branch', title: 'Branch', body: <Branch key={trace.digest} run={shown.run} policy={shown.policy} relatives={relatives} onJump={jump} onOpen={(id) => { const r = relatives.find((x) => x.id === id); if (r) show(r.open) }} /> }] : []),
                  { id: 'checks', title: 'Checks', body: <Facts run={shown.run} /> },
                ]} />
              </aside>
            </div>
          </>
        )}

        {view === 'compare' && pairs && pair && (
          <>
            <div className="bar page">
              {lab && scenarioPicker(pairs.origin.profile ? `g:${pairs.origin.profile}` : pairs.origin.scenario ? `s:${pairs.origin.scenario}` : '', pairs.origin.seed, async (x) => {
                const recipe = x.profile ? await work('run', () => call<Recipe>('generate', { profile: x.profile, seed: x.seed })) : info?.scenarios.find((s) => s.name === x.scenario)
                if (recipe) await review(recipe, pairs.policy, pairs.candidate, { kind: 'live', ...x })
              })}
              {lab && policyPicker('Baseline', pairs.policy, (id) => review(pairs.full.review.recipe, id, pairs.candidate, { ...pairs.origin, kind: 'live' }))}
              {lab && policyPicker('Candidate', pairs.candidate, (id) => review(pairs.full.review.recipe, pairs.policy, id, { ...pairs.origin, kind: 'live' }))}
              {lab && mode === 'local' && <label className="check"><input type="checkbox" checked={separate} disabled={!info?.builds.length} onChange={(e) => setSeparate(e.target.checked)} /> Separate builds</label>}
              {lab && <button className="button" disabled={!info || !!busy} onClick={() => review(pairs.full.review.recipe, pairs.policy, pairs.candidate, { ...pairs.origin, kind: 'live' })}>Run Again</button>}
              <span className="grow" />
              <ViewOptions heartbeats={heartbeats} onHeartbeats={setHeartbeats} zoom={zoom} onZoom={setZoom} />
            </div>
            {assurance}
            <Compare pair={pair} full={pairs.full} reduced={pairs.reduced} origin={pairs.origin.kind === 'recorded' ? 'This is a recording. Run Again executes it here.' : ''} clock={clock} heartbeats={heartbeats} zoom={zoom} selected={pairSelected}
              onSelect={(i, s) => { setPairSelected((p) => (i ? [p[0], s] : [s, p[1]])); setSide('why') }} onSeek={(t) => { setPlaying(false); seek(t) }}
              aside={<Tabs label="Review" value={side} onChange={setSide} tabs={[
                { id: 'reduce', title: 'Minimize', body: <ReducePanel pair={pair.reduction ? pair : pairs.full} full={pairs.full.review.recipe} reduced={useReduced} busy={busy} names={info?.strategies ?? [strategy]} strategy={strategy} onStrategy={setStrategy} onReduce={lab && info ? minimize : undefined} onShow={(r) => { setUseReduced(r); const p = r ? pairs.reduced : pairs.full; const at = p?.review.baseline?.landmarks.contradiction ?? 0; if (p && at) { setClock({ seq: at, time: p.baseline.events[at - 1]!.at }); setPairSelected([p.review.baseline?.replies.find((x) => !x.supported)?.seen ?? 0, p.review.candidate ? (confirmations(p.review.candidate)[0]?.seen ?? 0) : 0]) } }} /> },
                { id: 'controls', title: 'Controls', body: <Controls pair={pair} /> },
                { id: 'export', title: 'Export', body: <ExportPanel name={testName} ok={deciding(pairs.full.review, pairs.reduced?.review).decision === 'fixed-on-this-case'} canVerify={!!info?.canVerify} readOnly={!lab || !info} busy={busy} made={exported?.made} runs={exported?.runs} onName={setTestName} onExport={() => exportTest(false)} onVerify={() => exportTest(true)} onCase={saveCase} onReport={lab ? saveReport : undefined} /> },
                { id: 'why', title: 'Evidence', body: <PairEvidence pair={pair} selected={pairSelected} onJump={jump} /> },
              ]} />} />
            <div className="dock"><Transport trace={pair.baseline} clock={clock} playing={playing} speed={speed} landmarks={pair.review.baseline?.landmarks ?? { unsupported: 0, contradiction: 0, agreed: 0 }} onPlay={play} onSpeed={setSpeed} onStep={step} onSeek={(t) => { setPlaying(false); seek(t) }} onJump={jump} /></div>
          </>
        )}

        {view === 'audit' && <Audit before={assurance} value={audited} busy={!!busy} onText={lab ? (name, text) => work('audit', () => attempt(name, text, () => auditText(name, text))) : undefined} onError={setError} onCase={lab ? () => auditCase.current && download('history.case.json', JSON.stringify(auditCase.current)) : undefined}>
          {outside && <Outside key={outside.value.evidence.runs[0]?.history} value={outside.value} name={outside.name} onError={setError} />}
        </Audit>}
      </main>

      <dialog ref={help} aria-labelledby="help-title" onClick={(e) => { if (e.target === e.currentTarget) e.currentTarget.close() }}>
        <h2 id="help-title">Keyboard Shortcuts</h2>
        <dl className="shortcuts">
          {[['Space', 'Play or pause'], ['← →', 'Previous or next event'], ['Shift ← →', 'Move 20 events'], ['Home, End', 'Start or end of the run'], ['1', 'First unsupported answer'], ['2', 'Contradiction'], ['3', 'Replicas agree']].map(([k, v]) => <div key={k}><dt><kbd>{k}</kbd></dt><dd>{v}</dd></div>)}
        </dl>
        <form method="dialog"><button className="button prominent">Done</button></form>
      </dialog>
    </>
  )
}

function PairEvidence({ pair, selected, onJump }: { pair: Pairing; selected: [number, number]; onJump: (seq: number) => void }) {
  const [side, setSide] = useState<0 | 1>(0)
  const s = side ? pair.review.candidate : pair.review.baseline
  if (!s) return <p className="hint">This version did not run.</p>
  return (
    <>
      <div className="segmented" role="radiogroup" aria-label="Version">
        <button role="radio" aria-checked={side === 0} onClick={() => setSide(0)}>Baseline</button>
        <button role="radio" aria-checked={side === 1} onClick={() => setSide(1)}>Candidate</button>
      </div>
      <Evidence run={{ trace: side ? pair.candidate : pair.baseline, side: s }} selected={selected[side]} onJump={(seq) => { const e = (side ? pair.candidate : pair.baseline).events[seq - 1]; if (e) onJump(side ? seqAt(pair.baseline, e.at) : seq) }} />
    </>
  )
}

function SeedField({ seed, disabled, onSeed }: { seed: number; disabled: boolean; onSeed: (n: number) => void }) {
  const [text, setText] = useState(String(seed))
  const send = () => { const n = Number(text); if (Number.isSafeInteger(n) && n >= 0 && n !== seed) onSeed(n); else setText(String(seed)) }
  return (
    <span className="select">
      <label htmlFor="seed">Seed</label>
      <input id="seed" name="seed" inputMode="numeric" autoComplete="off" value={text} disabled={disabled} onChange={(e) => setText(e.target.value)} onBlur={send} onKeyDown={(e) => { if (e.key === 'Enter') send() }} />
      <button className="icon-button" disabled={disabled} aria-label="Next seed" title="Next seed" onClick={() => { setText(String(seed + 1)); onSeed(seed + 1) }}><Icon name="forward" size={14} /></button>
    </span>
  )
}

function ViewOptions({ heartbeats, onHeartbeats, zoom, onZoom }: { heartbeats: boolean; onHeartbeats: (v: boolean) => void; zoom: number; onZoom: (z: number) => void }) {
  return (
    <>
      <label className="check"><input type="checkbox" checked={heartbeats} onChange={(e) => onHeartbeats(e.target.checked)} /> Heartbeats</label>
      <span className="zoom" role="group" aria-label="Zoom">
        <button className="icon-button" aria-label="Zoom out" disabled={zoom <= 1} onClick={() => onZoom(Math.max(1, zoom / 1.5))}><Icon name="minus" /></button>
        <output>{Math.round(zoom * 100)}%</output>
        <button className="icon-button" aria-label="Zoom in" disabled={zoom >= 10} onClick={() => onZoom(Math.min(11, zoom * 1.5))}><Icon name="plus" /></button>
      </span>
    </>
  )
}
