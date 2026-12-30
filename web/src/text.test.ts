import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { actionText, because, eventText, shell } from './text.ts'
import type { Event, Side, Trace } from './types.ts'

const source = (f: string) => readFileSync(new URL(`../../lab/${f}`, import.meta.url), 'utf8')

// A fault added to the lab must not reach the page as a bare engine word.
test('every input and event of the engine has its own words', () => {
  const rules = source('recipe.go').split('switch a.Kind {')[1]!.split('default:')[0]!
  const inputs = [...rules.matchAll(/^\t\tcase (.+):$/gm)].flatMap((m) => [...m[1]!.matchAll(/"([a-z-]+)"/g)].map((k) => k[1]!))
  assert.ok(inputs.includes('fail-disk') && inputs.length > 10, inputs.join())
  for (const kind of inputs) assert.notEqual(actionText({ kind, node: 1, from: 1, to: 2, client: 'asha' }), kind)

  const events = [...source('sim.go').matchAll(/Event\{Kind: "([a-z-]+)"/g)].map((m) => m[1]!)
  assert.ok(events.includes('write-lost') && events.length > 20, events.join())
  for (const kind of events) {
    const e = { seq: 1, at: 1, kind, node: 1, index: 1, client: 'asha', request: 'r', attempt: 'r#1', note: 'x', msg: { id: 'm', type: 'append', from: 1, to: 2, term: 1 }, out: { result: 'confirmed' } } as Event
    assert.notEqual(eventText(e), kind)
  }
})

test('a lucky run is never said to have waited', () => {
  const t = { recipe: { nodes: 3 }, events: [] } as unknown as Trace
  const side = (index: number, supported: boolean) => ({ contract: { contract: 'legal', findings: [], gaps: [] }, progress: { checks: [] }, landmarks: {}, replies: [{ supported, index, node: 1, stored: supported ? [1, 2] : [1], need: 2, result: 'confirmed', owner: 'asha', client: 'asha', seen: 1 }] }) as unknown as Side
  assert.match(because(t, side(2, false)), /Nobody was misled this time.*1 of 3 disks/)
  assert.match(because(t, side(0, false)), /Nobody was misled this time.*own memory/)
  assert.match(because(t, side(2, true)), /answered only after/)
})

test('commands fit the shell', () => {
  const c = 'ACKFORK_TARGET=safe go test -count=1 ./regress/cases/x'
  assert.equal(shell(c, false), c)
  assert.equal(shell(c, true), '$env:ACKFORK_TARGET="safe"; go test -count=1 ./regress/cases/x')
})
