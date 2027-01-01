import { test as base, expect, type Page, type Request } from '@playwright/test'
import type { Page as OnePage, ServiceView, Worker } from '../../contracts/types.gen'

export const attack = '<img src=x onerror="window.injected=true"><script>window.injected=true</script>'
export const sample = { at: '2026-01-01T10:00:00Z', cpuPct: 19.5, rssBytes: 134217728, scope: 'group', stale: false }
export const manifest: Worker = {
  apiVersion: 'hos.dev/v1', id: 'echo', version: '0.1.0', kind: 'worker',
  argv: ['/opt/demo/echo', '--foreground'], cwd: '/opt/demo', stopGraceSeconds: 10, restart: 'never',
}
export const worker: ServiceView = {
  id: 'echo', kind: 'worker', revision: 3, observed: 'running', desired: 'running', health: 'healthy',
  pid: 101, runId: 'run-1', capabilities: ['stop', 'restart'], sample,
}
export const managed = {
  ...worker, id: 'cache', kind: 'managed', desired: 'observed', observed: 'available', capabilities: [],
  adapterRef: 'local-cache@1.0.0', dependsOn: ['db'], lastError: '连接曾中断', runId: undefined, pid: undefined,
} satisfies ServiceView & { adapterRef: string, dependsOn: string[], lastError: string }

export function native(id: string, revision = 1, runId = 'run-1') {
  const heading = id === 'digest' ? '今日研究简报' : '等待处理的本地任务'
  const page: NonNullable<ServiceView['page']> = {
    source: 'native', revision, freshness: 'fresh', receivedAt: '2026-01-01T10:00:00Z',
    title: heading, state: id === 'digest' ? 'needs_review' : 'working',
  }
  const service: ServiceView = { ...worker, id, runId, page }
  const detail: OnePage = {
    ...page,
    snapshot: {
      version: 'hos.page/v1', serviceId: id, runId, sequence: revision, state: page.state!,
      title: heading, summary: '已整理 32 篇资料，提炼 6 条值得关注的进展。',
      stages: [{ label: '采集资料', status: 'done' }, { label: '交叉核对', status: 'done' }, { label: '审阅简报', status: 'active' }],
      metrics: [{ label: '今日采集', value: '32 篇' }, { label: '精选进展', value: '6 条' }, { label: '节省阅读', value: '42 分钟' }],
      report: { id: id + '-' + revision, label: '查看简报', text: attack + '\n' + id + ' 私有正文 ' + revision },
    },
  }
  return { service, detail }
}

const root = 'http://127.0.0.1:19191'
export class Host {
  services: ServiceView[] = []
  pages = new Map<string, OnePage | number>()
  requests: Request[] = []
  offline = false
  sessionStatus = 200
  directoryStatus = 200
  pauseList?: () => Promise<void>
  scope = 'machine-user-a'
  blocked = false
  operation = 'succeeded'
  pausePage?: (id: string) => Promise<void>
  pauseWrite?: () => Promise<void>
  errors: string[] = []
  constructor(private page: Page) {}

  add(...items: ReturnType<typeof native>[]) {
    for (const { service, detail } of items) {
      this.services = this.services.filter(item => item.id !== service.id).concat(service)
      this.pages.set(service.id, detail)
    }
  }

  async start(code = true) {
    await this.page.goto(root + (code ? '/#code=abc%2B123' : '/'))
  }

  calls(path: string) {
    return this.requests.filter(req => req.url().endsWith('/api/v1' + path))
  }

  async intercept() {
    this.page.on('pageerror', error => this.errors.push(error.message))
    // Intercept every request, including the initial HTML. No test contacts a host or a daemon.
    await this.page.context().route('**/*', async route => {
      const req = route.request()
      const url = new URL(req.url())
      if (url.origin !== root) {
        this.errors.push('unexpected origin')
        return route.abort()
      }
      if (['/', '/catalog.js', '/catalog.css', '/landscape.svg'].includes(url.pathname)) {
        const path = url.pathname === '/' ? '/index.html' : url.pathname
        return route.fulfill({ path: 'dist' + path, headers: {
          'Content-Security-Policy': "default-src 'self'; object-src 'none'; base-uri 'none'; frame-src 'none'",
        } })
      }
      this.requests.push(req)
      const path = url.pathname.replace(/^\/api\/v1/, '')
      const problem = (status: number) => route.fulfill({ status, json: { error: {
        code: 'REJECTED', message: '请求未获许可', retryable: false, requestId: 'req', details: { ids: ['client-a'] },
      } } })
      if (this.offline) return route.abort('internetdisconnected')
      if (path === '/session') {
        if (this.sessionStatus !== 200) return problem(this.sessionStatus)
        return route.fulfill({ json: { csrf: 'session-token', scope: this.scope } })
      }
      if (path === '/services') {
        if (this.directoryStatus !== 200) return problem(this.directoryStatus)
        await this.pauseList?.()
        return route.fulfill({ json: { items: this.services } })
      }
      if (path.endsWith('/one-page')) {
        const id = path.split('/')[2]
        const result = this.pages.get(id)
        if (!result || typeof result === 'number') return problem(result || 404)
        const etag = '"' + id + '-' + result.revision + '"'
        if (req.headers()['if-none-match'] === etag) return route.fulfill({ status: 304 })
        await this.pausePage?.(id)
        return route.fulfill({ json: result, headers: { ETag: etag } })
      }
      if (path.endsWith('/logs')) return route.fulfill({ json: { lines: ['服务已就绪', attack] } })
      if (path === '/validate') {
        const valid = req.postData()?.includes('echo')
        return route.fulfill({ json: valid ? { valid, warnings: ['请核对可执行文件'], fieldErrors: [], manifest }
          : { valid: false, fieldErrors: ['清单格式无效'], warnings: [] } })
      }
      if (path === '/services/echo' && req.method() === 'PUT') {
        if (this.services.length || this.blocked) return problem(412)
        this.services = [{ ...worker, runId: undefined, pid: undefined, observed: 'stopped', desired: 'stopped', capabilities: ['start'] }]
        return route.fulfill({ status: 201, json: { id: worker.id, revision: 3, digest: 'digest' } })
      }
      if (path === '/services/echo/actions') {
        if (this.blocked) return problem(409)
        await this.pauseWrite?.()
        if (this.operation === 'succeeded') {
          this.services = req.postDataJSON().action === 'stop' ?
            [{ ...worker, observed: 'stopped', desired: 'stopped', capabilities: ['start'], runId: undefined, pid: undefined }] : [worker]
        }
        return route.fulfill({ status: 202, json: { operationId: 'op-1' } })
      }
      if (path === '/operations/op-1') {
        return route.fulfill({ json: { state: this.operation, operationId: 'op-1',
          error: this.operation === 'failed' ? { code: 'RUN', message: '启动受阻', retryable: false, requestId: 'req' } : undefined } })
      }
      this.errors.push('unexpected API ' + path)
      return route.abort()
    })
  }
}

export const test = base.extend<{ host: Host }>({
  host: async ({ page }, use) => {
    const host = new Host(page)
    await host.intercept()
    await use(host)
    expect(host.errors).toEqual([])
  },
})

export { expect }
