// Run against freshly built local binaries. No routes or browser APIs are mocked.
import { execFile, spawn } from 'node:child_process'
import { existsSync } from 'node:fs'
import { lstat, mkdir, mkdtemp, realpath, rm, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { promisify } from 'node:util'
import { chromium, expect } from '@playwright/test'

process.umask(0o077)
const exec = promisify(execFile)
const evidence = process.env.HOS_EVIDENCE_DIR
const chrome = process.env.CHROME_BIN || process.env.CHROME_PATH ||
  ['/usr/bin/chromium', '/usr/bin/google-chrome', '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome']
    .find(existsSync)
let stage = 'configuration'

async function live() {
  if (!evidence || !process.env.HOS_BIN_DIR) throw new Error()
  await mkdir(evidence, { recursive: true, mode: 0o700 })
  const bin = await realpath(process.env.HOS_BIN_DIR)
  const home = await mkdtemp(join(await realpath('/tmp'), 'hos-live-'))
  const env = { HOME: home, HOS_HOME: home, PATH: '/usr/bin:/bin' }
  const run = async (name, ...args) =>
    (await exec(join(bin, name), args, { env, timeout: 15000 })).stdout
  let daemon, browser
  let stopped = false
  let interrupted = false
  let errors = 0
  const terminate = () => {
    if (daemon?.pid && !stopped) daemon.kill('SIGTERM')
  }
  const cancel = () => {
    interrupted = true
    terminate()
    void browser?.close().catch(() => {})
  }
  process.once('SIGINT', cancel)
  process.once('SIGTERM', cancel)
  try {
    stage = 'daemon'
    daemon = spawn(join(bin, 'hosd'), ['--foreground'], { env, stdio: 'ignore' })
    daemon.once('error', () => { stopped = true })
    daemon.once('exit', () => { stopped = true })
    const deadline = Date.now() + 15000
    while (!await lstat(join(home, 'hos.sock')).then(stat => stat.isSocket(), () => false)) {
      if (interrupted || stopped || Date.now() >= deadline) throw new Error()
      await delay(50)
    }

    stage = 'manifest'
    const manifest = await run('hos-demo', '--manifest')
    if (JSON.parse(manifest).id !== 'demo-brief') throw new Error()

    stage = 'Chromium'
    browser = await chromium.launch({ executablePath: chrome, handleSIGINT: false, handleSIGTERM: false })
    const page = await browser.newPage({
      locale: 'zh-CN', viewport: { width: 1440, height: 960 }, reducedMotion: 'reduce', serviceWorkers: 'block',
    })
    page.setDefaultTimeout(15000)
    page.on('pageerror', () => { errors++ })
    page.on('console', message => { if (message.type() === 'error') errors++ })
    const button = name => page.getByRole('button', { name, exact: true })
    const dialog = page.getByRole('dialog')

    stage = 'session'
    const link = new URL(JSON.parse(await run('hos', 'ui', '--json')).url)
    const code = new URLSearchParams(link.hash.slice(1)).get('code')
    if (!code || link.protocol !== 'http:' || link.hostname !== '127.0.0.1' ||
        !link.port || link.username || link.password || link.search) throw new Error()
    await page.goto(link.href)
    await page.getByText('还没有服务', { exact: true }).waitFor()
    if (page.url() !== link.origin + link.pathname) throw new Error()
    await page.reload()
    await page.getByText('还没有服务', { exact: true }).waitFor()

    stage = 'import'
    await button('添加服务').click()
    await page.getByLabel('服务清单', { exact: true }).fill(manifest)
    await button('预检清单').click()
    await dialog.getByText('demo-brief', { exact: true }).waitFor()
    await button('确认注册').click()
    await button('运行详情').click()
    await dialog.getByText('已停止', { exact: true }).waitFor()

    stage = 'start'
    await button('启动').click()
    await dialog.getByText('运行中', { exact: true }).waitFor()
    await button('关闭').click()

    stage = 'One Page'
    const title = page.getByRole('heading', { name: '本地资料简报', exact: true })
    await title.waitFor()
    await button('查看简报').waitFor({ timeout: 20000 })
    const capture = async name => {
      const text = await page.locator('body').innerText()
      if ([code, home, bin].some(value => text.includes(value))) throw new Error()
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
      await writeFile(join(evidence, name), await page.screenshot({ fullPage: true }), { flag: 'wx' })
    }
    await capture('catalog-1440.png')
    stage = 'report heartbeat'
    const caption = page.locator('small.caption').filter({ hasText: '快照' })
    const previous = await caption.textContent()
    await button('查看简报').click()
    await expect(dialog).toBeVisible()
    await expect(caption).not.toHaveText(previous, { timeout: 16000 })
    await expect(dialog.getByRole('button', { name: '标记已读' })).toBeVisible()
    await capture('report-1440.png')
    await button('关闭').click()
    await page.setViewportSize({ width: 390, height: 844 })
    await title.waitFor()
    await capture('catalog-390.png')

    stage = 'logs'
    await button('运行详情').click()
    await dialog.getByRole('button', { name: '查看日志', exact: true }).click()
    await expect(dialog.getByLabel('服务日志')).toContainText('demo.progress')
    await capture('logs-390.png')

    stage = 'stop'
    await button('停止').click()
    await button('确认停止').click()
    await dialog.getByText('已停止', { exact: true }).waitFor()
    const view = JSON.parse(await run('hos', 'inspect', 'demo-brief'))
    if (view.observed !== 'stopped' || view.desired !== 'stopped') throw new Error()

    stage = 'browser errors'
    if (interrupted || errors || stopped || new URL(page.url()).hash) throw new Error()
    stage = 'shutdown'
  } finally {
    // Signal only the daemon spawned above. It owns the demo worker even if the UI failed mid-run.
    terminate()
    const deadline = Date.now() + 15000
    await browser?.close().catch(() => {})
    while (daemon && !stopped && Date.now() < deadline) await delay(50)
    if (daemon && !stopped) {
      daemon.kill('SIGKILL')
      throw new Error()
    }
    await rm(home, { recursive: true, force: true })
    if (interrupted) throw new Error()
  }
}

try {
  await live()
  console.log('PASS live catalog')
} catch {
  // Playwright errors may contain the fragment, service output or private paths.
  console.error('FAIL live catalog at ' + stage)
  process.exitCode = 1
}
