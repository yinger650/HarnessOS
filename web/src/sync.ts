import { useCallback, useEffect, useRef, useState } from 'react'
import type { Page, Snapshot } from '../../contracts/types.gen'
import { Client, describe, Rejection, type Service } from './api'

export function stored(key?: string) {
  try { return key ? localStorage.getItem(key) : null } catch { return null }
}

export function remember(key: string | undefined, id: string) {
  if (key) try { localStorage.setItem(key, id) } catch { /* Storage may be unavailable in private mode. */ }
}

type Directory = { items?: Service[], lastSync?: Date, error?: string }

export function useDirectory(client: Client) {
  const [directory, update] = useState<Directory>({})
  const [epoch, advance] = useState(0)
  const refresh = useCallback(() => advance(value => value + 1), [])
  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    let timer: ReturnType<typeof setTimeout>
    const offline = () => update(previous => ({ ...previous, error: '本机连接已断开。' }))
    const poll = async () => {
      try {
        const items = await client.list(signal)
        if (!signal.aborted) update({ items, lastSync: new Date() })
      } catch (error) {
        // An authorization failure revokes visibility, even if a report or log is already open.
        if (!signal.aborted) {
          if (error instanceof Rejection && [401, 403].includes(error.status)) update({ error: describe(error) })
          else update(previous => ({ ...previous, error: describe(error) }))
        }
      }
      if (!signal.aborted) timer = setTimeout(poll, 2000)
    }
    void poll()
    window.addEventListener('offline', offline, { signal })
    window.addEventListener('online', refresh, { signal })
    return () => { clearTimeout(timer); controller.abort() }
  }, [client, epoch, refresh])
  return { ...directory, refresh }
}

const text = (value: unknown) => typeof value === 'string' && value.length > 0

function renderable(snapshot: Snapshot) {
  const { title, summary, state, stages, metrics, report } = snapshot
  return snapshot.version === 'hos.page/v1' && text(snapshot.runId) && text(title) && text(summary)
    && ['idle', 'working', 'needs_review', 'blocked', 'succeeded', 'failed'].includes(state)
    && (stages === undefined || (Array.isArray(stages) && stages.length <= 6 &&
      stages.every(item => text(item?.label) && ['done', 'active', 'waiting', 'failed'].includes(item.status))))
    && (metrics === undefined || (Array.isArray(metrics) && metrics.length <= 3 &&
      metrics.every(item => text(item?.label) && text(item.value))))
    && (report === undefined || (text(report?.id) && text(report.label) && text(report.text)))
}

export function finishedJob(service: Service) {
  return service.runId === undefined && service.kind === 'job' &&
    (service.observed === 'failed' || service.observed === 'succeeded')
}

function matchesRun(service: Service, frame: Snapshot, freshness: Page['freshness']) {
  if (service.runId !== undefined) return frame.runId === service.runId
  // The original history contract does not require lastRunId. An error frame always does.
  if (freshness === 'history') return service.lastRunId === undefined || frame.runId === service.lastRunId
  return freshness === 'error' && finishedJob(service) && frame.runId === service.lastRunId
}

function verify(data: Page, service: Service) {
  const { page } = service
  if (!data || !page || data.source !== 'native' || data.revision !== page.revision ||
    data.freshness !== page.freshness) return '快照不匹配，请等待目录同步。'
  const frame = data.snapshot
  if (frame === null) return
  if (!frame || !renderable(frame)) return '快照格式异常，无法显示内容。'
  if (frame.serviceId !== service.id || !matchesRun(service, frame, data.freshness) ||
    (page.title !== undefined && page.title !== frame.title) || (page.state !== undefined && page.state !== frame.state)) {
    return '快照不匹配，请等待目录同步。'
  }
}

type PageResult = { data?: Page, error?: string }

// A heartbeat invalidates the request and ETag, not the reader of an unchanged report.
export function useOnePage(client: Client, service: Service, online: boolean) {
  const [result, update] = useState<PageResult>({})
  const request = useRef<AbortController | null>(null)
  const etag = useRef<string | undefined>(undefined)
  useEffect(() => () => {
    request.current?.abort()
    request.current = null
    etag.current = undefined
  }, [service.page?.revision, service.page?.freshness])
  useEffect(() => {
    if (!online || request.current) return
    const controller = new AbortController()
    request.current = controller
    client.onePage(service.id, controller.signal, etag.current).then(response => {
      if (controller.signal.aborted) return
      if (!response) {
        update(previous => ({ data: previous.data }))
        return
      }
      const error = verify(response.data, service)
      if (error) {
        etag.current = undefined
        update({ error })
      } else {
        etag.current = response.etag
        update({ data: response.data })
      }
    }).catch(error => {
      if (controller.signal.aborted) return
      const denied = error instanceof Rejection && [401, 403, 404].includes(error.status)
      if (denied) etag.current = undefined
      update(previous => ({ data: denied ? undefined : previous.data, error: describe(error) }))
    }).finally(() => {
      if (request.current === controller) request.current = null
    })
  }, [client, service, online])
  return result
}
