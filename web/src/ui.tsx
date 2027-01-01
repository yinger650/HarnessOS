import { useLayoutEffect, useRef, type ReactNode } from 'react'
import { Bot, Boxes, CalendarClock, SquareTerminal, X } from 'lucide-react'
import type { Service } from './api'

const observed = {
  stopped: '已停止', starting: '启动中', running: '运行中', stopping: '停止中',
  backoff: '等待重试', failed: '运行失败', unknown: '归属未知', idle: '空闲',
  succeeded: '已退出', available: '可连接', unavailable: '无法连接',
}
const business = {
  idle: '等待任务', working: '处理中', needs_review: '等待审阅',
  blocked: '任务受阻', succeeded: '已完成', failed: '任务失败',
}
export const health = { unknown: '未知', healthy: '健康', degraded: '异常' }
export const source = { native: '原生 AI 应用', adapter: '公共适配器', fallback: '基础服务' }
export const kind = { worker: '常驻进程', job: '定时任务', managed: '公共服务' }

export function clock(time?: string | Date) {
  if (!time) return '未知'
  const date = new Date(time)
  return isNaN(date.getTime()) ? '未知' : date.toLocaleString('zh-CN', { hour12: false })
}

export function metrics({ sample }: Service) {
  const { cpuPct, rssBytes } = sample?.stale ? {} : sample || {}
  return {
    cpu: cpuPct == null ? '未知' : Number(cpuPct.toFixed(1)) + '%',
    rss: rssBytes == null ? '未知' : Number((rssBytes / 1048576).toFixed(1)) + ' MiB',
  }
}

export function Mark({ service }: { service: Service }) {
  const ai = service.page?.source === 'native'
  const Icon = ai ? Bot : { worker: SquareTerminal, job: CalendarClock, managed: Boxes }[service.kind]
  return <span className={'mark ' + (ai ? 'ai' : service.kind)}><Icon aria-hidden="true" /></span>
}

export function Status({ service, task = false }: { service: Service, task?: boolean }) {
  const { observed: state, page } = service
  const summary = task && page?.source === 'native' ? page : undefined
  const taskState = summary?.state
  const label = summary?.freshness === 'stale' ? '已过期' : summary?.freshness === 'error' ? '页面异常'
    : taskState !== undefined ? (typeof taskState === 'string' && Object.hasOwn(business, taskState)
      ? business[taskState] : '页面异常')
    : Object.hasOwn(observed, state) ? observed[state] : '状态未知'
  const tone = ['过期', '异常', '失败', '受阻', '无法'].some(term => label.includes(term)) ? 'bad'
    : ['已完成', '可连接', '运行中', '处理中'].includes(label) ? 'good'
    : ['等待审阅', '启动中', '等待重试'].includes(label) ? 'warm' : ''
  return <span className={'status ' + tone}>{label}</span>
}

export function Fields({ values }: { values: [string, ReactNode][] }) {
  return <dl className="fields">{values.map(([label, value]) =>
    <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl>
}

export type Close = { close: () => void }

export function Drawer({ title, close, children }: Close & { title: string, children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null)
  useLayoutEffect(() => {
    const dialog = ref.current!
    dialog.showModal()
    dialog.querySelector('textarea')?.focus()
    return () => dialog.close()
  }, [])
  return <dialog ref={ref} aria-labelledby="drawer-title" onCancel={close}
    onClick={event => { if (event.target === event.currentTarget) close() }}>
    <div className="drawer">
      <header><h2 id="drawer-title">{title}</h2>
        <button className="icon" aria-label="关闭" onClick={close}><X /></button>
      </header>
      {children}
    </div>
  </dialog>
}
