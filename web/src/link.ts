import type { Recipe } from './types.ts'

/** What a shared link restores. Recipes that are not shipped travel inside the link. */
export interface Link { view: 'explore' | 'compare' | 'audit'; scenario?: string; profile?: string; seed?: number; policy?: string; candidate?: string; recipe?: Recipe; event?: number; selected?: number }

const pipe = async (b: Uint8Array<ArrayBuffer>, s: CompressionStream | DecompressionStream) => new Uint8Array(await new Response(new Blob([b]).stream().pipeThrough(s)).arrayBuffer())

export async function encodeRecipe(r: Recipe): Promise<string> {
  const b = await pipe(new TextEncoder().encode(JSON.stringify(r)), new CompressionStream('deflate-raw'))
  return btoa(String.fromCharCode(...b)).replaceAll('+', '-').replaceAll('/', '_').replaceAll('=', '')
}

export async function decodeRecipe(s: string): Promise<Recipe> {
  if (s.length > 60_000) throw new Error('too long')
  const raw = Uint8Array.from(atob(s.replaceAll('-', '+').replaceAll('_', '/')), (c) => c.charCodeAt(0))
  return JSON.parse(new TextDecoder().decode(await pipe(raw, new DecompressionStream('deflate-raw'))))
}

const views = ['explore', 'compare', 'audit'] as const

export async function parseLink(hash: string): Promise<Link> {
  const q = new URLSearchParams(hash.replace(/^#/, ''))
  const num = (k: string) => (q.has(k) && Number.isSafeInteger(Number(q.get(k))) ? Number(q.get(k)) : undefined)
  const text = (k: string) => q.get(k) ?? undefined
  return {
    view: views.find((v) => v === q.get('view')) ?? 'explore', scenario: text('scenario'), profile: text('profile'), seed: num('seed'), policy: text('policy'), candidate: text('candidate'),
    recipe: q.has('recipe') ? await decodeRecipe(q.get('recipe')!) : undefined, event: num('event'), selected: num('selected'),
  }
}

export async function formatLink(l: Link): Promise<string> {
  const q = new URLSearchParams({ view: l.view })
  if (l.view !== 'audit') {
    if (l.recipe) q.set('recipe', await encodeRecipe(l.recipe))
    for (const k of ['scenario', 'profile', 'seed', 'policy', 'candidate', 'event', 'selected'] as const) if (l[k] !== undefined && l[k] !== 0) q.set(k, String(l[k]))
  }
  return '#' + q
}
