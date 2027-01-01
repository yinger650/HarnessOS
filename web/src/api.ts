import type {
  Accepted, Action, Applied, Failure, Logs, Manifest, Operation, Page, Problem, ServiceList, ServiceView, Validation,
} from '../../contracts/types.gen'

export type Service = ServiceView & {
  lastRunId?: string
  dependsOn?: string[]
  healthPort?: number
  lastError?: string
  adapterRef?: string
}
export type Check = Validation & { manifest?: Manifest }
export type Session = { csrf: string, scope?: string }

export function describe(error: unknown) {
  return error instanceof Error ? error.message : '请求失败，请刷新目录。'
}

export class Rejection extends Error {
  constructor(readonly status: number, problem?: Problem) {
    const ids = problem?.details?.ids
    const help = status === 412 ? '服务已存在或版本已变化，请刷新目录并核对服务 ID。'
      : status === 403 ? '无权查看或执行此操作，请检查本机权限。'
      : status === 401 ? '会话已过期。' : problem?.message || '请求失败（' + status + '）'
    super(help + (Array.isArray(ids) ? ' 相关服务：' + ids.join('、') : ''))
  }
}

async function request(path: string, init: RequestInit, expired?: () => void) {
  const timeout = AbortSignal.timeout(5000)
  const signal = init.signal ? AbortSignal.any([timeout, init.signal]) : timeout
  let response: Response
  try {
    response = await fetch('/api/v1' + path, {
      credentials: 'same-origin', mode: 'same-origin', redirect: 'error', cache: 'no-store', ...init, signal,
    })
  } catch {
    throw new Error(timeout.aborted ? '请求超时，请检查本机连接。' : '无法连接本机，请检查 hosd。')
  }
  if (!response.ok && response.status !== 304) {
    if (response.status === 401) expired?.()
    const body = await response.json().catch(() => null) as Failure | null
    throw new Rejection(response.status, body?.error)
  }
  return response
}

// Exchange exactly once, outside component lifetimes. The fragment is cleared before any network I/O.
export async function openSession(): Promise<Session> {
  const code = new URLSearchParams(location.hash.slice(1)).get('code')
  if (location.hash) history.replaceState(null, '', location.pathname + location.search)
  const response = await request('/session', code === null ? {} : {
    method: 'POST', body: JSON.stringify({ code }), headers: { 'Content-Type': 'application/json' },
  })
  const session: Session = await response.json()
  if (!session?.csrf) throw new Error('会话不可用。')
  return session
}

export const servicePath = (id: string) => '/services/' + encodeURIComponent(id)

export class Client {
  constructor(private session: Session, private expired: () => void) {}

  private async get<T>(path: string, signal?: AbortSignal): Promise<T> {
    const response = await request(path, { signal }, this.expired)
    return response.json()
  }

  private async write<T>(path: string, body: string, options: {
    method?: 'PUT', format?: 'application/yaml', revision?: number, create?: boolean,
  } = {}): Promise<T> {
    const headers = new Headers({
      'Content-Type': options.format || 'application/json',
      'X-CSRF-Token': this.session.csrf,
      'Idempotency-Key': crypto.randomUUID(),
    })
    if (options.create) headers.set('If-None-Match', '*')
    if (options.revision !== undefined) headers.set('If-Match', '"' + options.revision + '"')
    const response = await request(path, { method: options.method || 'POST', body, headers }, this.expired)
    return response.json()
  }

  async list(signal: AbortSignal) {
    const items: Service[] = []
    const seen = new Set<string>()
    let query = ''
    do {
      if (seen.has(query)) throw new Error('目录分页异常。')
      seen.add(query)
      const batch = await this.get<ServiceList>('/services' + query, signal)
      items.push(...batch.items)
      query = batch.nextCursor ? '?cursor=' + encodeURIComponent(batch.nextCursor) : ''
    } while (query)
    return items
  }

  async onePage(id: string, signal: AbortSignal, etag?: string) {
    const response = await request(servicePath(id) + '/one-page', {
      signal, headers: etag ? { 'If-None-Match': etag } : {},
    }, this.expired)
    if (response.status === 304 && etag) return null
    return { data: await response.json() as Page, etag: response.headers.get('ETag') || undefined }
  }

  validate(text: string) {
    // Send the original document, including JSON input. Only the host parses and validates it.
    return this.write<Check>('/validate', text, { format: 'application/yaml' })
  }

  register(manifest: Manifest) {
    return this.write<Applied>(servicePath(manifest.id), JSON.stringify(manifest), { method: 'PUT', create: true })
  }

  logs(id: string, signal: AbortSignal) {
    return this.get<Logs>(servicePath(id) + '/logs?tail=50', signal)
  }

  async act(service: Service, intent: Action) {
    const body = JSON.stringify({ ...intent, expectedRunId: service.runId })
    const { operationId } = await this.write<Accepted>(
      servicePath(service.id) + '/actions', body, { revision: service.revision },
    )
    const deadline = Date.now() + 15000
    do {
      let operation: Operation
      try {
        operation = await this.get('/operations/' + encodeURIComponent(operationId))
      } catch {
        break
      }
      if (operation.state === 'succeeded') return
      if (operation.state === 'failed') throw new Rejection(409, operation.error)
      await new Promise(resolve => setTimeout(resolve, 500))
    } while (Date.now() < deadline)
    throw new Error('结果尚未确认，请核对操作 ' + operationId + '。')
  }
}
