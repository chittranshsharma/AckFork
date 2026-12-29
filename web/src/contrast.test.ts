// Every text color against every surface it sits on, in both appearances.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

const css = readFileSync(new URL('./styles.css', import.meta.url), 'utf8')
const block = (s: string) => Object.fromEntries([...s.matchAll(/--([\w-]+):\s*([^;]+);/g)].map((m) => [m[1]!, m[2]!]))
const light = block(css.slice(css.indexOf(':root {'), css.indexOf('@media')))
const dark = { ...light, ...block(css.slice(css.indexOf('@media (prefers-color-scheme: dark)'), css.indexOf('@media (prefers-contrast'))) }

type RGBA = [number, number, number, number]
const parse = (v: string): RGBA => {
  const h = /^#(..)(..)(..)$/.exec(v)
  if (h) return [parseInt(h[1]!, 16), parseInt(h[2]!, 16), parseInt(h[3]!, 16), 1]
  const n = v.match(/[\d.]+/g)!.map(Number)
  return [n[0]!, n[1]!, n[2]!, n[3] ?? 1]
}
const over = (f: RGBA, b: RGBA): RGBA => [0, 1, 2].map((i) => f[3] * f[i]! + (1 - f[3]) * b[i]!).concat(1) as RGBA
const lum = (c: RGBA) => [0, 1, 2].map((i) => { const v = c[i]! / 255; return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4 }).reduce((s, v, i) => s + v * [0.2126, 0.7152, 0.0722][i]!, 0)
const ratio = (a: RGBA, b: RGBA) => { const [x, y] = [lum(a), lum(b)]; return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05) }

const pairs: [string, string[]][] = [
  ['label', ['bg', 'cell', 'fill@cell', 'fill@bg', 'fill-strong@cell', 'segment']],
  ['label-2', ['bg', 'cell', 'fill@cell']],
  ['accent-text', ['bg', 'cell']],
  ['bad', ['cell', 'bg', 'bad-fill']], ['good', ['cell', 'bg', 'good-fill']], ['unsure', ['cell', 'unsure-fill']],
]
for (const [name, t] of Object.entries({ light, dark })) {
  test(`${name} text reaches 4.5:1`, () => {
    const color = (k: string): RGBA => { const [top, under] = k.split('@'); const c = parse(t[top!]!); return under ? over(c, parse(t[under]!)) : c }
    for (const [fg, on] of pairs) for (const bg of on) {
      const r = ratio(color(fg), color(bg))
      assert.ok(r >= 4.5, `${fg} on ${bg}: ${r.toFixed(2)}`)
    }
    assert.ok(ratio([255, 255, 255, 1], color('accent-fill')) >= 4.5, 'white on accent-fill')
  })
}
