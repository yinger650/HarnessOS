import { useEffect, useMemo, useRef, useState } from 'react'
import { createRoot } from 'react-dom/client'
import {
  BookOpen, Boxes, CheckCheck, FileInput, Layers, LayoutDashboard, Monitor,
  Plus, RefreshCw, ScrollText, ShieldCheck, SlidersHorizontal,
} from 'lucide-react'
import { Client, describe, openSession, type Service, type Session } from './api'
import { AddService, Details } from './drawers'
import { Overview } from './page'
import { remember, stored, useDirectory } from './sync'
import { clock, Drawer, kind, Mark, metrics, Status } from './ui'
import './catalog.css'

type DrawerName = 'add' | 'details' | 'logs' | 'help'
const priority = (service: Service) => ['needs_review', 'blocked', 'failed'].includes(service.page?.state || '')

function Brand() {
  return <div className="brand"><Layers aria-hidden="true" />HOS</div>
}

function Connect({ error }: { error?: string }) {
  return <main className="connect">
    <Brand />
    {error ? <>
      <h1>连接本机工作台</h1>
      <p role="alert">{error}</p>
      <p>请在本机运行 <code>hos ui</code> 重新登录。</p>
      <button onClick={() => location.reload()}><RefreshCw />重新连接</button>
    </> : <h1>正在连接本机…</h1>}
  </main>
}

function Guide() {
  return <ol className="guide">
    <li><FileInput /><div><h3>导入清单</h3><p>选择 YAML 或 JSON 文件，也可以直接粘贴清单。</p></div></li>
    <li><CheckCheck /><div><h3>预检并注册</h3><p>核对可执行文件与工作目录，只注册可信服务。</p></div></li>
    <li><SlidersHorizontal /><div><h3>按需启动</h3><p>进入运行详情启动服务，跟踪状态并查阅日志。</p></div></li>
  </ol>
}

type Selection = { items: Service[], active: Service, choose: (id: string) => void }

function Cards({ items, active, choose, label }: Selection & { label: string }) {
  if (!items.length) return null
  return <section aria-label={label} className="cards">
    {items.map(item => <button className="card" key={item.id} aria-pressed={item.id === active.id}
      onClick={() => choose(item.id)}>
      <Mark service={item} />
      <span className="summary"><strong>{item.id}</strong><Status service={item} task /></span>
    </button>)}
  </section>
}

function Management({ items, choose, details }: Selection & { details: () => void }) {
  return <section className="management">
    {items.map(item => {
      const { cpu, rss } = metrics(item)
      return <button key={item.id} onClick={() => { choose(item.id); details() }}>
        <Mark service={item} />
        <span className="summary"><strong>{item.id}</strong><small>{kind[item.kind]}</small></span>
        <Status service={item} />
        <span>CPU <strong>{cpu}</strong></span>
        <span>内存 <strong>{rss}</strong></span>
        <SlidersHorizontal />
      </button>
    })}
  </section>
}

function Workspace({ session, expired }: { session: Session, expired: () => void }) {
  const client = useMemo(() => new Client(session, expired), [session, expired])
  const { items, lastSync, error, refresh } = useDirectory(client)
  const preference = session.scope ? JSON.stringify(['hos.selected', session.scope]) : undefined
  const [selected, setSelected] = useState(() => stored(preference))
  const addButton = useRef<HTMLButtonElement>(null)
  const registered = useRef<string | null>(null)
  const [management, manage] = useState(false)
  const [drawer, open] = useState<DrawerName>()
  const close = () => open(undefined)
  const details = () => open('details')
  const logs = () => open('logs')
  const choose = (id: string) => { setSelected(id); remember(preference, id) }
  const online = Boolean(items && !error)
  const active = items?.find(item => item.id === selected)
  const primary = items?.filter(item => item.kind !== 'managed') || []
  const shared = items?.filter(item => item.kind === 'managed') || []
  const running = primary.filter(service => service.observed === 'running')
  const workers = running.filter(service => service.kind === 'worker').length

  useEffect(() => {
    if (!active && (drawer === 'details' || drawer === 'logs')) close()
    if (registered.current && items) {
      registered.current = null
      if (document.activeElement === document.body) addButton.current?.focus()
    }
    if (items && !active) {
      setSelected((items.find(priority) || primary[0] || items[0])?.id || null)
    }
  }, [items])

  const add = <button ref={addButton} className="primary" disabled={!online} onClick={() => open('add')}><Plus />添加服务</button>
  const selection = items && active && { items, active, choose }
  const overview = active && <Overview service={active} details={details} logs={logs}
    online={online} client={client} scope={session.scope} />
  const publicCards = selection && shared.length > 0 && <>
    <h2 className="group-title">公共服务 <small>{shared.length}</small></h2>
    <Cards {...selection} label="公共服务" items={shared} />
  </>
  return <div className="app">
    <aside>
      <Brand />
      <nav aria-label="工作台">
        <small>工作台</small>
        <button aria-current={management ? undefined : 'page'} onClick={() => manage(false)}><LayoutDashboard />服务目录</button>
        <button aria-current={management ? 'page' : undefined} onClick={() => manage(true)}><Boxes />服务管理</button>
        <button disabled={!active} onClick={logs}><ScrollText />服务日志</button>
      </nav>
      <div className="support">
        <button onClick={() => open('help')}><BookOpen />使用指南</button>
        <small>HarnessOS · 本机工作台</small>
      </div>
    </aside>
    <div className="workspace">
      <header className="topbar">
        <div><Monitor />本机<span className={'status ' + (online ? 'good' : error ? 'bad' : '')}>
          {online ? '在线' : error ? '已断开' : '连接中'}
        </span></div>
        <div>
          <small>{online && lastSync ? '最近同步 ' + lastSync.toLocaleTimeString('zh-CN', { hour12: false }) : ''}</small>
          <button className="icon" aria-label="刷新目录" title="刷新目录" onClick={refresh}><RefreshCw /></button>
        </div>
      </header>
      <main>
        {error && <p role="alert">{error} {lastSync ? '数据已过期，仅供查看。上次同步 ' + clock(lastSync) : '请刷新目录重试。'}</p>}
        <div className="heading">
          <h1>{management ? '服务管理' : '服务目录'}</h1>
          {!!items?.length && <small>{items.length} 个服务 · {workers} 个常驻运行中 · {running.length - workers} 个任务执行中</small>}
          {!!items?.length && add}
        </div>
        {!items && !error && <p role="status">正在读取服务目录…</p>}
        {items?.length === 0 && <article className="panel empty">
          <div className="hero">
            <span className="eyebrow">HARNESS OS &nbsp; / &nbsp; CATALOG</span>
            <h2>还没有服务</h2>
            <p>从一份服务清单开始，在本机查看任务进度、产物和运行状态。</p>
            {add}
          </div>
          <Guide />
        </article>}
        {selection && (management ? <Management {...selection} details={details} /> : <>
          <Cards {...selection} label="应用服务" items={primary} />
          {selection.active.kind !== 'managed' && overview}
          {publicCards}
          {selection.active.kind === 'managed' && overview}
        </>)}
      </main>
    </div>
    {drawer === 'help' && <Drawer title="使用指南" close={close}>
      <Guide /><h3><ShieldCheck />本机权限</h3>
      <p>通过 <code>hos ui</code> 建立本机会话。服务目录会自动刷新，离线时请先核对连接。</p>
      <p>应用提供的简报仅显示纯文本。已读标记不会批准、发布或重新执行任务。</p>
    </Drawer>}
    {drawer === 'add' && <AddService client={client} close={close} online={online} added={id => {
      registered.current = id
      close()
      choose(id)
      manage(false)
      refresh()
    }} />}
    {(drawer === 'details' || drawer === 'logs') && active && <Details key={active.id}
      service={active} client={client} logsOpen={drawer === 'logs'} online={online} lastSync={lastSync}
      refresh={refresh} close={close} />}
  </div>
}

const root = createRoot(document.getElementById('root')!)
const expired = () => root.render(<Connect error="会话已过期。" />)
root.render(<Connect />)
openSession().then(session => root.render(<Workspace session={session} expired={expired} />))
  .catch(error => root.render(<Connect error={describe(error)} />))
