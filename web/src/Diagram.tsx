import { memo, useEffect, useLayoutEffect, useMemo, useRef, useState, type PointerEvent } from 'react'
import { causes, indexTrace, nodeName, person, statesAt, type Index, type NodeState } from './trace.ts'
import { eventText, resultText } from './text.ts'
import type { Event, Run } from './types.ts'

const AXIS = 40
const PAD = 18

interface Size { client: number; node: number }
/** Lane heights follow the reader's text size, because the labels beside them do. */
const rem = () => parseFloat(getComputedStyle(document.documentElement).fontSize) / 16

/** Lanes use the height a tall window has to spare. */
function useRoom(clients: number, nodes: number, dense: boolean): Size {
  const [h, setH] = useState(innerHeight)
  useEffect(() => {
    const on = () => setH(innerHeight)
    addEventListener('resize', on)
    return () => removeEventListener('resize', on)
  }, [])
  const k = rem()
  const client = Math.round((dense ? 36 : 50) * k)
  const node = Math.round(dense ? 54 * k : Math.max(64 * k, Math.min(132, (h - 400 - clients * client) / nodes)))
  return useMemo(() => ({ client, node }), [client, node])
}

interface Props {
  run: Run
  seq: number
  time: number
  selected: number
  zoom: number
  heartbeats: boolean
  label: string
  dense?: boolean // two diagrams share the window
  onSeek: (tick: number) => void
  onSelect: (seq: number) => void
}

/** The main surface: clients and servers on lanes, time from left to right. */
export function Diagram(p: Props) {
  const box = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(900)
  useLayoutEffect(() => {
    const el = box.current!
    const watch = new ResizeObserver(([e]) => setWidth(Math.max(320, Math.floor(e!.contentRect.width))))
    watch.observe(el)
    return () => watch.disconnect()
  }, [])

  const ix = useMemo(() => indexTrace(p.run.trace, p.run.side), [p.run])
  const horizon = p.run.trace.recipe.horizon
  const size = useRoom(ix.clients.length, ix.nodes.length, !!p.dense)
  const plot = Math.max(640, width) * p.zoom
  const height = AXIS + ix.clients.length * size.client + ix.nodes.length * size.node + 6
  const x = (t: number) => PAD + (t / horizon) * (plot - PAD * 2)
  const states = useMemo(() => statesAt(p.run.trace, p.seq), [p.run, p.seq])

  // Keep the cursor in view when it moves by itself or from the keyboard.
  useLayoutEffect(() => {
    const el = box.current!
    const at = x(p.time)
    if (at < el.scrollLeft + 40 || at > el.scrollLeft + el.clientWidth - 40) el.scrollLeft = at - el.clientWidth / 2
    // eslint-disable-next-line
  }, [p.time, plot])

  const drag = useRef(false)
  const seek = (e: PointerEvent<SVGSVGElement>) => {
    const r = e.currentTarget.getBoundingClientRect()
    p.onSeek(Math.round(Math.min(horizon, Math.max(0, ((e.clientX - r.left - PAD) / (plot - PAD * 2)) * horizon))))
  }

  return (
    <div className="diagram" role="group" aria-label={p.label}>
      <div className="gutter">
        <div className="legend" style={{ height: AXIS }} aria-hidden="true"><i className="cell done" />committed <i className="cell" />not yet</div>
        {ix.clients.map((c) => (
          <div key={c} className="lane-name" style={{ height: size.client }}><strong>{person(c)}</strong><span>client</span></div>
        ))}
        {ix.nodes.map((n) => <NodeLabel key={n} n={n} s={states[n - 1]!} height={size.node} />)}
      </div>
      <div className="plot" ref={box} tabIndex={0} role="region" aria-label={`${p.label}, scrollable timeline`}>
        <svg
          width={plot} height={height} viewBox={`0 0 ${plot} ${height}`}
          onPointerDown={(e) => { if (e.button === 0 && !(e.target as Element).closest('[data-pick]')) { drag.current = true; e.currentTarget.setPointerCapture(e.pointerId); seek(e) } }}
          onPointerMove={(e) => { if (drag.current) seek(e) }}
          onPointerUp={() => { drag.current = false }}
          onPointerCancel={() => { drag.current = false }}
        >
          <Marks ix={ix} size={size} plot={plot} height={height} heartbeats={p.heartbeats} selected={p.selected} landmarks={p.run.side.landmarks} />
          <Ticks plot={plot} horizon={horizon} time={p.time} />
          <rect className="veil" x={x(p.time)} y={AXIS} width={Math.max(0, plot - x(p.time))} height={height - AXIS} pointerEvents="none" />
          <line className="cursor" x1={x(p.time)} x2={x(p.time)} y1={AXIS - 4} y2={height} pointerEvents="none" />
          <LaneLabels ix={ix} size={size} plot={plot} time={p.time} />
          <Answers ix={ix} size={size} plot={plot} seq={p.seq} selected={p.selected} onSelect={p.onSelect} />
          <g transform={`translate(${x(p.time)} 0)`} pointerEvents="none">
            <rect className="cursor-tag" x={tagCenter(x(p.time), plot) - x(p.time) - 26} y={AXIS - 22} width={52} height={18} rx={9} />
            <text className="cursor-text" x={tagCenter(x(p.time), plot) - x(p.time)} y={AXIS - 9}>{Math.round(p.time)}</text>
          </g>
        </svg>
      </div>
    </div>
  )
}

function NodeLabel({ n, s, height }: { n: number; s: NodeState; height: number }) {
  const role = !s.up ? 'Down' : s.role === 'leader' ? 'Believes it leads' : s.role === 'candidate' ? 'Asking for votes' : s.leader ? `Follows ${nodeName(s.leader)}` : 'No leader known'
  const cells = s.log.slice(-6)
  const committed = (i: number) => i <= s.commit
  return (
    <div className="lane-name node" style={{ height }}>
      <strong>{nodeName(n)}</strong><span>{role}<br /> term {s.term}</span>
      <div className="log" role="img" aria-label={`${nodeName(n)} log: ${s.log.length ? s.log.map((c) => `entry ${c.i} term ${c.t} ${c.b ?? c.k}, ${committed(c.i) ? 'committed' : 'not known to be committed'}`).join('; ') : 'empty'}${s.snap ? `, snapshot through ${s.snap}` : ''}`}>
        {s.snap > 0 && <i className="cell snap" title={`Snapshot through entry ${s.snap}`}>S</i>}
        {cells.map((c) => (
          <i key={c.i} className={`cell ${committed(c.i) ? 'done' : ''}`} title={`Entry ${c.i}, term ${c.t}: ${c.k === 'noop' ? 'empty' : `${c.k} ${c.r}`}. ${committed(c.i) ? 'Committed.' : 'Not known to be committed.'}`}>
            {c.k === 'reserve' ? person(c.b ?? '').charAt(0) : c.k === 'read' ? 'r' : '·'}
          </i>
        ))}
      </div>
    </div>
  )
}

interface MarksProps { ix: Index; size: Size; plot: number; height: number; heartbeats: boolean; selected: number; landmarks: Run['side']['landmarks'] }

const across = (plot: number, horizon: number) => (t: number) => Math.round((PAD + (t / horizon) * (plot - PAD * 2)) * 10) / 10
const laneOf = (ix: Index, size: Size) => ({
  clientY: (c: string) => AXIS + ix.clients.indexOf(c) * size.client + size.client / 2,
  nodeY: (n: number) => AXIS + ix.clients.length * size.client + (n - 1) * size.node + size.node / 2,
})

const stepOf = (plot: number, horizon: number) => [50, 100, 200, 500, 1000, 2000, 5000].find((s) => (s / horizon) * plot > 64) ?? 10000

/** Time labels make way for the cursor's own label. */
function Ticks({ plot, horizon, time }: { plot: number; horizon: number; time: number }) {
  const x = across(plot, horizon)
  const step = stepOf(plot, horizon)
  return Array.from({ length: Math.floor(horizon / step) + 1 }, (_, i) => i * step)
    .filter((t) => Math.abs(x(t) - x(time)) > 46 && Math.abs(x(t) - tagCenter(x(time), plot)) > 46)
    .map((t) => <text key={t} className="tick" x={x(t)} y={AXIS - 9} textAnchor={t === 0 ? 'start' : 'middle'}>{t}</text>)
}

/** The cursor's label stays inside the diagram at both ends. */
const tagCenter = (x: number, plot: number) => Math.min(plot - 28, Math.max(28, x))

/** Hands out label space along a lane, left to right. */
function spacer(plot: number) {
  const free = new Map<string, number>()
  return (lane: string, at: number, w: number) => {
    if (at < (free.get(lane) ?? 0) || at + w > plot) return false
    free.set(lane, at + w)
    return true
  }
}

/** Neighboring lanes that a split separates. */
const gaps = (ix: Index, c: Index['cuts'][number]) => {
  const group = (n: number) => c.groups.findIndex((g) => g.includes(n))
  return ix.nodes.slice(0, -1).filter((n) => group(n) !== group(n + 1))
}

/** Everything that does not move with the cursor. */
const Marks = memo(function Marks({ ix, size, plot, height, heartbeats, selected, landmarks }: MarksProps) {
  const { trace } = ix
  const horizon = trace.recipe.horizon
  const x = across(plot, horizon)
  const { clientY, nodeY } = laneOf(ix, size)
  const on = new Set(selected ? causes(trace, selected).map((e) => e.seq) : [])
  const step = stepOf(plot, horizon)
  const ev = (seq?: number) => (seq ? trace.events[seq - 1] : undefined)

  const fits = spacer(plot)
  const flags: [string, number, string][] = [
    ['Unsupported answer', landmarks.unsupported, 'bad'], ['Contradiction', landmarks.contradiction, 'bad'], ['Replicas agree', landmarks.agreed, 'calm'],
  ]
  return (
    <>
      <defs>
        <pattern id="hatch" width="7" height="7" patternUnits="userSpaceOnUse" patternTransform="rotate(45)"><line y2="7" className="hatch" /></pattern>
      </defs>
      {Array.from({ length: Math.floor(horizon / step) + 1 }, (_, i) => i * step).map((t) => (
        <g key={t}><line className="grid" x1={x(t)} x2={x(t)} y1={AXIS} y2={height} /></g>
      ))}

      {ix.cuts.map((c, i) => gaps(ix, c).map((n) => <rect key={`${i}-${n}`} x={x(c.from)} width={x(c.to) - x(c.from)} y={nodeY(n) + size.node / 2 - 7} height={14} rx={3} fill="url(#hatch)" />))}

      {ix.clients.map((c) => <line key={c} className="lane client" x1={x(0)} x2={x(horizon)} y1={clientY(c)} y2={clientY(c)} />)}
      {ix.spans.map((s, i) => <line key={i} className={`span ${s.role}`} x1={x(s.from)} x2={x(s.to)} y1={nodeY(s.node)} y2={nodeY(s.node)} />)}

      {ix.links.map(({ send, end, quiet }) => {
        const m = send.msg!
        const lit = on.has(send.seq)
        if ((quiet && !heartbeats && !lit) || !end) return null
        const lost = end.kind === 'drop'
        const [x1, y1, x2, y2] = [x(send.at), nodeY(m.from), x(end.at), nodeY(m.to)]
        // A blocked message stops at the split it could not cross.
        const wall = lost && end.note === 'blocked by the partition' ? size.node / 2 / Math.abs(y2 - y1) : 0.45
        const [ex, ey] = lost ? [x1 + (x2 - x1) * wall, y1 + (y2 - y1) * wall] : [x2, y2]
        return (
          <g key={send.seq} className={`link ${m.type.startsWith('vote') ? 'vote' : m.entries ? 'entries' : ''} ${lost ? 'lost' : ''} ${lit ? 'lit' : ''}`}>
            <line x1={x1} y1={y1} x2={ex} y2={ey} />
            {lost && <path d={`M${ex - 2.5} ${ey - 2.5}l5 5m0-5l-5 5`} />}
            <title>{eventText(send)}{lost ? `, ${end.note}` : ''}</title>
          </g>
        )
      })}

      {trace.events.map((e) => <Mark key={e.seq} e={e} x={x} nodeY={nodeY} clientY={clientY} ev={ev} lit={on.has(e.seq)} />)}

      {flags.map(([text, seq, tone]) => {
        const e = ev(seq)
        if (!e) return null
        const show = fits('flags', x(e.at) - 4, text.length * 5.9 + 10)
        return (
          <g key={text} className={`flag ${tone}`}>
            <line x1={x(e.at)} x2={x(e.at)} y1={12} y2={height} />
            {show && <text x={x(e.at) + 6} y={11}>{text}</text>}
          </g>
        )
      })}
    </>
  )
})

/** Drawn over the cursor and every line, so no label is ever crossed out. */
function LaneLabels({ ix, size, plot, time }: { ix: Index; size: Size; plot: number; time: number }) {
  const x = across(plot, ix.trace.recipe.horizon)
  const { nodeY } = laneOf(ix, size)
  const spans = ix.spans.map((s, i) => {
    const text = s.role === 'leader' ? `leads term ${s.term}` : s.role === 'down' ? 'down' : ''
    return text && x(s.to) - x(s.from) > 84 && <text key={`span-${i}`} className={`span-label ${s.role} ${s.from > time ? 'later' : ''}`} x={x(s.from) + 8} y={nodeY(s.node) - 8}>{text}</text>
  })
  const cuts = ix.cuts.map((c, i) => {
    const n = gaps(ix, c)[0]
    const text = `Network split, ${c.from} to ${c.to}`
    const w = text.length * 6 + 14
    if (!n || x(c.to) - x(c.from) < w + 8) return null
    return (
      <g key={i} transform={`translate(${x(c.from)} ${nodeY(n) + size.node / 2 - 9})`} className={`cut ${c.from > time ? 'later' : ''}`}>
        <rect width={w} height={18} rx={9} /><text x={w / 2} y={13}>{text}</text>
      </g>
    )
  })
  return <g pointerEvents="none">{spans}{cuts}</g>
}

interface AnswersProps { ix: Index; size: Size; plot: number; seq: number; selected: number; onSelect: (seq: number) => void }

/** What clients saw, drawn above the veil so the moment under the cursor stays sharp. */
function Answers({ ix, size, plot, seq, selected, onSelect }: AnswersProps) {
  const { trace } = ix
  const x = across(plot, trace.recipe.horizon)
  const { clientY } = laneOf(ix, size)
  const fits = spacer(plot)
  return (
    <>
      {trace.events.filter((e) => e.kind === 'reply-received' || e.kind === 'client-timeout').map((e) => {
        const [cx, cy] = [x(e.at), clientY(e.client!)]
        const r = e.kind === 'client-timeout' ? 'timeout' : e.out!.result
        const reply = ix.replies.get(e.seq)
        const minor = r === 'retry' || r === 'timeout'
        const words = r === 'confirmed' ? `Confirmed ${e.out!.receipt}` : resultText(r)
        const w = words.length * 6.4 + 18
        const text = (!minor || r === 'timeout') && fits(e.client!, cx, w)
        const bad = r === 'confirmed' && reply && !reply.supported
        const glyph = (
          <>
            {r === 'confirmed' ? <path className="glyph" d={ticket(cx, cy)} /> : <circle r={minor ? 4 : 6} cx={cx} cy={cy} />}
            {r === 'confirmed' && <path className="tick-mark" d={`M${cx - 3.5} ${cy + 0.3}l2.5 2.6 4.6-5.4`} />}
            {text && <text x={cx + 13} y={cy - 9}>{words}</text>}
          </>
        )
        return reply ? (
          <g key={e.seq} data-pick className={`answer ${r} ${bad ? 'unsupported' : ''} ${e.seq > seq ? 'later' : ''}`} role="button" tabIndex={0} aria-pressed={selected === e.seq}
            aria-label={`${person(e.client!)}, ${words}, at ${e.at}${bad ? ', without a majority' : ''}`}
            onClick={() => onSelect(e.seq)} onKeyDown={(k) => { if (k.key === 'Enter' || k.key === ' ') { k.preventDefault(); k.stopPropagation(); onSelect(e.seq) } }}>
            <rect className="hit" x={cx - 14} y={cy - 20} width={text ? w + 14 : 28} height={40} rx={8} />
            {selected === e.seq && <circle className="ring" cx={cx} cy={cy} r={13} />}
            {glyph}
          </g>
        ) : <g key={e.seq} className={`answer ${r} ${e.seq > seq ? 'later' : ''}`}>{glyph}<title>{eventText(e)}</title></g>
      })}
    </>
  )
}

const ticket = (x: number, y: number) => `M${x - 8.5} ${y - 6.5}h17a1.5 1.5 0 0 1 1.5 1.5v3a2 2 0 0 0 0 4v3a1.5 1.5 0 0 1-1.5 1.5h-17a1.5 1.5 0 0 1-1.5-1.5v-3a2 2 0 0 0 0-4v-3a1.5 1.5 0 0 1 1.5-1.5Z`

interface MarkProps { e: Event; x: (t: number) => number; nodeY: (n: number) => number; clientY: (c: string) => number; ev: (seq?: number) => Event | undefined; lit: boolean }

function Mark({ e, x, nodeY, clientY, ev, lit }: MarkProps) {
  const from = ev(e.cause)
  switch (e.kind) {
    case 'request-received':
      return <line className={`call ${lit ? 'lit' : ''}`} x1={x(from!.at)} y1={clientY(e.client!)} x2={x(e.at)} y2={nodeY(e.node!)} />
    case 'reply-received':
      return <line className={`call back ${lit ? 'lit' : ''}`} x1={x(from!.at)} y1={nodeY(from!.node!)} x2={x(e.at)} y2={clientY(e.client!)} />
    case 'reply-lost': {
      const [x1, y1, y2] = [x(e.at), nodeY(from!.node!), clientY(e.client!)]
      return <g className="call lost"><line x1={x1} y1={y1} x2={x1 + 3} y2={y1 + (y2 - y1) * 0.4} /><title>{eventText(e)}</title></g>
    }
    case 'request-sent':
      return <circle className="sent" cx={x(e.at)} cy={clientY(e.client!)} r={2.5} />
    case 'propose':
      return e.cmd?.kind === 'noop' ? null : <rect className={`entry ${lit ? 'lit' : ''}`} x={x(e.at) - 4.5} y={nodeY(e.node!) - 4.5} width={9} height={9} rx={2}><title>{eventText(e)}</title></rect>
    case 'commit':
      return e.quorum?.length ? <rect className={`entry committed ${lit ? 'lit' : ''}`} x={x(e.at) - 4.5} y={nodeY(e.node!) - 4.5} width={9} height={9} rx={2}><title>{eventText(e)}</title></rect> : null
    case 'crash':
      return <g className="crash"><path d={`M${x(e.at) - 5} ${nodeY(e.node!) - 5}l10 10m0-10l-10 10`} /><title>{eventText(e)}</title></g>
    case 'restore':
      return <g className="restore"><circle cx={x(e.at)} cy={nodeY(e.node!)} r={5} /><title>{eventText(e)}</title></g>
  }
  return null
}
