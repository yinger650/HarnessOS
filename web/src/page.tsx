import { useState } from 'react'
import { ArrowRight, Check, Circle, CircleAlert, CircleCheck, Clock, FileText, ScrollText, SlidersHorizontal } from 'lucide-react'
import type { Snapshot, SnapshotReport } from '../../contracts/types.gen'
import type { Client, Service } from './api'
import { clock, Drawer, Fields, health, kind, Mark, source, Status } from './ui'
import { finishedJob, remember, stored, useOnePage } from './sync'

type Selected = { service: Service, details: () => void, logs: () => void, online: boolean }

function Report({ report, readOnly, preference, reason }: {
  report: SnapshotReport, readOnly: boolean, preference?: string, reason?: string,
}) {
  const [open, setOpen] = useState(false)
  const [read, setRead] = useState(() => stored(preference) === report.id)
  return <div className="report">
    <button className="ink" onClick={() => setOpen(true)}>{report.label}<ArrowRight /></button>
    {read && <span>本机已读</span>}
    {open && <Drawer title={report.label} close={() => setOpen(false)}>
      <p><FileText /> {report.id}</p>
      {readOnly && <p className="notice">{reason || '仅供查阅'}</p>}
      <pre className="body-text" tabIndex={0}>{report.text}</pre>
      <footer>
        <small>已读标记仅保存在本机</small>
        <button disabled={read || readOnly} className="primary" onClick={() => {
          remember(preference, report.id)
          setRead(true)
        }}><Check />{read ? '本机已读' : '标记已读'}</button>
      </footer>
    </Drawer>}
  </div>
}

const steps = {
  done: { icon: CircleCheck, label: '已完成' }, failed: { icon: CircleAlert, label: '失败' },
  active: { icon: Clock, label: '进行中' }, waiting: { icon: Circle, label: '等待中' },
}

function Stages({ stages }: { stages: NonNullable<Snapshot['stages']> }) {
  return <section className="stages">
    <h3>本次任务</h3>
    <ol>{stages.map(({ label, status }, index) => {
      const Icon = steps[status].icon
      return <li key={index} className={status}>
        <Icon aria-hidden="true" /><div><strong>{label}</strong><small>{steps[status].label}</small></div>
      </li>
    })}</ol>
  </section>
}

const freshness = {
  fresh: '最近更新', history: '上次完成时间', waiting: '等待首帧',
  error: '页面异常', stale: '已过期',
}

export function Native({ service, client, online, scope, logs }: Selected & { client: Client, scope?: string }) {
  const { data, error } = useOnePage(client, service, online)
  const snapshot = data?.snapshot
  const meta = service.page!
  const displayed = data ?? meta
  const stale = !online || error || [meta, displayed].some(item => item.freshness === 'error' || item.freshness === 'stale')
  const reason = !online ? '连接已断开' : error || freshness[displayed.freshness]
  const time = displayed.receivedAt && clock(displayed.receivedAt)
  const preference = scope ? JSON.stringify(['hos.read', scope, service.id]) : undefined
  if (!snapshot) {
    const message = error || (!online ? '连接已断开' : !data ? '正在读取概括页…'
      : data.freshness === 'error' && finishedJob(service) ? '页面异常，缺少有效终帧'
      : data.freshness === 'waiting' ? '等待首帧' : '暂时没有可用快照')
    return <section className="quiet">
      <FileText /><h3>{message}</h3>
      <p>{service.lastError || (finishedJob(service) ? '任务已退出，请查看日志核对结果。' : '应用提交有效快照后，概括页会自动更新。')}</p>
      <button disabled={!online} onClick={logs}><ScrollText />查看服务日志</button>
    </section>
  }

  return <>
    {stale && <p className="notice" role="status">{reason} · 上次有效快照，仅供查阅</p>}
    <div className="story">
      <section className={snapshot.summary.length > 100 || snapshot.title.length > 32 ? 'hero long' : 'hero'}>
        <span className="eyebrow">HOS &nbsp; / &nbsp; {service.id}</span>
        <h3>{snapshot.title}</h3>
        <p>{snapshot.summary}</p>
        {snapshot.report && <Report key={snapshot.report.id} report={snapshot.report}
          readOnly={Boolean(stale)} reason={reason} preference={preference} />}
      </section>
      {Boolean(snapshot.stages?.length) && <Stages stages={snapshot.stages!} />}
    </div>
    {Boolean(snapshot.metrics?.length) && <dl className="numbers">
      {snapshot.metrics!.map(({ label, value }, index) => <div key={index}><dt>{label}</dt><dd>{value}</dd></div>)}
    </dl>}
    <small className="caption">{freshness[displayed.freshness]} {time} · {snapshot.runId} · 快照 {displayed.revision}</small>
  </>
}

export function Basic({ service, logs, online }: Selected) {
  const managed = service.kind === 'managed'
  return <section className="basic">
    <div className="row"><h3>{managed ? '连接概况' : '进程概况'}</h3>
      <button onClick={logs} disabled={!online}><ScrollText />查看服务日志</button>
    </div>
    <Fields values={[
      [managed ? '连接状态' : '进程状态', <Status service={service} />],
      ['来源', service.adapterRef || (service.page ? source[service.page.source] : kind[service.kind])],
      ['健康状态', health[service.health]],
      ['服务依赖', service.dependsOn?.join('、') || '无'],
      ['最近错误', service.lastError || '无记录'],
      [managed ? '权限' : '实例 ID', managed ? '只读' : service.runId || '无'],
    ]} />
  </section>
}

export function Overview({ client, scope, ...selected }: Selected & { client: Client, scope?: string }) {
  const { service, details } = selected
  const { id, page, runId } = service
  const ai = page?.source === 'native'
  const identity = runId === undefined ? [id, service.kind, service.observed, service.lastRunId ?? page?.revision] : [id, runId]
  return <article className="panel" aria-label="服务概括">
    <header>
      <Mark service={service} />
      <div className="identity"><h2>{id}</h2>
        <div className="meta">
          <span>{ai ? source.native : kind[service.kind]}</span>
          <Status service={service} />{ai && page.state && <Status service={service} task />}
        </div>
      </div>
      <button onClick={details}><SlidersHorizontal />运行详情</button>
    </header>
    {ai ? <Native key={JSON.stringify(identity)}
        {...selected} client={client} scope={scope} /> : <Basic {...selected} />}
  </article>
}
