// Builds the engine for the browser, the recorded example, the site and the
// one-file report page. Everything the site needs ends up in dist/.
import { execFileSync } from 'node:child_process'
import { copyFileSync, existsSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { build } from 'vite'

const root = fileURLToPath(new URL('..', import.meta.url)) // a real path, also with spaces or on Windows
const go = (args, env = {}) => execFileSync('go', args, { cwd: root, env: { ...process.env, ...env }, encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] })

mkdirSync('public/examples', { recursive: true })
go(['build', '-trimpath', '-buildvcs=false', '-ldflags=-s -w', '-o', 'web/public/ackfork.wasm', './cmd/wasm'], { GOOS: 'js', GOARCH: 'wasm', GOFLAGS: '' })
const goroot = go(['env', 'GOROOT']).trim()
copyFileSync([`${goroot}/lib/wasm/wasm_exec.js`, `${goroot}/misc/wasm/wasm_exec.js`].find(existsSync), 'public/wasm_exec.js')
if (!existsSync('dist/index.html')) {
  // cmd/ackfork embeds dist, so it needs something there on a first build.
  mkdirSync('dist', { recursive: true })
  writeFileSync('dist/index.html', '')
  writeFileSync('dist/report.html', '')
}
go(['run', './cmd/ackfork', 'build'])
go(['run', './cmd/ackfork', 'review', 'last-seat', '-case', 'web/public/examples/last-seat.case.json'])
for (const f of readdirSync(`${root}/examples/histories`)) copyFileSync(`${root}/examples/histories/${f}`, `public/examples/${f}`)
copyFileSync(`${root}/docs/evidence/v2/external-last-seat.json`, 'public/examples/real-service.json')

await build()

// The report is the same app with its script and styles written into the page.
// The code is self-contained, so it opens from a file with no server.
const html = readFileSync('dist/index.html', 'utf8')
const asset = (re) => readFileSync('dist/' + html.match(re)[1].replace(/^\.\//, ''), 'utf8')
const js = asset(/<script type="module"[^>]*src="([^"]+)"/).replaceAll('</script', '<\\/script')
const css = asset(/<link rel="stylesheet"[^>]*href="([^"]+)"/)
const page = html
  .replace(/\s*<script type="module"[^>]*><\/script>/, '')
  .replace(/\s*<link rel="(stylesheet|icon|modulepreload)"[^>]*>/g, '')
  .replace('content="browser"', 'content="report"')
  .replace('</head>', () => `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'"><style>${css}</style></head>`)
  .replace('</body>', () => `<script type="application/json" id="ackfork-case">__ACKFORK_CASE__</script>\n<script type="module">${js}</script></body>`)
writeFileSync('dist/report.html', page)
console.log(`report page ${Math.round(page.length / 1024)} KB`)
