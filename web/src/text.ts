import type { Audit, Event, Parent, Pending, Reply, Review, Side, Trace } from './types.ts'
import { confirmations, nodeName, person, seat } from './trace.ts'

export { person }

const list = (names: string[]) => (names.length < 2 ? (names[0] ?? 'no one') : names.slice(0, -1).join(', ') + ' and ' + names.at(-1))
export const nodes = (ns: number[]) => list(ns.map(nodeName))

const results: Record<string, string> = {
  confirmed: 'Confirmed', occupied: 'Occupied', conflict: 'Refused, request ID already used', free: 'Seat is free', owned: 'Seat is taken',
  retry: 'Asked to retry', timeout: 'Gave up waiting', queued: 'Queued', pending: 'Still waiting', unresolved: 'No answer',
}
export const resultText = (r: string) => results[r] ?? r

const messages: Record<string, string> = { vote: 'vote request', 'vote-reply': 'vote', append: 'entries', 'append-reply': 'acknowledgment', snapshot: 'snapshot' }

/** Engine names such as "message 1>2#7", as people read them. */
const spelled = (s: string) => s.replace(/(\d+)>(\d+)#(\d+)/, (_, a, b, k) => `${k} from ${nodeName(+a)} to ${nodeName(+b)}`)

export function pendingText(p: Pending): string {
  const n = p.node ? nodeName(p.node) : ''
  const m = p.msg
  switch (p.kind) {
    case 'message': return `${nodeName(m!.from)} to ${nodeName(m!.to)}: ${m!.type === 'append' && !m!.entries ? 'heartbeat' : messages[m!.type]}${m!.entries ? ` (${m!.entries})` : ''}${p.id.endsWith(' copy') ? ', second copy' : ''}`
    case 'timer': return `${n}'s timer`
    case 'flush': return `${n}'s disk write`
    case 'call': return `Request ${p.id.slice(5)} to ${n}`
    case 'answer': return `${n}'s answer to ${p.request}: ${resultText(p.result ?? '').toLowerCase()}`
  }
  return p.id
}

/** Where a branch left its parent. */
export const pointText = (p: Parent) => (p.seq ? `${p.side} event ${p.seq}, tick ${p.at}` : `after tick ${p.at}`)

/** A reduced case can lose the evidence against a candidate, so the full one decides first. */
export const deciding = (full: Review, reduced?: Review) => (full.decision === 'fixed-on-this-case' && reduced ? reduced : full)

export function eventText(e: Event): string {
  const n = e.node ? nodeName(e.node) : ''
  const m = e.msg
  const who = e.client ? person(e.client) : ''
  const link = m ? `${nodeName(m.from)} to ${nodeName(m.to)}` : ''
  const kind = m?.type === 'append' && !m.entries ? 'heartbeat' : (messages[m?.type ?? ''] ?? '')
  switch (e.kind) {
    case 'send': return `${link}: ${kind} sent${m!.entries ? ` (${m!.entries})` : ''}`
    case 'deliver': return `${link}: ${kind} arrived${e.note ? ' again' : ''}`
    case 'drop': return m && m.from > 0 ? `${link}: ${kind} ${e.note}` : `${who}'s request to ${nodeName(m!.to)}: ${e.note}`
    case 'role': return e.note === 'leader' ? `${n} leads term ${e.term}, votes from ${nodes(e.quorum ?? [])}` : e.note === 'candidate' ? `${n} asks for votes in term ${e.term}` : `${n} steps back to follower`
    case 'propose': return e.cmd?.kind === 'noop' ? `${n} opens term ${e.term} with an empty entry` : `${n} adds ${e.request} to its own log at ${e.index}`
    case 'persist': return e.index ? `${n} has entry ${e.index} on disk` : `${n} has term ${e.term} on disk`
    case 'commit': return e.quorum?.length ? `${n} commits through entry ${e.index}, stored on ${nodes(e.quorum)}` : `${n} learns entry ${e.index} is committed`
    case 'apply': return e.out ? `${n} applies ${e.request}: ${resultText(e.out.result).toLowerCase()}` : `${n} applies the empty entry ${e.index}`
    case 'request-sent': return `${who} asks ${nodeName(m!.to)} to ${m!.type === 'read' ? 'read the seat' : 'reserve'} (${e.attempt})`
    case 'request-received': return `${n} receives ${e.attempt}`
    case 'reply-sent': return `${n} answers ${e.attempt}: ${resultText(e.out!.result).toLowerCase()}`
    case 'reply-received': return `${who} sees: ${resultText(e.out!.result)}${e.out!.receipt ? ` ${e.out!.receipt}` : ''}`
    case 'reply-lost': return `The answer to ${e.attempt} is lost on the way`
    case 'client-timeout': return `${who} gives up on ${e.attempt}. The outcome is unknown.`
    case 'still-waiting': return `${who} is still waiting for ${e.attempt} at the end`
    case 'partition': return `Network splits: ${e.note}`
    case 'heal': return 'Network heals'
    case 'crash': return `${n} stops: ${e.note}`
    case 'crash-armed': return `${n} will stop at the next boundary: ${e.note}`
    case 'crash-disarmed': return `${n} never reached that boundary`
    case 'start': return e.at ? `${n} restarts from disk` : `${n} starts`
    case 'compact': return `${n} folds its log into a snapshot at ${e.index}`
    case 'restore': return `${n} installs a snapshot up to ${e.index}`
    case 'fenced': return `${n} ignores a late callback for entry ${e.index}`
    case 'degrade': return `Network degrades: ${e.note}`
    case 'drop-replies': return `Answers from ${n} are lost until ${e.index}`
    case 'slow-replies': return `Answers from ${n} are slow until ${e.index}: ${e.note}`
    case 'disk-failing': return `${n}'s disk will refuse its next write`
    case 'write-lost': return `${n}'s disk refused a write, and ${n} went on as if it had worked`
    case 'lose': return `Message ${m!.id.replace('>', ' to ')} will be lost`
    case 'skipped': return `Input ${e.action} could not be applied: ${e.note}`
    case 'input': return `Input: ${e.action}`
    case 'edit': return `Changed by hand: ${spelled(e.note ?? '')}`
  }
  return e.kind
}

/** Engine text uses raw IDs. This shows people's names the way the rest of the page does. */
export const named = (text: string, t: { recipe: { actions: { client?: string; buyer?: string }[] } } | { rows: { client?: string; buyer?: string }[] }) => {
  const people = new Set(('recipe' in t ? (t.recipe.actions ?? []) : t.rows).flatMap((a) => [a.client, a.buyer]).filter((x) => x))
  return text.replace(/[A-Za-z]+/g, (w, i: number) => (people.has(w) && !/[-/#]/.test(text[i - 1] ?? '') ? person(w) : w))
}

/** One sentence on what clients experienced. */
export function headline(t: Trace, s: Side): string {
  const id = seat(t.recipe.resource)
  const bad = s.contract.findings.find((f) => f.breaks)
  const won = confirmations(s)
  if (bad?.rule === 'double-confirmation') return `Seat ${id} was confirmed twice.`
  if (bad?.rule === 'stale-read') return `Seat ${id} looked free after it was sold.`
  if (bad) return named(bad.text, t)
  if (s.progress.status === 'failed') return won.length ? `Seat ${id} went to ${person(won[0]!.owner)}, but not everyone got an answer.` : `Nobody got seat ${id}.`
  if (s.contract.contract !== 'legal') return `There is not enough evidence to judge seat ${id}.`
  return won.length ? `Seat ${id} went to ${person(won[0]!.owner)}. Everyone got a true answer.` : `Seat ${id} is still free.`
}

/** The evidence behind the headline, from recorded events only. */
export function because(t: Trace, s: Side): string {
  const bad = s.contract.findings.find((f) => f.breaks)
  const first = s.replies.find((r) => !r.supported)
  const total = t.recipe.nodes
  if (!bad && first) {
    const lucky = 'Nobody was misled this time.'
    if (first.index === 0) return `${lucky} But node ${nodeName(first.node)} answered from its own memory without asking the others.`
    return `${lucky} But node ${nodeName(first.node)} said yes with the claim on ${first.stored.length} of ${total} disks, before it was committed. A commit needs ${first.need}.`
  }
  if (!bad || !first) {
    const won = confirmations(s)[0]
    if (!won || s.contract.contract !== 'legal') return s.progress.checks.find((c) => !c.ok)?.text ?? s.contract.gaps[0]?.text ?? ''
    return `Node ${nodeName(won.node)} answered only after ${nodes(won.stored)} had the claim on disk and it was committed.`
  }
  if (first.index === 0) return `Node ${nodeName(first.node)} answered from its own memory without asking the others. ${named(bad.text, t)}`
  const parts = [`Node ${nodeName(first.node)} said yes to ${person(first.owner)} with the claim on ${first.stored.length} of ${total} disks. A commit needs ${first.need}.`]
  if (!first.committed) parts.push('That entry was never committed.')
  if (s.landmarks.agreed && t.converged) parts.push('The replicas agree in the end, so the final state hides it.')
  return parts.join(' ')
}

export interface Step { state: 'yes' | 'no' | 'late'; title: string; text: string; seq: number }

/** The five things that should happen before a client hears yes. */
export function chain(t: Trace, r: Reply): Step[] {
  const at = (seq: number) => t.events[seq - 1]?.at ?? 0
  const n = nodeName(r.node)
  if (r.index === 0) {
    return [
      { state: 'yes', title: 'Received', text: `${n} received the request.`, seq: r.sent },
      { state: 'no', title: 'Never proposed', text: `${n} answered from local memory. There is no log entry behind this answer.`, seq: r.sent },
      { state: r.supported ? 'yes' : 'no', title: r.supported ? 'Client informed' : 'Told the client anyway', text: `${person(r.client)} saw the answer at ${at(r.seen)}.`, seq: r.seen },
    ]
  }
  const steps: Step[] = [{ state: 'yes', title: 'Proposed', text: `${n} wrote entry ${r.index}, term ${r.term}, to its own log at ${at(r.proposed)}.`, seq: r.proposed }]
  steps.push({ state: r.stored.length >= r.need ? 'yes' : 'no', title: 'Replicated', text: `On disk at ${nodes(r.stored)} when the answer left. ${r.need} of ${t.recipe.nodes} are needed.`, seq: r.sent })
  if (!r.committed) steps.push({ state: 'no', title: 'Never committed', text: 'No leader ever committed this entry.', seq: r.sent })
  else if (r.supported) steps.push({ state: 'yes', title: 'Committed', text: `A majority had it at ${at(r.committed)}.`, seq: r.committed })
  else steps.push({ state: 'late', title: 'Committed too late', text: `Committed at ${at(r.committed)}, ${at(r.committed) - at(r.sent)} ticks after the answer left.`, seq: r.committed })
  steps.push(r.applied ? { state: 'yes', title: 'Applied', text: `${n} applied it at ${at(r.applied)}.`, seq: r.applied } : { state: 'no', title: 'Not applied', text: `${n} had not applied it when it answered.`, seq: r.sent })
  steps.push({ state: r.supported ? 'yes' : 'no', title: r.supported ? 'Client informed' : 'Told the client anyway', text: `${person(r.client)} saw “${resultText(r.result)}” at ${at(r.seen)}.`, seq: r.seen })
  return steps
}

export const decisions: Record<string, { title: string; tone: 'good' | 'bad' | 'unsure' }> = {
  'fixed-on-this-case': { title: 'Fixed on This Case', tone: 'good' },
  'both-legal': { title: 'No Fix Shown', tone: 'unsure' },
  'still-failing': { title: 'Still Failing', tone: 'bad' },
  'different-violation': { title: 'A Different Failure', tone: 'bad' },
  regressed: { title: 'Regressed', tone: 'bad' },
  stalled: { title: 'Stalled, Not Fixed', tone: 'bad' },
  'control-failed': { title: 'A Control Run Failed', tone: 'bad' },
  inconclusive: { title: 'Inconclusive', tone: 'unsure' },
  'not-comparable': { title: 'Not Comparable', tone: 'unsure' },
  'infrastructure-error': { title: 'A Version Did Not Run', tone: 'unsure' },
}

export const strategies: Record<string, { title: string; text: string; pair: boolean }> = {
  hybrid: { title: 'Hybrid', text: 'Guesses with cheap checks, then checks everything again in full.', pair: true },
  paired: { title: 'Paired', text: 'Checks both versions and every control run at each step.', pair: true },
  'recovery-aware': { title: 'Baseline, faults must end', text: 'Never runs the candidate, so it can lose the evidence for or against it.', pair: false },
  'baseline-only': { title: 'Baseline only', text: 'Never runs the candidate, so it can lose the evidence for or against it.', pair: false },
}

export const levels: Record<string, string> = { integrity: 'Records', replay: 'Replay', reduction: 'Reduction log', rebuild: 'Binaries', rerun: 'Fresh runs', publisher: 'Publisher' }
export const levelWords: Record<string, { word: string; tone: 'good' | 'bad' | 'unsure' }> = {
  intact: { word: 'Intact', tone: 'good' }, unsealed: { word: 'Not sealed', tone: 'unsure' }, altered: { word: 'Altered', tone: 'bad' }, unreadable: { word: 'Not readable', tone: 'bad' },
  agreed: { word: 'Agrees', tone: 'good' }, mismatch: { word: 'Differs', tone: 'bad' }, 'not-run': { word: 'Not checked', tone: 'unsure' }, 'not-applicable': { word: 'Does not apply', tone: 'unsure' },
  unavailable: { word: 'Not possible here', tone: 'unsure' }, unverifiable: { word: 'Cannot tell', tone: 'unsure' },
  unsigned: { word: 'Not signed', tone: 'unsure' }, 'unknown-signer': { word: 'Unknown signer', tone: 'unsure' }, 'wrong-signer': { word: 'Another signer', tone: 'bad' },
  'invalid-signature': { word: 'Invalid signature', tone: 'bad' }, authenticated: { word: 'Signed by your key', tone: 'good' },
}

export const outsideTitles: Record<string, { title: string; tone: 'good' | 'bad' | 'unsure' }> = {
  'held-on-this-schedule': { title: 'Held on This Schedule', tone: 'good' },
  'candidate-broke': { title: 'The Candidate Breaks the Contract', tone: 'bad' },
  'candidate-silent': { title: 'The Candidate Left a Request Unanswered', tone: 'bad' },
  'baseline-did-not-fail': { title: 'The Baseline Did Not Fail', tone: 'unsure' },
  flaky: { title: 'The Baseline Fails Only Sometimes', tone: 'unsure' },
  inconclusive: { title: 'Inconclusive', tone: 'unsure' },
}

export const auditTitle = (a: Audit): { title: string; tone: 'good' | 'bad' | 'unsure' } => {
  switch (a.status) {
    case 'legal': return { title: 'This Recording Keeps the Contract', tone: 'good' }
    case 'violation': return { title: 'This Recording Breaks the Contract', tone: 'bad' }
    case 'inconclusive': return { title: 'Not Enough Evidence', tone: 'unsure' }
    case 'unsupported': return { title: 'This Contract Is Not Supported', tone: 'unsure' }
    case 'invalid': return { title: 'This File Cannot Be Read', tone: 'unsure' }
  }
  return { title: 'The Audit Did Not Finish', tone: 'unsure' }
}

export const actionText = (a: { kind: string; node?: number; client?: string; op?: string; groups?: number[][]; from?: number; to?: number; nth?: number; point?: string }) => {
  const n = a.node ? nodeName(a.node) : ''
  switch (a.kind) {
    case 'request': return a.op === 'read' ? `${person(a.client ?? '')} reads from ${n}` : `${person(a.client ?? '')} claims at ${n}`
    case 'partition': return `Split ${(a.groups ?? []).map((g) => g.map(nodeName).join('')).join(' | ')}`
    case 'heal': return 'Heal network'
    case 'crash': return `Stop ${n}${a.point ? ` ${a.point}` : ''}`
    case 'restart': return `Restart ${n}`
    case 'campaign': return `${n} starts an election`
    case 'compact': return `Snapshot ${n}`
    case 'lose': return `Lose message ${a.nth} from ${nodeName(a.from ?? 0)} to ${nodeName(a.to ?? 0)}`
    case 'drop-replies': return `Lose answers from ${n}`
    case 'degrade': return 'Degrade network'
    case 'fail-disk': return `Refuse the next disk write of ${n}`
    case 'reboot': return `Restart ${n} without a pause`
    case 'slow-replies': return `Slow down answers from ${n}`
  }
  return a.kind
}

/** A command as the shell on this computer takes it. The engine writes it for a POSIX shell. */
export function shell(command: string, windows: boolean): string {
  return windows ? command.replace(/^(\w+)=(\S+) /, '$$env:$1="$2"; ') : command
}
