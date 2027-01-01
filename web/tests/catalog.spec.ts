import { test, expect, native, worker, manifest, managed, attack } from './fixture'
import type { Page, TestInfo } from '@playwright/test'

const button = (page: Page, name: string | RegExp) => page.getByRole('button', { name, exact: typeof name === 'string' })
const key = async (page: Page, name: string | RegExp) => {
  const target = button(page, name)
  await target.focus()
  await expect(target).toBeFocused()
  await page.keyboard.press('Enter')
}
async function capture(page: Page, info: TestInfo, name: string) {
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
  await page.screenshot({ path: info.outputPath(name + '.png'), fullPage: true })
}
const yaml = Object.entries(manifest).map(([key, value]) => key + ': ' + JSON.stringify(value)).join('\n')

for (const width of [390, 1440]) {
  test('T26 keyboard lifecycle ' + width, async ({ page, host }, info) => {
    await page.setViewportSize({ width, height: 900 })
    await host.start()
    await expect(page.getByText('还没有服务')).toBeVisible()
    await capture(page, info, 'empty')
    await key(page, '添加服务')
    const field = page.getByLabel('服务清单', { exact: true })
    await expect(field).toBeFocused()
    await page.keyboard.insertText(yaml)
    await key(page, '预检清单')
    await expect(page.getByText(manifest.argv[0], { exact: true })).toBeVisible()
    await expect(page.getByText(manifest.cwd, { exact: true })).toBeVisible()
    await expect(page.getByText('请核对可执行文件')).toBeVisible()
    expect(host.calls('/services/echo')).toHaveLength(0)
    const check = host.calls('/validate')[0]
    expect(check.headers()['content-type']).toContain('application/yaml')
    expect(check.postData()).toBe(yaml)
    await capture(page, info, 'preflight')
    await key(page, '确认注册')
    await expect(page.getByRole('dialog')).toHaveCount(0)
    await expect(button(page, '添加服务')).toBeFocused()
    expect(host.calls('/services/echo/actions')).toHaveLength(0)
    const put = host.calls('/services/echo')[0]
    expect(put.method()).toBe('PUT')
    expect(put.postDataJSON()).toEqual(manifest)
    expect(put.headers()['if-none-match']).toBe('*')
    await key(page, '运行详情')
    let release!: () => void
    host.pauseWrite = () => new Promise(done => { release = done })
    await key(page, '启动')
    await expect.poll(() => host.calls('/services/echo/actions').length).toBe(1)
    await page.keyboard.press('Enter')
    release()
    host.pauseWrite = undefined
    const dialog = page.getByRole('dialog')
    await expect(dialog.getByText('run-1')).toBeVisible()
    await expect(dialog.getByText('19.5%')).toBeVisible()
    await expect(dialog.getByText('128 MiB')).toBeVisible()
    await key(page, '查看日志')
    await expect(dialog.getByText(attack, { exact: false })).toBeVisible()
    expect(host.calls('/services/echo/logs?tail=50')).toHaveLength(1)
    await capture(page, info, 'logs')
    await key(page, '停止')
    await expect(dialog.getByText(/停止.*echo/)).toBeVisible()
    expect(host.calls('/services/echo/actions')).toHaveLength(1)
    await key(page, '确认停止')
    await expect(button(page, '启动')).toBeEnabled()
    const actions = host.calls('/services/echo/actions')
    expect(actions.map(req => req.postDataJSON())).toEqual([{ action: 'start' }, { action: 'stop', expectedRunId: 'run-1' }])
    expect(host.calls('/operations/op-1').length).toBeGreaterThanOrEqual(2)
    const keys = new Set<string>()
    for (const req of [check, put, ...actions]) {
      expect(req.headers()['x-csrf-token']).toBe('session-token')
      expect(req.headers()['idempotency-key']).toBeTruthy()
      keys.add(req.headers()['idempotency-key'])
    }
    expect(keys.size).toBe(4)
    for (const req of actions) expect(req.headers()['if-match']).toBe('"3"')
    await page.keyboard.press('Escape')
    await expect(button(page, '运行详情')).toBeFocused()
  })

  test('T48 report and navigation ' + width, async ({ page, host }, info) => {
    await page.setViewportSize({ width, height: 960 })
    host.add(native('assistant'), native('digest'))
    host.services.push(managed, worker)
    await host.start()
    await expect(button(page, '查看简报')).toBeVisible()
    expect(host.calls('/services/assistant/one-page')).toHaveLength(0)
    await expect(page.getByText('42 分钟')).toBeVisible()
    await expect(page.getByText('交叉核对')).toBeVisible()
    await capture(page, info, 'catalog')
    await key(page, '查看简报')
    const dialog = page.getByRole('dialog')
    await expect(dialog.getByText(attack, { exact: false })).toBeVisible()
    await expect(dialog.locator('img, iframe, script, a')).toHaveCount(0)
    await capture(page, info, 'report')
    await key(page, '标记已读')
    await page.keyboard.press('Escape')
    await expect(button(page, '查看简报')).toBeFocused()
    await expect(page.getByText('本机已读').first()).toBeVisible()
    expect(host.requests.filter(req => req.method() !== 'GET')).toHaveLength(1)
    expect(await page.evaluate(() => JSON.stringify(localStorage))).not.toContain('私有正文')
    host.add(native('digest', 2))
    await key(page, '刷新目录')
    await expect(page.getByText('本机已读')).toHaveCount(0)
    await key(page, /^cache\b/)
    await expect(page.getByText('local-cache@1.0.0')).toBeVisible()
    await expect(page.getByText('连接曾中断')).toBeVisible()
    await expect(page.getByText('db')).toBeVisible()
    await expect(button(page, '查看简报')).toHaveCount(0)
    await capture(page, info, 'managed')
    await page.reload()
    await expect(page.getByText('local-cache@1.0.0')).toBeVisible()
    host.scope = 'machine-user-b'
    await page.reload()
    await expect(button(page, '查看简报')).toBeVisible()
  })
}

test('T26 validation and conflicts', async ({ page, host }) => {
  await host.start()
  await key(page, '添加服务')
  const field = page.getByLabel('服务清单', { exact: true })
  await field.fill('broken')
  await key(page, '预检清单')
  await expect(page.getByText('清单格式无效')).toBeVisible()
  await expect(button(page, '确认注册')).toHaveCount(0)
  await page.locator('input[type=file]').setInputFiles({ name: 'worker.json', mimeType: 'application/json', buffer: Buffer.from(JSON.stringify(manifest)) })
  await expect(field).toHaveValue(JSON.stringify(manifest))
  await key(page, '预检清单')
  await expect(button(page, '确认注册')).toBeVisible()
  await field.fill('echo changed')
  await expect(button(page, '确认注册')).toHaveCount(0)
  await field.fill(yaml)
  host.blocked = true
  await key(page, '预检清单')
  await key(page, '确认注册')
  await expect(page.getByText(/已存在|版本已变化/)).toBeVisible()
  expect(host.calls('/services/echo/actions')).toHaveLength(0)
  await page.keyboard.press('Escape')
  host.services = [worker]
  await key(page, '刷新目录')
  await key(page, '运行详情')
  await key(page, '停止')
  await key(page, '确认停止')
  await expect(page.getByText(/client-a/)).toBeVisible()
  host.blocked = false
  host.operation = 'failed'
  await key(page, '重启')
  await key(page, '确认重启')
  await expect(page.getByText(/启动受阻/)).toBeVisible()
})

test('T27 disconnect and reconnect', async ({ page, host }, info) => {
  host.services = [worker]
  await host.start()
  await key(page, '运行详情')
  await key(page, '查看日志')
  await expect(page.getByText(attack, { exact: false })).toBeVisible()
  await expect(page.getByRole('dialog').locator('script, iframe, img')).toHaveCount(0)
  expect(await page.evaluate(() => 'injected' in window)).toBe(false)
  host.offline = true
  await expect(button(page, '停止')).toBeDisabled()
  await expect(page.getByText(/上次同步/).first()).toBeVisible()
  await capture(page, info, 'offline')
  await page.keyboard.press('Escape')
  await expect(button(page, '添加服务')).toBeDisabled()
  await expect(page.getByText(/已断开/).first()).toBeVisible()
  expect(host.calls('/services/echo/actions')).toHaveLength(0)
  host.offline = false
  await key(page, '刷新目录')
  await expect(button(page, '添加服务')).toBeEnabled()
  await expect(page.getByText(/已断开/)).toHaveCount(0)
})

test('T27 session isolation and permissions', async ({ page, host }) => {
  host.sessionStatus = 401
  await host.start()
  await expect(page.getByText(/hos ui/).first()).toBeVisible()
  expect(new URL(page.url()).hash).toBe('')
  const session = host.calls('/session')[0]
  expect(session.method()).toBe('POST')
  expect(session.postDataJSON()).toEqual({ code: 'abc+123' })
  expect(host.calls('/services')).toHaveLength(0)
  host.sessionStatus = 200
  host.services = [{ ...worker, observed: 'unknown', sample: { ...worker.sample!, stale: true } }]
  await page.reload()
  await key(page, '运行详情')
  expect(host.calls('/session')[1].method()).toBe('GET')
  await expect(page.getByRole('dialog')).toContainText('只读')
  await expect(button(page, '停止')).toBeDisabled()
  await expect(page.getByText('19.5%')).toHaveCount(0)
  expect(await page.evaluate(() => JSON.stringify([localStorage, sessionStorage]))).not.toMatch(/abc|session-token/)
})

test('T48 delayed, stale and wrong-run responses', async ({ page, host }, info) => {
  const a = native('digest')
  const b = native('assistant')
  host.add(a, b)
  let resume!: () => void
  host.pausePage = id => id === 'digest' ? new Promise(done => { resume = done }) : Promise.resolve()
  await host.start()
  await expect.poll(() => typeof resume).toBe('function')
  await capture(page, info, 'loading')
  await key(page, /^assistant\b/)
  await expect(page.getByText('等待处理的本地任务').last()).toBeVisible()
  host.pausePage = undefined
  resume()
  await key(page, '刷新目录')
  await expect.poll(() => host.calls('/services/assistant/one-page').some(r => Boolean(r.headers()['if-none-match']))).toBe(true)
  await key(page, '查看简报')
  await expect(page.getByRole('dialog')).toContainText('assistant 私有正文')
  await page.keyboard.press('Escape')
  const wrong = native('assistant', 2, 'run-2')
  wrong.detail.snapshot!.runId = 'run-1'
  host.add(wrong)
  await key(page, '刷新目录')
  await expect(page.getByText(/快照不匹配/)).toBeVisible()
  await expect(button(page, '查看简报')).toHaveCount(0)
  const stale = native('digest', 3)
  stale.service.page!.freshness = stale.detail.freshness = 'stale'
  host.add(stale)
  await key(page, '刷新目录')
  await key(page, /^digest\b/)
  await expect(page.getByText(/已过期/).first()).toBeVisible()
  await key(page, '查看简报')
  await expect(button(page, '标记已读')).toBeDisabled()
  await capture(page, info, 'stale')
  await page.keyboard.press('Escape')
  await key(page, '运行详情')
  await expect(button(page, '停止')).toBeDisabled()
})

test('T48 malformed, private and missing snapshots', async ({ page, host }, info) => {
  const malformed = native('digest')
  const waiting = native('working')
  const privateService = native('secure')
  waiting.service.page!.freshness = waiting.detail.freshness = 'waiting'
  waiting.detail.snapshot = null
  Object.assign(waiting.service.page!, { state: 'invalid-state' })
  Object.assign(malformed.detail.snapshot!, { summary: { bad: 'invalid type' } })
  host.add(malformed, waiting, privateService)
  host.pages.set('secure', 403)
  host.services.push(managed)
  await host.start()
  await expect(page.getByText(/快照格式异常/)).toBeVisible()
  await key(page, /^working\b/)
  await expect(page.getByText(/等待首帧/).first()).toBeVisible()
  await key(page, /^secure\b/)
  await expect(page.getByText(/无权查看/)).toBeVisible()
  await capture(page, info, 'partial')
  await key(page, /^cache\b/)
  await expect(page.getByText('local-cache@1.0.0')).toBeVisible()
})

test('T27 timeout and access revocation', async ({ page, host }, info) => {
  host.add(native('digest'))
  await host.start()
  await expect(button(page, '查看简报')).toBeVisible()
  let resume!: () => void
  host.pauseList = () => new Promise(done => { resume = done })
  await key(page, '刷新目录')
  await expect(page.getByText(/请求超时/)).toBeVisible({ timeout: 8000 })
  await expect(button(page, '添加服务')).toBeDisabled()
  await capture(page, info, 'timeout')
  host.pauseList = undefined
  resume()
  await key(page, '刷新目录')
  await expect(button(page, '添加服务')).toBeEnabled()
  await key(page, '查看简报')
  await expect(page.getByRole('dialog')).toContainText('私有正文')
  host.directoryStatus = 403
  await expect(page.getByText(/无权查看/)).toBeVisible()
  await expect(page.getByText(/私有正文/)).toHaveCount(0)
  await expect(button(page, '查看简报')).toHaveCount(0)
  host.directoryStatus = 401
  await key(page, '刷新目录')
  await expect(page.getByText(/hos ui/)).toBeVisible()
})

test('T48 history and long titles', async ({ page, host }, info) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const job = native('digest')
  const title = '本地任务摘要'.repeat(10)
  Object.assign(job.service, { runId: undefined, kind: 'job', desired: 'disabled', observed: 'succeeded', capabilities: ['run'] })
  Object.assign(job.service.page!, { title, state: 'succeeded', freshness: 'history' })
  Object.assign(job.detail, job.service.page)
  Object.assign(job.detail.snapshot!, {
    title, state: 'succeeded', summary: '进度'.repeat(120),
    metrics: [{ label: '统计项', value: 'x'.repeat(40) }],
  })
  host.add(job)
  await host.start()
  await expect(page.getByText(title)).toBeVisible()
  await expect(page.getByText(/上次完成时间/)).toBeVisible()
  await capture(page, info, 'history')
  await key(page, '运行详情')
  await key(page, '运行一次')
  await expect(button(page, '确认运行一次')).toBeDisabled()
  await page.getByLabel('运行键').fill('digest/day')
  await expect(button(page, '确认运行一次')).toBeEnabled()
  await key(page, '取消')
  expect(host.calls('/services/digest/actions')).toHaveLength(0)
  await page.keyboard.press('Escape')
  await expect(button(page, '运行详情')).toBeFocused()
  await page.keyboard.press('Tab')
  await expect(button(page, '查看简报')).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(page.getByRole('dialog')).toContainText('私有正文')
})

test('T48 heartbeat preserves the reader', async ({ page, host }) => {
  await page.clock.install()
  const initial = native('digest')
  host.add(initial)
  await host.start()
  await key(page, '查看简报')
  const reader = page.getByRole('dialog').locator('pre')
  await reader.focus()
  const beat = native('digest', 2)
  beat.detail.snapshot!.report = initial.detail.snapshot!.report
  host.add(beat)
  await page.clock.fastForward(2300)
  await expect(page.getByText(/快照 2$/)).toBeVisible()
  await expect(reader).toBeFocused()
  await expect(reader).toContainText('digest 私有正文 1')
  const stale = native('digest', 3)
  stale.detail.snapshot!.report = initial.detail.snapshot!.report
  stale.service.page!.freshness = stale.detail.freshness = 'stale'
  host.add(stale)
  await page.clock.fastForward(2300)
  await expect(page.getByText(/快照 3$/)).toBeVisible()
  await expect(reader).toBeFocused()
  await expect(button(page, '标记已读')).toBeDisabled()
  const changed = native('digest', 4)
  host.add(changed)
  await page.clock.fastForward(2300)
  await expect(page.getByText(/快照 4$/)).toBeVisible()
  await expect(reader).toHaveCount(0)
  await key(page, '查看简报')
  await expect(reader).toContainText('digest 私有正文 4')
  host.add(native('digest', 5, 'run-2'))
  await page.clock.fastForward(2300)
  await expect(page.getByText(/快照 5$/)).toBeVisible()
  await expect(reader).toHaveCount(0)
})

test('T48 superseded requests within one run', async ({ page, host }) => {
  host.add(native('digest'))
  await host.start()
  await expect(button(page, '查看简报')).toBeVisible()
  let resume!: () => void
  host.pausePage = () => new Promise(done => { resume = done })
  host.add(native('digest', 2))
  await key(page, '刷新目录')
  await expect.poll(() => typeof resume).toBe('function')
  host.pausePage = undefined
  host.add(native('digest', 3))
  await key(page, '刷新目录')
  await expect(page.getByText(/快照 3$/)).toBeVisible()
  resume()
  await key(page, '刷新目录')
  await expect.poll(() => host.calls('/services/digest/one-page').at(-1)?.headers()['if-none-match']).toBe('"digest-3"')
  await key(page, '查看简报')
  await expect(page.getByRole('dialog')).toContainText('digest 私有正文 3')
})

function finishedJob(revision: number) {
  const job = native('digest', revision)
  Object.assign(job.service, {
    runId: undefined, lastRunId: 'run-1', kind: 'job', desired: 'disabled', observed: 'failed',
    pid: undefined, capabilities: ['run'],
  })
  job.service.page!.freshness = job.detail.freshness = 'error'
  return job
}

test('T48 last job frame is bound and read only', async ({ page, host }) => {
  const job = finishedJob(1)
  host.add(job)
  await host.start()
  await expect(page.getByText(/上次有效快照/)).toBeVisible()
  await key(page, '查看简报')
  await expect(page.getByRole('dialog')).toContainText('digest 私有正文 1')
  await expect(button(page, '标记已读')).toBeDisabled()
  await page.keyboard.press('Escape')
  const empty = finishedJob(2)
  empty.service.observed = 'succeeded'
  empty.detail.snapshot = null
  host.add(empty)
  await key(page, '刷新目录')
  await expect(page.getByText(/缺少有效终帧/)).toBeVisible()
  await expect(button(page, '查看简报')).toHaveCount(0)
  await expect(button(page, '查看服务日志')).toBeEnabled()
})

test('T48 unbound job frames are unavailable', async ({ page, host }) => {
  const attempts = [{ lastRunId: undefined }, { lastRunId: 'run-2' }, { observed: 'running' }, { kind: 'worker' }]
  for (const [index, fields] of attempts.entries()) {
    const job = finishedJob(index + 1)
    Object.assign(job.service, fields)
    host.add(job)
    await host.start()
    await expect(page.getByText(/快照不匹配/)).toBeVisible()
    await expect(button(page, '查看简报')).toHaveCount(0)
  }
})
