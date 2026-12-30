import { defineConfig } from '@playwright/test'

const chrome = process.env.CHROME_PATH // set this to use an installed Chromium instead of Playwright's own
export default defineConfig({
  testDir: 'e2e',
  timeout: 60_000,
  fullyParallel: true,
  workers: process.env.CI ? 2 : 4,
  reporter: 'list',
  outputDir: '../.ackfork/playwright',
  use: { viewport: { width: 1366, height: 768 }, launchOptions: chrome ? { executablePath: chrome } : {} },
  webServer: [
    { command: 'go run ./cmd/ackfork serve -addr 127.0.0.1:7118', cwd: '..', url: 'http://127.0.0.1:7118/', reuseExistingServer: false, timeout: 120_000 },
    { command: 'npx vite preview --host 127.0.0.1 --port 7119 --strictPort', url: 'http://127.0.0.1:7119/', reuseExistingServer: false },
  ],
})
