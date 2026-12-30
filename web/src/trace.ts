import type { Cell, Event, Reply, Side, Trace, View } from './types.ts'

export const nodeName = (n: number) => String.fromCharCode(64 + n)
export const person = (s: string) => s.charAt(0).toUpperCase() + s.slice(1)
export const seat = (resource: string) => resource.slice(resource.lastIndexOf('/') + 1)

export interface NodeState extends View { log: Cell[] }
export interface Span { node: number; from: number; to: number; role: string; term: number }
export interface Link { send: Event; end?: Event; dup?: Event; quiet: boolean }

/** Everything the views need, computed once per trace. */
export interface Index {
  trace: Trace
  clients: string[]
  nodes: number[]
  links: Link[]
  spans: Span[]
  cuts: { from: number; to: number; groups: number[][] }[]
  replies: Map<number, Reply>
}

const downView: NodeState = { up: false, role: 'follower', term: 0, vote: 0, leader: 0, commit: 0, applied: 0, snap: 0, durable: 0, owner: '', log: [] }

export function indexTrace(trace: Trace, side: Side): Index {
  const { events, recipe } = trace
  const clients: string[] = []
  const nodes = Array.from({ length: recipe.nodes }, (_, i) => i + 1)
  const links = new Map<number, Link>()
  const spans: Span[] = []
  const open = new Map<number, Span>()
  const cuts: Index['cuts'] = []
  const actions = new Map([...(recipe.actions ?? []), ...(recipe.cuts ?? []).flatMap((c) => c.do ?? [])].map((a) => [a.id, a]))
  for (const e of events) {
    if (e.client && !clients.includes(e.client)) clients.push(e.client)
    if (e.kind === 'send') {
      // Heartbeats and their answers repeat all the time and rarely explain anything.
      const m = e.msg!
      links.set(e.seq, { send: e, quiet: (m.type === 'append' && !m.entries) || m.type === 'append-reply' })
    } else if ((e.kind === 'deliver' || e.kind === 'drop') && e.cause) {
      const l = links.get(e.cause)
      if (l?.end) l.dup = e
      else if (l) l.end = e
    }
    if (e.view && e.node) {
      const role = e.view.up ? e.view.role : 'down'
      const cur = open.get(e.node)
      if (!cur || cur.role !== role || cur.term !== e.view.term) {
        if (cur) cur.to = e.at
        const s = { node: e.node, from: e.at, to: recipe.horizon, role, term: e.view.term }
        open.set(e.node, s)
        spans.push(s)
      }
    }
    const last = cuts.at(-1)
    if ((e.kind === 'partition' || e.kind === 'heal') && last && last.to === recipe.horizon) last.to = e.at
    if (e.kind === 'partition') cuts.push({ from: e.at, to: recipe.horizon, groups: actions.get(e.action!)?.groups ?? [] })
  }
  return { trace, clients, nodes, links: [...links.values()], spans, cuts, replies: new Map(side.replies.map((r) => [r.seen, r])) }
}

/** What each node knew right after event seq. */
export function statesAt(trace: Trace, seq: number): NodeState[] {
  const out = Array.from({ length: trace.recipe.nodes }, () => downView)
  for (const e of trace.events) {
    if (e.seq > seq) break
    if (e.view && e.node) {
      const before = out[e.node - 1]!
      out[e.node - 1] = { ...e.view, log: e.view.log ?? before.log }
    }
  }
  return out
}

/** The last event at or before a tick. */
export function seqAt(trace: Trace, tick: number): number {
  let lo = 0
  let hi = trace.events.length
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (trace.events[mid]!.at <= tick) lo = mid + 1
    else hi = mid
  }
  return lo
}

/** The first event where two runs of the same inputs part ways, or 0. */
export function divergence(a: Trace, b: Trace): number {
  const n = Math.min(a.events.length, b.events.length)
  for (let i = 0; i < n; i++) if (JSON.stringify(a.events[i]) !== JSON.stringify(b.events[i])) return i + 1
  return a.events.length === b.events.length ? 0 : n + 1
}

/** Confirmations clients saw, in order. */
export const confirmations = (side: Side) => side.replies.filter((r) => r.result === 'confirmed')

/** Every event that led to this one, oldest first. */
export function causes(trace: Trace, seq: number): Event[] {
  const out: Event[] = []
  for (let e = trace.events[seq - 1]; e; e = e.cause ? trace.events[e.cause - 1] : undefined) out.unshift(e)
  return out
}
