// Contract tests: what the views select must match what the engine recorded.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { chain, headline } from './text.ts'
import { causes, confirmations, divergence, indexTrace, seqAt, statesAt } from './trace.ts'
import type { Case } from './types.ts'
import { zip } from './zip.ts'

const c: Case = JSON.parse(readFileSync(new URL('../dist/examples/last-seat.case.json', import.meta.url), 'utf8'))
const early = { trace: c.full!.baseline, side: c.review!.baseline! }
const safe = { trace: c.full!.candidate, side: c.review!.candidate! }

test('the two confirmations come from the client history itself', () => {
  const seen = early.trace.history.rows.filter((r) => r.result === 'confirmed').map((r) => [r.owner, r.receipt])
  assert.deepEqual(confirmations(early.side).map((r) => [r.owner, r.receipt]), seen)
  assert.equal(seen.length, 2)
  assert.equal(headline(early.trace, early.side), 'Seat A17 was confirmed twice.')
  assert.match(headline(safe.trace, safe.side), /went to Kabir/)
})

test('an old file without a list of inputs still opens', () => {
  const t = structuredClone(early.trace)
  ;(t.recipe as { actions: unknown }).actions = null
  assert.equal(indexTrace(t, early.side).clients.length, indexTrace(early.trace, early.side).clients.length)
  assert.equal(headline(t, early.side), 'Seat A17 was confirmed twice.')
})

test('stored disks match an independent replay of persist events', () => {
  for (const r of early.side.replies.filter((x) => x.index)) {
    const has = statesAt(early.trace, r.sent).flatMap((s, i) => (s.durable >= r.index && s.log.some((l) => l.i === r.index && l.t === r.term) ? [i + 1] : []))
    assert.deepEqual(r.stored, has)
  }
})

test('evidence steps say no majority for the early receipt and follow real events', () => {
  const [first] = confirmations(early.side)
  const steps = chain(early.trace, first!)
  assert.deepEqual(steps.map((s) => s.state), ['yes', 'no', 'no', 'no', 'no'])
  assert.equal(early.trace.events[steps[0]!.seq - 1]!.kind, 'propose')
  assert.deepEqual(chain(safe.trace, confirmations(safe.side)[0]!).map((s) => s.state), ['yes', 'yes', 'yes', 'yes', 'yes'])
  const path = causes(early.trace, first!.seen).map((e) => e.kind)
  assert.deepEqual(path, ['input', 'request-sent', 'request-received', 'propose', 'reply-sent', 'reply-received'])
})

test('no message is drawn arriving before the trace says so', () => {
  const ix = indexTrace(early.trace, early.side)
  for (const l of ix.links) if (l.end) assert.ok(l.end.at >= l.send.at && l.end.msg!.id === l.send.msg!.id)
  assert.equal(ix.links.length, early.trace.events.filter((e) => e.kind === 'send').length)
  assert.deepEqual(ix.cuts.map((x) => [x.from, x.to]), [[200, 1100]])
})

test('cursor and divergence', () => {
  for (const t of [0, 199, 712, 5000]) assert.equal(seqAt(early.trace, t), early.trace.events.filter((e) => e.at <= t).length)
  const d = divergence(early.trace, safe.trace)
  assert.equal(early.trace.events[d - 1]!.kind, 'reply-sent')
  assert.deepEqual(early.trace.events.slice(0, d - 1), safe.trace.events.slice(0, d - 1))
  assert.equal(divergence(early.trace, early.trace), 0)
})

test('zip holds every byte', async () => {
  const b = Buffer.from(await zip({ 'a/x.txt': 'héllo', 'b.txt': '' }).arrayBuffer())
  assert.equal(b.readUInt32LE(0), 0x04034b50)
  assert.ok(b.includes('héllo') && b.includes('a/x.txt'))
  assert.equal(b.readUInt16LE(b.length - 12), 2)
})
