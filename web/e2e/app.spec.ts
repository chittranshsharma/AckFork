import AxeBuilder from '@axe-core/playwright'
import { expect, test, type Page } from '@playwright/test'
import { execFileSync } from 'node:child_process'
import { generateKeyPairSync, type KeyObject } from 'node:crypto'
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'
import type { Case, Recipe, Trace } from '../src/types.ts'

const local = 'http://127.0.0.1:7118/'
const site = 'http://127.0.0.1:7119/'
const tmp = mkdtempSync(join(tmpdir(), 'ackfork-e2e-'))
process.on('exit', () => rmSync(tmp, { recursive: true, force: true }))

// Any console error or uncaught exception fails the test that caused it.
const problems: string[] = []
test.beforeEach(({ page }) => {
  problems.length = 0
  page.on('console', (m) => { if (m.type() === 'error') problems.push(m.text()) })
  page.on('pageerror', (e) => problems.push(e.message))
})
test.afterEach(() => expect(problems).toEqual([]))

const ready = async (page: Page, url: string) => {
  await page.goto(url)
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
  await expect(page.getByText('Loading engine…')).toHaveCount(0)
}
const saved = async (page: Page, button: string) => {
  const [d] = await Promise.all([page.waitForEvent('download'), page.getByRole('button', { name: button, exact: true }).click()])
  const path = join(tmp, d.suggestedFilename())
  await d.saveAs(path)
  return path
}
const open = (page: Page, path: string) => page.getByLabel('Open a case, run, recipe, history or evidence').setInputFiles(path)
const story = (page: Page) => page.getByRole('region', { name: /^Seat A17/ })

for (const [name, base] of [['local server', local], ['static site', site]] as const) {
  test.describe(name, () => {
    test('opens on two receipts for one seat', async ({ page }) => {
      await ready(page, base)
      await expect(page.getByRole('heading', { level: 1 })).toHaveText('Seat A17 was confirmed twice.')
      await expect(page.getByText('Recorded example · early confirmation enabled')).toBeVisible()
      await expect(story(page).getByRole('button', { name: /A17.*Asha.*Confirmed/ })).toContainText('Needed 2')
      await expect(story(page).getByRole('button', { name: /A17.*Kabir.*Confirmed/ })).toBeVisible()
      for (const el of [page.getByRole('button', { name: 'Compare Safe Run' }), page.getByLabel('Playback'), page.getByRole('region', { name: 'Trace, scrollable timeline' })]) await expect(el).toBeInViewport({ ratio: 1 })
    })

    test('a receipt leads to the evidence in the saved trace', async ({ page }) => {
      await ready(page, base)
      const trace: Trace = JSON.parse(readFileSync(await saved(page, 'Save Run'), 'utf8'))
      const answer = trace.events.find((e) => e.kind === 'reply-received' && e.out?.owner === 'asha')!
      const sent = trace.events[answer.cause! - 1]!
      expect(sent.stored).toEqual([1])
      expect(trace.events.some((e) => e.kind === 'commit' && e.quorum && e.term === sent.term && e.index! >= sent.index!)).toBe(false)
      await story(page).getByRole('button', { name: /Asha/ }).click()
      const panel = page.getByRole('tabpanel')
      await expect(panel).toContainText(`Asha saw “Confirmed” at ${answer.at}.`)
      await expect(panel).toContainText('On disk at A when the answer left. 2 of 3 are needed.')
      await expect(panel).toContainText('No leader ever committed this entry.')
      await panel.getByRole('button', { name: /Proposed/ }).click()
      await expect(page.getByLabel('Time in ticks')).toHaveAttribute('aria-valuetext', new RegExp(`^Tick ${sent.at}, event`))
    })

    test('keyboard playback, landmarks and shortcuts', async ({ page }) => {
      await ready(page, base)
      const where = page.getByLabel('Time in ticks')
      await page.keyboard.press('Home')
      await expect(where).toHaveAttribute('aria-valuetext', /event 1 of/)
      await page.keyboard.press('ArrowRight')
      await expect(where).toHaveAttribute('aria-valuetext', /event 2 of/)
      await page.keyboard.press('Space')
      await expect(page.getByRole('button', { name: 'Pause' })).toBeVisible()
      await expect.poll(async () => Number(await where.inputValue())).toBeGreaterThan(60)
      await page.keyboard.press('Space')
      const held = await where.inputValue()
      await page.waitForTimeout(150)
      expect(await where.inputValue()).toBe(held)
      await page.keyboard.press('1')
      await expect(where).toHaveAttribute('aria-valuetext', /^Tick 242,/)
      await page.keyboard.press('2')
      await expect(where).toHaveAttribute('aria-valuetext', /^Tick 712,/)
      await page.keyboard.press('Shift+?')
      await expect(page.getByRole('dialog', { name: 'Keyboard Shortcuts' })).toBeVisible()
      await page.keyboard.press('Escape')
      await expect(page.getByRole('dialog')).toHaveCount(0)
    })

    test('a branch changes the outcome and leaves its parent alone', async ({ page }) => {
      await ready(page, base)
      const parent: Trace = JSON.parse(readFileSync(await saved(page, 'Save Run'), 'utf8'))
      await page.getByLabel('Time in ticks').fill('300')
      await page.getByRole('tab', { name: 'Change' }).click()
      await page.getByRole('button', { name: 'Heal', exact: true }).click()
      await page.getByRole('button', { name: 'Remove: Heal network' }).last().click()
      await expect(page.locator(':focus')).toHaveAttribute('aria-label', /^Remove: /) // the keyboard goes on from here
      await page.getByRole('button', { name: 'Run Branch' }).click()
      await expect(page.getByRole('heading', { level: 1 })).toHaveText('Seat A17 went to Asha. Everyone got a true answer.')
      await expect(page.getByText(/^Branch after tick 300/)).toBeVisible()
      const child: Trace = JSON.parse(readFileSync(await saved(page, 'Save Run'), 'utf8'))
      expect(child.recipe.parent).toEqual({ digest: parent.digest, at: 300 })
      expect(child.recipe.schema).toBe('ackfork.recipe/v1')
      const n = parent.events.filter((e) => e.at <= 300).length
      expect(child.events.slice(0, n)).toEqual(parent.events.slice(0, n))
      // The branch travels inside its link.
      await expect.poll(() => page.url()).toContain('recipe=')
      await page.reload()
      await expect(page.getByRole('heading', { level: 1 })).toHaveText('Seat A17 went to Asha. Everyone got a true answer.')
      await ready(page, base + '#view=explore')
      await expect(page.getByText('Recorded example · early confirmation enabled')).toBeVisible()
      const again: Trace = JSON.parse(readFileSync(await saved(page, 'Save Run'), 'utf8'))
      expect(again.digest).toBe(parent.digest)
    })

    test('two futures from neighboring events of one tick', async ({ page }) => {
      await ready(page, base)
      await open(page, '../lab/testdata/same-tick.recipe.json')
      await expect(page.getByRole('heading', { level: 1 })).toHaveText('Seat A17 went to Asha. Everyone got a true answer.')
      const parent: Trace = JSON.parse(readFileSync(await saved(page, 'Save Run'), 'utf8'))
      const proposed = parent.events.find((e) => e.kind === 'propose' && e.request === 'req-asha')!
      const first = parent.events.find((e) => e.seq > proposed.seq && e.kind === 'send' && e.msg!.entries === 1)!
      const second = parent.events[first.seq]!
      expect([second.at, second.kind]).toEqual([first.at, 'send'])

      // Stop the leader between its two sends, then after both. Only the event tells these points apart.
      const panel = page.getByRole('tabpanel')
      const arrived: number[] = []
      for (const e of [first, second]) {
        await page.getByRole('tab', { name: 'Change' }).click()
        await page.getByLabel('Time in ticks').fill(String(first.at - 1))
        await page.locator('main').focus()
        const now = async () => Number(/event (\d+) of/.exec((await page.getByLabel('Time in ticks').getAttribute('aria-valuetext'))!)![1])
        for (let i = await now(); i < e.seq; i++) await page.keyboard.press('ArrowRight')
        await expect(panel.getByRole('heading', { name: `Event ${e.seq}, Tick ${e.at}` })).toBeVisible()
        await page.getByRole('radio', { name: 'Right Here' }).click()
        await page.getByRole('button', { name: 'Stop A', exact: true }).click()
        await page.getByRole('button', { name: 'Run Branch' }).click()
        await expect(panel.getByRole('heading', { name: `Branched after event ${e.seq}, tick ${e.at}` })).toBeVisible()
        await expect(panel).toContainText(`The first ${e.seq} events are identical.`)
        const child: Trace = JSON.parse(readFileSync(await saved(page, 'Save Run'), 'utf8'))
        expect(child.events.slice(0, e.seq)).toEqual(parent.events.slice(0, e.seq))
        arrived.push(child.events.filter((x) => x.seq > e.seq && x.kind === 'deliver' && x.msg!.from === 1 && x.msg!.entries === 1).length)
        if (e === first) await page.getByRole('button', { name: 'Back to Parent' }).click()
      }
      expect(arrived).toEqual([1, 2])
      await expect(panel).toContainText('Continued from a checkpoint in memory.')

      // The two branches against each other.
      await panel.getByLabel('Compare with').selectOption({ index: 1 })
      await expect(panel).toContainText(`The first ${first.seq} events are identical.`)
      await panel.getByRole('button', { name: /^Open Branch after event/ }).click()
      await expect(panel.getByRole('heading', { name: `Branched after event ${first.seq}, tick ${first.at}` })).toBeVisible()
      await page.getByRole('button', { name: 'Back to Parent' }).click()
      const again: Trace = JSON.parse(readFileSync(await saved(page, 'Save Run'), 'utf8'))
      expect(again).toEqual(parent)
    })

    test('holds one packet, and says so where a step cannot be split', async ({ page }) => {
      await ready(page, base)
      await page.keyboard.press('1')
      await page.getByRole('tab', { name: 'Change' }).click()
      const panel = page.getByRole('tabpanel')
      await expect(panel.getByRole('heading', { name: 'Under Way Right Now' })).toBeVisible()
      await panel.locator('summary').click()
      const item = panel.getByRole('combobox').first()
      const label = (await item.getAttribute('aria-label'))!
      await item.selectOption('hold')
      await panel.getByLabel(`New tick for ${label}`).first().fill('420')
      await panel.getByLabel(`New tick for ${label}`).first().press('Tab')
      await page.getByRole('button', { name: 'Run Branch' }).click()
      await expect(panel).toContainText(/Changed by Hand.*held until 420/)
      // The branch travels inside its link and runs again from nothing.
      await expect.poll(() => page.url()).toContain('recipe=')
      const child: Trace = JSON.parse(readFileSync(await saved(page, 'Save Run'), 'utf8'))
      await page.reload()
      await expect(page.getByText(/^Branch after event/)).toBeVisible()
      expect((JSON.parse(readFileSync(await saved(page, 'Save Run'), 'utf8')) as Trace).digest).toBe(child.digest)

      await ready(page, base + '#view=explore')
      await page.keyboard.press('Home')
      await page.getByRole('tab', { name: 'Change' }).click()
      await expect(panel).toContainText('All nodes start together.')
      await expect(page.getByRole('button', { name: 'Run Branch' })).toHaveCount(0)
      await panel.getByRole('button', { name: /^After Event/ }).click()
      await expect(page.getByRole('button', { name: 'Run Branch' })).toBeVisible()
    })

    test('compares, minimizes a generated failure, saves and reopens the case', async ({ page }) => {
      await ready(page, base)
      await page.getByRole('button', { name: 'Compare Safe Run' }).click()
      await expect(page.getByRole('heading', { level: 1 })).toHaveText('Fixed on This Case')
      await expect(page.getByRole('row', { name: /Client contract/ })).toContainText(/Broken.*Kept/)
      await expect(page.getByText('First difference at 237.')).toBeVisible()

      await page.getByLabel('Scenario').selectOption('g:mixed')
      await expect(page.getByLabel('Seed', { exact: true })).toHaveValue('1')
      await page.getByLabel('Seed', { exact: true }).fill('5')
      await page.keyboard.press('Enter')
      await expect.poll(() => page.url()).toContain('seed=5')
      await expect(page.getByRole('heading', { level: 1 })).toHaveText('Fixed on This Case')
      await page.getByRole('tabpanel').getByRole('button', { name: 'Minimize' }).click()
      await expect(page.getByRole('tabpanel')).toContainText(/\d+ Inputs(, None Can Go Alone| to \d+)/)
      await page.getByRole('radio', { name: 'Reduced Case' }).click()
      await expect(page.getByRole('heading', { level: 1 })).toHaveText('Fixed on This Case')

      await page.getByRole('tab', { name: 'Export' }).click()
      const path = await saved(page, 'Case File')
      const c: Case = JSON.parse(readFileSync(path, 'utf8'))
      expect(c.reduction!.reduced.actions.length).toBeLessThan(c.reduction!.original.actions.length)
      expect(c.reducedReview!.separate).toBe(base === local)
      await open(page, path)
      await expect(page.getByText(/4 runs gave the same events, one by one/)).toBeVisible()

      const zip = await saved(page, 'Export Go Test').catch(async () => { await page.getByRole('tab', { name: 'Export' }).click(); return saved(page, 'Export Go Test') })
      expect(readFileSync(zip).includes('func TestRegression')).toBe(true)

      c.full!.baseline.history.rows.find((r) => r.result === 'confirmed')!.owner = 'mira'
      const bad = join(tmp, 'tampered.json')
      writeFileSync(bad, JSON.stringify(c))
      await open(page, bad)
      await expect(page.getByRole('alert')).toContainText('does not match its own records')
    })

    test('audits histories without inventing server evidence', async ({ page }) => {
      await ready(page, base + '#view=audit')
      for (const [button, title] of [['One Winner', 'This Recording Keeps the Contract'], ['Two Winners', 'This Recording Breaks the Contract'], ['Cut Short', 'Not Enough Evidence'], ['Broken File', 'This File Cannot Be Read']] as const) {
        await page.getByRole('button', { name: button }).click()
        await expect(page.getByRole('heading', { name: title })).toBeVisible()
      }
      await page.getByRole('button', { name: 'Two Winners' }).click()
      await expect(page.getByText('Asha and Kabir both hold a receipt')).toBeVisible()
      await expect(page.getByText(/says nothing about servers/)).toBeVisible()
      await expect(page.getByText(/Believes it leads|term 1/)).toHaveCount(0)
      const c: Case = JSON.parse(readFileSync(await saved(page, 'Case File'), 'utf8'))
      expect(c.review).toBeUndefined()
    })

    // The candidate loses a sale on the full case. A reduction that only watches the baseline drops the evidence.
    test('a reduced pass never hides a full failure', async ({ page }) => {
      await ready(page, base + '#view=compare&profile=disk-failure&seed=56&policy=early&candidate=lost-write')
      const title = page.getByRole('heading', { level: 1 })
      await expect(title).not.toHaveText('Fixed on This Case') // the recorded example, shown first
      const verdict = await title.textContent()
      const panel = page.getByRole('tabpanel')
      await expect(panel.getByRole('button', { name: 'Minimize' })).toBeDisabled()
      await expect(panel).toContainText('It needs a verified fix, and this comparison is not one.')
      await panel.getByLabel('Method').selectOption('baseline-only')
      await panel.getByRole('button', { name: 'Minimize' }).click()
      await expect(panel).toContainText(/\d+ Inputs(, None Can Go Alone| to \d+)/)
      const both = page.getByRole('region', { name: verdict! })
      const check = async () => {
        await expect(title).toHaveText(verdict!)
        await expect(both).toContainText('Not a fix.')
        await expect(both.getByRole('definition').nth(0)).toContainText(verdict!)
        await expect(both.getByRole('definition').nth(1)).toContainText('Fixed on This Case')
      }
      await check()
      await panel.getByRole('radio', { name: 'Reduced Case' }).click()
      await check()
      await page.getByRole('tab', { name: 'Export' }).click()
      await expect(panel.getByRole('button', { name: 'Export Go Test' })).toBeDisabled()
      const path = await saved(page, 'Case File')
      const c: Case = JSON.parse(readFileSync(path, 'utf8'))
      expect([c.reduction!.strategy, c.review!.decision === 'fixed-on-this-case', c.reducedReview!.decision]).toEqual(['baseline-only', false, 'fixed-on-this-case'])
      await page.getByRole('combobox', { name: 'Candidate' }).selectOption('safe')
      await expect(title).toHaveText('Fixed on This Case')
      await open(page, path)
      await expect(page.getByText('Its records were judged again')).toBeVisible()
      await check()
    })

    test('shows a real service without inventing what it cannot see', async ({ page }) => {
      await ready(page, base + '#view=audit')
      await page.getByRole('button', { name: 'Real Service' }).click()
      await expect(page.getByRole('heading', { name: 'Held on This Schedule' })).toBeVisible()
      const cells = (row: number) => page.getByRole('region', { name: 'Outcomes table' }).getByRole('row').nth(row).getByRole('cell').allTextContents()
      expect(await cells(1)).toEqual(['30', '0', '30', '0', '0'])
      expect(await cells(2)).toEqual(['30', '30', '0', '0', '0'])
      expect(await cells(3)).toEqual(['30', '1', '29', '0', '0'])
      for (const t of ['Internal invariants', 'Exact replay', 'Checkpoints and time travel']) await expect(page.getByText(t)).toBeVisible()
      await expect(page.getByText('covers the runs below and no other schedule')).toBeVisible()
      await expect(page.getByText(/Asha and Kabir|Kabir and Asha/).first()).toBeVisible()
      await expect(page.locator('.answer.unsupported')).toHaveCount(2)
      await page.getByRole('combobox', { name: 'Run' }).selectOption({ label: 'v2 run 1: kept the contract' })
      await expect(page.getByText('Every request was answered and the answers agree.')).toBeVisible()
      await expect(page.locator('.answer.unsupported')).toHaveCount(0)

      const path = join(tmp, 'evidence.json')
      const text = readFileSync('../docs/evidence/v2/external-last-seat.json', 'utf8')
      writeFileSync(path, text.replace('held-on-this-schedule', 'candidate-broke'))
      await open(page, path)
      await expect(page.getByRole('alert')).toContainText('does not follow')
      await expect(page.getByRole('heading', { name: 'Held on This Schedule' })).toHaveCount(0) // the answer of the file before it
      await page.getByRole('button', { name: 'Two Winners' }).click()
      await expect(page.getByRole('heading', { name: 'This Recording Breaks the Contract' })).toBeVisible()
      await expect(page.getByText('Exact replay')).toHaveCount(0)
    })

    test('keeps what is proven apart from what is claimed', async ({ page }) => {
      const at = (f: string) => join(tmp, `${base === local ? 'l' : 's'}-${f}`)
      const go = (...args: string[]) => execFileSync('go', ['run', './cmd/ackfork', ...args], { cwd: '..', encoding: 'utf8' })
      const mine = generateKeyPairSync('ed25519') // lives as long as this test
      writeFileSync(at('key.pem'), mine.privateKey.export({ type: 'pkcs8', format: 'pem' }))
      go('review', 'last-seat', '-reduce', '-case', at('c.json'))
      go('seal', at('c.json'), '-sign', at('key.pem'), '-out', at('sealed.json'))
      await ready(page, base)
      const row = (name: string) => page.getByRole('region', { name: 'What Was Checked in This File' }).locator('dl > div').filter({ has: page.getByText(name, { exact: true }) })
      await open(page, at('c.json'))
      await expect(row('Records')).toContainText('Not sealed')
      await expect(row('Publisher')).toContainText('Not signed')
      await open(page, at('sealed.json'))
      await expect(row('Records')).toContainText('Intact')
      await expect(row('Replay')).toContainText('Agrees')
      await expect(row('Reduction log')).toContainText('none can go')
      await expect(row('Binaries')).toContainText('Not checked')
      await expect(row('Publisher')).toContainText('Unknown signer')
      const check = async (key: KeyObject, want: string) => {
        if (!(await page.getByLabel('Public key you trust').isVisible())) await page.getByText('Manifest and signature').click()
        await page.getByLabel('Public key you trust').fill(key.export({ type: 'spki', format: 'pem' }) as string)
        await page.getByRole('button', { name: 'Check Signature' }).click()
        await expect(row('Publisher')).toContainText(want)
      }
      await check(generateKeyPairSync('ed25519').publicKey, 'Another signer')
      await check(mine.publicKey, 'Signed by your key')
      await expect(row('Binaries')).toContainText('Not checked') // a signature says nothing about the binaries
      expect((await new AxeBuilder({ page }).analyze()).violations.map((v) => v.id)).toEqual([])

      const s = JSON.parse(readFileSync(at('sealed.json'), 'utf8'))
      s.subject.review.recipe.seed++
      writeFileSync(at('bad.json'), JSON.stringify(s))
      await open(page, at('bad.json'))
      await expect(page.getByRole('alert')).toContainText('does not match its own records')
      // Something else runs, so the file no longer describes what is on screen.
      await page.getByRole('button', { name: 'Run Again' }).click()
      await expect(page.getByRole('region', { name: 'What Was Checked in This File' })).toHaveCount(0)
    })

    test('stops a long review, keeps what was shown and works again', async ({ page }) => {
      await ready(page, base + '#view=compare&profile=mixed&seed=5&policy=early&candidate=safe')
      if (base === local) await page.route('**/api/review', async (r) => { await new Promise((d) => setTimeout(d, 3000)); await r.continue().catch(() => {}) }, { times: 1 })
      const panel = page.getByRole('tabpanel')
      await panel.getByLabel('Method').selectOption('paired')
      await panel.getByRole('button', { name: 'Minimize' }).focus()
      await page.keyboard.press('Enter')
      await page.getByRole('button', { name: 'Stop', exact: true }).click()
      await expect(page.getByRole('alert')).toContainText('Stopped. What is on screen is from before.')
      await expect(page.getByRole('heading', { level: 1 })).toHaveText('Fixed on This Case')
      await expect(page.getByRole('button', { name: 'Stop', exact: true })).toHaveCount(0)
      await page.getByRole('button', { name: 'Dismiss' }).click()
      await expect(page.locator('main')).toBeFocused()
      await panel.getByRole('button', { name: 'Minimize' }).focus()
      await page.keyboard.press('Enter')
      await expect(panel).toContainText(/\d+ Inputs(, None Can Go Alone| to \d+)/)
      await expect(panel.getByRole('button', { name: 'Minimize Again' })).toBeFocused()
    })

    test('explains files and links it cannot use', async ({ page }) => {
      await ready(page, base)
      const junk = join(tmp, 'junk.json')
      writeFileSync(junk, '{"schema":"other/v1"}')
      await open(page, junk)
      await expect(page.getByRole('alert')).toHaveText(/junk.json: This is not an AckFork case/)
      // An older answer must not stand below the error.
      await page.getByRole('button', { name: 'Audit', exact: true }).click()
      await page.getByRole('button', { name: 'One Winner' }).click()
      const answer = page.getByRole('heading', { name: 'This Recording Keeps the Contract' })
      await expect(answer).toBeVisible()
      await open(page, junk)
      await expect(page.getByRole('alert')).toContainText('junk.json')
      await expect(answer).toHaveCount(0)
      await page.getByRole('button', { name: 'Explore', exact: true }).click()
      writeFileSync(junk, '{"schema":"ackfork.recipe/v1","name":"x","run":"calc.exe"}')
      await open(page, junk)
      await expect(page.getByRole('alert')).toContainText('unknown field "run"')
      // The browser itself logs the server's 400 for the refused recipe.
      if (base === local) expect(problems.splice(0)).toEqual([expect.stringContaining('status of 400')])
      await page.goto(base + '#recipe=%%%')
      await expect(page.getByRole('alert')).toContainText('That link is damaged')
      await expect(page.getByRole('heading', { level: 1 })).toHaveText('Seat A17 was confirmed twice.')
    })
  })
}

test('says what is missing when the example or the engine does not load', async ({ page }) => {
  await page.route('**/last-seat.case.json', (r) => r.fulfill({ status: 404 }))
  await page.goto(local)
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Seat A17 was confirmed twice.') // run live instead
  await expect(page.getByText(/Ran on this computer/)).toBeVisible()
  await page.unroute('**/last-seat.case.json')
  await page.route('**/ackfork.wasm', (r) => r.fulfill({ status: 404 }))
  await page.goto(site)
  await expect(page.getByRole('alert')).toContainText('The browser engine did not start')
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Seat A17 was confirmed twice.')
  await expect(page.getByLabel('Scenario')).toBeDisabled()
  problems.splice(0) // the two missing files, logged by the browser itself
})

test('200% zoom and long names never scroll the page sideways', async ({ page }) => {
  const r: Recipe = JSON.parse(execFileSync('go', ['run', './cmd/ackfork', 'generate', 'normal', '1'], { cwd: '..', encoding: 'utf8' }))
  const long = 'customer-' + 'x'.repeat(50)
  const old = r.actions.find((a) => a.op === 'reserve')!.client!
  const path = join(tmp, 'long-names.recipe.json')
  writeFileSync(path, JSON.stringify(r).replaceAll(`"${old}"`, `"${long}"`))
  await page.setViewportSize({ width: 683, height: 384 }) // what 200% leaves of 1366 by 768
  await ready(page, local)
  await open(page, path)
  await expect(page.getByText(/Ran on this computer/)).toBeVisible()
  expect(problems).toEqual([])
  for (const v of ['Explore', 'Compare', 'Audit']) {
    await page.getByRole('button', { name: v, exact: true }).click()
    if (v === 'Audit') await page.getByRole('button', { name: 'Real Service' }).click()
    if (v === 'Audit') await expect(page.getByRole('region', { name: 'Outcomes table' })).toBeVisible()
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth), v).toBeLessThanOrEqual(0)
  }
})

test('reduced motion keeps playback and drops transitions', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await ready(page, local)
  const slow = await page.locator('button').evaluateAll((els) => els.filter((e) => parseFloat(getComputedStyle(e).transitionDuration) > 0.001).length)
  expect(slow).toBe(0)
  await page.keyboard.press('Home')
  await page.keyboard.press('Space')
  await expect.poll(async () => Number(await page.getByLabel('Time in ticks').inputValue())).toBeGreaterThan(20)
})

test('static site never calls a server API', async ({ page }) => {
  const seen: string[] = []
  page.on('request', (r) => seen.push(r.url()))
  await ready(page, site)
  await page.getByLabel('Scenario').selectOption('s:stale-read')
  await page.getByLabel('Replies').selectOption('stale')
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Seat A17 looked free after it was sold.')
  await expect(page.getByText(/Ran in this browser/)).toBeVisible()
  expect(seen.filter((u) => u.includes('/api/') || !(u.startsWith(site) || u.startsWith('blob:' + site) || u.startsWith('data:')))).toEqual([])
  await page.getByRole('button', { name: 'Compare', exact: true }).click()
  await expect(page.getByLabel('Separate builds')).toHaveCount(0)
  await page.getByRole('tab', { name: 'Export' }).click()
  await expect(page.getByRole('button', { name: 'Export & Run It' })).toHaveCount(0)
})

test('local server compiles and runs the exported test', async ({ page }) => {
  test.setTimeout(180_000)
  await ready(page, local + '#view=compare')
  await page.getByRole('tab', { name: 'Export' }).click()
  await page.getByRole('button', { name: 'Export & Run It' }).click()
  const list = page.getByRole('tabpanel').getByRole('listitem')
  await expect(list.filter({ hasText: 'early' }).first()).toContainText(/Fails early as it should.*double-confirmation/, { timeout: 150_000 })
  await expect(list.filter({ hasText: 'safe' }).first()).toContainText('Passes safe as it should')
  await expect(list.filter({ hasText: 'silent' }).first()).toContainText(/Fails silent as it should.*progress failed/)
})

test('report page opens from a file with no server', async ({ page }) => {
  const seen: string[] = []
  page.on('request', (r) => seen.push(r.url()))
  const go = (...args: string[]) => execFileSync('go', ['run', './cmd/ackfork', ...args], { cwd: '..', encoding: 'utf8' })
  go('review', 'last-seat', '-reduce', '-case', join(tmp, 'r.json'))
  go('report', join(tmp, 'r.json'), '-out', join(tmp, 'r.html'))
  const url = pathToFileURL(join(tmp, 'r.html')).href
  await page.goto(url)
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Fixed on This Case')
  await expect(page.getByText('Report · recorded evidence, read-only')).toBeVisible()
  await expect(page.getByRole('button', { name: /Run|Open|Copy Link/ })).toHaveCount(0)
  await page.getByRole('button', { name: 'Explore' }).click()
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Seat A17 was confirmed twice.')
  await page.keyboard.press('1')
  await expect(page.getByLabel('Time in ticks')).toHaveAttribute('aria-valuetext', /^Tick 242,/)
  expect(seen).toEqual([url])
})

for (const scheme of ['light', 'dark'] as const) {
  test(`accessibility scan, ${scheme}`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: scheme })
    const scan = async (what: string) => {
      const r = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa', 'best-practice']).analyze()
      expect(r.violations.map((v) => `${what}: ${v.id} ${v.nodes.map((n) => n.target).join(' ')}`)).toEqual([])
    }
    await ready(page, local)
    await scan('explore')
    for (const t of ['Events', 'Change', 'Checks']) { await page.getByRole('tab', { name: t }).click(); await scan(t) }
    await page.getByRole('button', { name: 'Compare', exact: true }).click()
    await scan('compare')
    await page.getByRole('tabpanel').getByRole('button', { name: 'Minimize' }).click()
    await expect(page.getByRole('tabpanel')).toContainText(/\d+ Inputs(, None Can Go Alone| to \d+)/)
    await scan('minimized')
    await page.getByRole('button', { name: 'Audit', exact: true }).click()
    await page.getByRole('button', { name: 'Cut Short' }).click()
    await expect(page.getByRole('heading', { name: 'Not Enough Evidence' })).toBeVisible()
    await scan('audit')
    await page.getByRole('button', { name: 'Real Service' }).click()
    await expect(page.getByRole('heading', { name: 'Held on This Schedule' })).toBeVisible()
    await page.getByText('Files behind each version').click()
    await scan('real service')
  })
}

test('phone layout keeps receipts first and never scrolls sideways', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await ready(page, local)
  const y = async (l: ReturnType<Page['getByRole']>) => (await l.boundingBox())!.y
  const receipt = await y(story(page).getByRole('button', { name: /Asha/ }))
  const evidence = await y(page.getByRole('tablist', { name: 'Inspector' }))
  const diagram = await y(page.getByRole('region', { name: 'Trace, scrollable timeline' }))
  expect(receipt).toBeLessThan(evidence)
  expect(evidence).toBeLessThan(diagram)
  for (const v of ['Explore', 'Compare', 'Audit']) {
    await page.getByRole('button', { name: v, exact: true }).click()
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth), v).toBeLessThanOrEqual(0)
    const small = await page.locator('button:visible, select:visible').evaluateAll((els) => els.filter((e) => { const r = e.getBoundingClientRect(); return r.height < 40 || r.width < 28 }).map((e) => e.outerHTML.slice(0, 90)))
    expect(small).toEqual([])
  }
})

test('stays responsive on a long trace', async ({ page }, info) => {
  const r: Recipe = JSON.parse(execFileSync('go', ['run', './cmd/ackfork', 'generate', 'mixed', '5'], { cwd: '..', encoding: 'utf8' }))
  r.name = 'long run'
  r.horizon = 20_000
  for (let i = 0; i < 60; i++) r.actions.push({ id: `extra-${i}`, at: 3400 + i * 260, kind: 'request', node: 1 + (i % 3), client: 'mira', op: 'read', request: `extra-${i}` })
  const path = join(tmp, 'long.recipe.json')
  writeFileSync(path, JSON.stringify(r))
  await ready(page, local)
  await open(page, path)
  await expect(page.getByLabel('Time in ticks')).toHaveAttribute('max', '20000')
  const events = Number(/of (\d+)/.exec((await page.getByLabel('Time in ticks').getAttribute('aria-valuetext'))!)![1])
  await page.getByLabel('Heartbeats').check()
  const ms = await page.evaluate(async () => {
    const out: number[] = []
    for (let i = 0; i < 60; i++) {
      const t = performance.now()
      document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', shiftKey: true, bubbles: true }))
      await new Promise((d) => requestAnimationFrame(() => setTimeout(d)))
      out.push(performance.now() - t)
    }
    return out.sort((a, b) => a - b)
  }).catch(() => [])
  const [median, p95] = [ms[30]!, ms[57]!]
  info.annotations.push({ type: 'measured', description: `${events} events, step to frame: median ${median.toFixed(1)} ms, p95 ${p95.toFixed(1)} ms` })
  console.log(info.annotations.at(-1)!.description)
  expect(events).toBeGreaterThan(3000)
  expect(median).toBeLessThan(100)
})

test('no time label is half hidden behind the cursor', async ({ page }) => {
  await ready(page, local)
  for (const t of [712, 760, 30, 1990]) {
    await page.getByLabel('Time in ticks').fill(String(t))
    const hit = await page.locator('.plot svg').first().evaluate((svg) => {
      const tag = svg.querySelector('.cursor-tag')!.getBoundingClientRect()
      return [...svg.querySelectorAll('.tick')].filter((e) => { const r = e.getBoundingClientRect(); return r.right > tag.left && r.left < tag.right }).map((e) => e.textContent)
    })
    expect(hit, `cursor at ${t}`).toEqual([])
  }
})

test('touch screens get full-size targets at any width', async ({ browser }) => {
  const page = await browser.newPage({ viewport: { width: 1024, height: 1366 }, hasTouch: true, isMobile: true })
  await ready(page, local)
  const small = await page.locator('button:visible, select:visible').evaluateAll((els) => els.filter((e) => e.getBoundingClientRect().height < 40).map((e) => e.textContent))
  expect(small).toEqual([])
  await page.close()
})

test('large text does not cut anything off', async ({ page }) => {
  await ready(page, local)
  await page.addStyleTag({ content: 'html { font-size: 32px }' })
  await page.setViewportSize({ width: 1367, height: 768 }) // text size changes arrive with a layout
  const cut = await page.locator('.ticket .stub, .lane-name.node').evaluateAll((els) => els.filter((e) => e.scrollWidth > e.clientWidth + 1 || e.scrollHeight > e.clientHeight + 1).map((e) => e.textContent))
  expect(cut).toEqual([])
  for (const v of ['Explore', 'Compare', 'Audit']) {
    await page.getByRole('button', { name: v, exact: true }).click()
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth), v).toBeLessThanOrEqual(0)
  }
})

test('a finished run is announced', async ({ page }) => {
  await ready(page, local)
  await page.getByLabel('Replies').selectOption('safe')
  await expect(page.getByRole('status').filter({ hasText: 'Seat A17 went to' })).toHaveCount(1)
})

test('skip link moves focus and keeps the page', async ({ page }) => {
  await ready(page, local)
  await page.getByLabel('Replies').selectOption('safe')
  await expect(page.getByText('Ran on this computer')).toBeVisible()
  await page.getByRole('button', { name: 'Skip to Content' }).focus()
  await page.keyboard.press('Enter')
  await expect(page.locator('main')).toBeFocused()
  await expect(page.getByText('Ran on this computer')).toBeVisible()
})

test('pasting another link into the same tab opens it', async ({ page }) => {
  await ready(page, local)
  await page.goto(local + '#view=explore&scenario=stale-read&policy=stale')
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Seat A17 looked free after it was sold.')
})

test('the time cursor never crosses out a label', async ({ page }) => {
  await ready(page, local)
  const crossed = await page.locator('.plot svg').evaluate((svg) => {
    const line = svg.querySelector('line.cursor')!
    return [...svg.querySelectorAll('.answer text, .cut text, .span-label')].filter((t) => t.compareDocumentPosition(line) & Node.DOCUMENT_POSITION_FOLLOWING).map((t) => t.textContent)
  })
  expect(crossed).toEqual([])
})

test('a verdict that blocks shows its cause in the table', async ({ page }) => {
  await ready(page, local + '#view=compare&scenario=stale-read&policy=stale&candidate=early')
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('A Different Failure')
  await expect(page.getByRole('row', { name: /Unsupported answers/ })).toContainText(/Sent.*Sent/)
})

test('phone toolbar copies the selected event even before the address bar updates', async ({ page, context }) => {
  await context.grantPermissions(['clipboard-write', 'clipboard-read'], { origin: local })
  await page.setViewportSize({ width: 360, height: 800 })
  await ready(page, local)
  const copy = page.getByRole('button', { name: 'Copy Link' })
  await expect(copy).toBeVisible()
  expect(await page.locator('.origin').evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true)
  expect((await copy.boundingBox())!.width).toBeGreaterThanOrEqual(44)
  await page.keyboard.press('Home')
  await page.keyboard.press('ArrowRight')
  await copy.click()
  await expect(page.getByText('Link copied.')).toBeVisible()
  const copied = await page.evaluate(() => navigator.clipboard.readText())
  expect(new URLSearchParams(new URL(copied).hash.slice(1)).get('event')).toBe('2')
  await expect(page.locator('body')).toHaveJSProperty('scrollWidth', 360)
})
