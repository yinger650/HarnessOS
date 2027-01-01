import { defineConfig } from '@playwright/test'
import { existsSync } from 'node:fs'

const executablePath = process.env.CHROME_BIN || process.env.CHROME_PATH ||
  ['/usr/bin/chromium', '/usr/bin/google-chrome', '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome']
    .find(existsSync)

export default defineConfig({
  testDir: './tests',
  outputDir: '../evidence/B06/browser',
  forbidOnly: true,
  workers: 1,
  use: {
    launchOptions: { executablePath },
    serviceWorkers: 'block',
    locale: 'zh-CN',
    timezoneId: 'UTC',
    reducedMotion: 'reduce',
    viewport: { width: 1440, height: 960 },
    screenshot: 'only-on-failure',
  },
})
