import { useEffect, useRef, useState } from 'react'
import { Check, FileCheck, FileUp, Play, RefreshCw, RotateCw, ScrollText, Square } from 'lucide-react'
import type { Action, Manifest } from '../../contracts/types.gen'
import { Client, describe, type Check as Validation, type Service } from './api'
import { clock, Drawer, Fields, health, kind, metrics, Status, type Close } from './ui'

type Common = Close & { client: Client, online: boolean }

function Preview({ manifest }: { manifest: Manifest }) {
  return <>
    <h3><FileCheck />核对注册信息</h3>
    <Fields values={[
      ['服务 ID', manifest.id], ['服务类型', kind[manifest.kind]], ['版本', manifest.version],
      ...(manifest.kind === 'managed' ? [['适配器', manifest.adapterRef]] :
        [['可执行文件', manifest.argv[0]], ['工作目录', manifest.cwd], ['依赖', manifest.dependsOn?.join('、') || '无']]
      ) as [string, string][],
    ]} />
  </>
}

const maxSize = 64 * 1024
export function AddService({ client, online, close, added }: Common & { added: (id: string) => void }) {
  const [text, setText] = useState('')
  const [check, setCheck] = useState<Validation>()
  const [error, setError] = useState('')
  const [pending, setPending] = useState(false)
  const focus = useRef<HTMLButtonElement>(null)
  const manifest = check?.valid ? check.manifest : undefined

  useEffect(() => { if (manifest) focus.current?.focus() }, [manifest])

  function edit(value: string) {
    setText(value)
    setCheck(undefined)
    setError(new TextEncoder().encode(value).length > maxSize ? '文件不能超过 64 KiB。' : '')
  }

  async function load(file: File) {
    edit('')
    if (file.size > maxSize) return setError('文件不能超过 64 KiB。')
    setPending(true)
    try {
      edit(new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer()))
    } catch {
      setError('无法读取文件，请使用 UTF-8 编码。')
    } finally { setPending(false) }
  }

  async function submit() {
    if (pending || !online) return
    setPending(true)
    setError('')
    try {
      if (manifest) {
        const result = await client.register(manifest)
        added(result.id)
      } else {
        const result = await client.validate(text)
        if (result.valid && !result.manifest) throw new Error('未收到预检清单，请核对 hosd 版本。')
        setCheck(result)
      }
    } catch (reason) {
      setError(describe(reason))
      setCheck(undefined)
    } finally { setPending(false) }
  }

  return <Drawer title="添加服务" close={close}>
    <p>导入 YAML 或 JSON 清单，核对路径后再注册。注册不会自动启动服务。</p>
    <div className="row">
      <label className="strong" htmlFor="manifest">服务清单</label>
      <label className="file"><FileUp />选择文件
        <input type="file" accept=".json,.yaml,.yml" disabled={pending} onChange={event => {
          const file = event.target.files?.[0]
          event.target.value = ''
          if (file) void load(file)
        }} />
      </label>
    </div>
    <textarea id="manifest" disabled={pending} value={text} onChange={event => edit(event.target.value)}
      placeholder="在这里粘贴清单内容" spellCheck={false} aria-describedby="format" />
    <small id="format">UTF-8 · 最大 64 KiB · 请勿粘贴明文密钥</small>
    {manifest && <Preview manifest={manifest} />}
    {check?.warnings.map((item, i) => <p key={i} className="notice">{item}</p>)}
    {check && !check.valid && <p role="alert">{check.fieldErrors.join('、') || '预检未通过，请核对清单。'}</p>}
    {error && <p role="alert">{error}</p>}
    {!online && <p role="alert">已断开连接，暂时无法提交。</p>}
    <footer>
      <button onClick={close}>取消</button>
      <button className="primary" ref={focus} onClick={submit}
        disabled={pending || !online || !text.trim() || new TextEncoder().encode(text).length > maxSize}>
        <Check />{pending ? '处理中…' : manifest ? '确认注册' : '预检清单'}
      </button>
    </footer>
  </Drawer>
}

function Logs({ client, id, online }: Pick<Common, 'client' | 'online'> & { id: string }) {
  const [lines, setLines] = useState<string[]>()
  const [error, setError] = useState('')
  const [version, reload] = useState(0)
  useEffect(() => {
    if (!online) return
    const controller = new AbortController()
    const { signal } = controller
    setError('')
    client.logs(id, signal).then(result => {
      if (!signal.aborted) setLines(result.lines)
    }).catch(reason => {
      if (!signal.aborted) { setLines(undefined); setError(describe(reason)) }
    })
    return () => controller.abort()
  }, [client, id, online, version])
  return <section>
    <div className="row">
      <h3>最近 50 行日志</h3>
      <button className="icon" aria-label="刷新日志" disabled={!online} onClick={() => reload(version + 1)}><RefreshCw /></button>
    </div>
    {error ? <p role="alert">{error}</p> :
      <pre className="logs" aria-label="服务日志" tabIndex={0}>
        {lines ? lines.join('\n') || '暂无日志' : online ? '读取中…' : '无法读取日志'}
      </pre>}
  </section>
}

const names = { start: '启动', stop: '停止', restart: '重启', run: '运行一次' }
const icons = { start: Play, stop: Square, restart: RotateCw, run: Play }

function Controls({ service, client, disabled, refresh }: {
  service: Service, client: Client, disabled: boolean, refresh: () => void,
}) {
  const [confirm, setConfirm] = useState<Action['action']>()
  const [logicalKey, setKey] = useState('')
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const [outcome, setOutcome] = useState('')
  const label = service.kind === 'job' ? { ...names, start: '启用计划', stop: '停用计划' } : names
  const available = (Object.keys(names) as Action['action'][]).filter(action =>
    service.capabilities.includes(action) && (action !== 'run' || service.kind === 'job'))

  async function perform(action: Action['action']) {
    if (disabled || pending || !available.includes(action)) return
    setPending(true)
    setConfirm(undefined)
    setError('')
    setOutcome('')
    try {
      await client.act(service, action === 'run' ? { action, logicalKey } : { action })
      setOutcome(label[action] + '操作已完成。')
    } catch (reason) {
      setError(describe(reason))
    } finally {
      setPending(false)
      refresh()
    }
  }

  if (!available.length) return <p>当前服务不支持控制操作。</p>
  return <section>
    {confirm && available.includes(confirm) ? <div className="confirm">
      <strong>确认{label[confirm]} {service.id}？</strong>
      {confirm === 'run' && <label>运行键
        <input value={logicalKey} onChange={event => setKey(event.target.value)} />
      </label>}
      <div className="actions">
        <button onClick={() => setConfirm(undefined)}>取消</button>
        <button className="danger" disabled={disabled || (confirm === 'run' && !logicalKey.trim())}
          onClick={() => perform(confirm)}>确认{label[confirm]}</button>
      </div>
    </div> : <div className="actions">
      {available.map(action => {
        const Icon = icons[action]
        return <button key={action} disabled={disabled || pending}
          className={action === 'start' ? 'primary' : action === 'stop' ? 'danger' : ''}
          onClick={() => action === 'start' ? perform(action) : setConfirm(action)}>
          <Icon />{label[action]}
        </button>
      })}
    </div>}
    <div role="status">{pending ? '正在等待操作结果…' : outcome}</div>
    {error && <p role="alert">{error}</p>}
  </section>
}

export function Details({ service, client, close, online, lastSync, refresh, logsOpen }: Common & {
  service: Service, lastSync?: Date, refresh: () => void, logsOpen: boolean,
}) {
  const [logs, showLogs] = useState(logsOpen)
  const { cpu, rss } = metrics(service)
  const { id, revision, activeRevision, sample, observed, page } = service
  const readOnly = !online || observed === 'unknown' || service.kind === 'managed' ||
    page?.freshness === 'stale' || page?.freshness === 'error'
  return <Drawer title="运行详情" close={close}>
    <div className="row"><h3>{id}</h3><Status service={service} /></div>
    {!online ? <p role="alert">连接已断开，仅供查看。上次同步 {clock(lastSync)}</p> :
      readOnly && <p className="notice">当前服务只读，无法修改运行状态。</p>}
    <Fields values={[
      ['健康状态', health[service.health]], ['服务类型', kind[service.kind]],
      ['实例 ID', service.runId || '无'], ['PID', service.pid ?? '无'],
      ['CPU', cpu], ['内存 RSS', rss],
      ['注册版本', revision], ['运行版本', activeRevision ?? '无'],
      ['依赖', service.dependsOn?.join('、') || '无'], ['健康端口', service.healthPort ?? '未提供'],
    ]} />
    {sample && <small>{sample.stale ? '采样已过期' : '最近采样'} · {clock(sample.at)} {sample.reason}</small>}
    {service.lastError && <p role="alert">{service.lastError}</p>}
    {service.kind !== 'managed' && <Controls key={JSON.stringify([id, revision, service.runId])}
      service={service} client={client} disabled={readOnly} refresh={refresh} />}
    {logs ? <Logs key={service.runId} client={client} id={id} online={online} /> :
      <button disabled={!online} onClick={() => showLogs(true)}><ScrollText />查看日志</button>}
  </Drawer>
}
