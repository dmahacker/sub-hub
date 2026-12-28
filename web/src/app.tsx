import { Bot, ChartNoAxesCombined, CloudDownload, ListTree, LogOut, Map, MonitorSmartphone, Settings2, Waypoints } from 'lucide-react'
import { lazy, Suspense, useState } from 'react'
import { BrowserRouter, Link, Navigate, NavLink, Route, Routes, useLocation } from 'react-router'
import { api, publishDraft, queries, refresh, useAction, useDraft, useMe, usePublished, useStatus, useSummary, useView } from './lib/data'
import { ago, plain, sectionName } from './lib/format'
import { changeCount } from './lib/overlay'
import type { DeviceSummary, Me } from './lib/types'
import { AdvancedPage } from './pages/advanced'
import { CollectorsPage } from './pages/collectors'
import { DevicesPage } from './pages/devices'
import { LinesPage } from './pages/lines'
import { OverviewPage } from './pages/overview'
import { SettingsPage } from './pages/settings'
import { SourcesPage } from './pages/sources'
import { StatsPage } from './pages/stats'
import { TrafficPage } from './pages/traffic'
import { Button, Dialog, IconButton, Loading, Mark, Notice, TextField, Toaster } from './ui'

const AIPage = lazy(() => import('./pages/ai').then(
  ({ AIPage }) => ({ default: AIPage }),
  () => ({ default: () => <Notice kind="error" action={<Button onClick={() => location.reload()}>刷新页面</Button>}>AI 工作台加载失败，请刷新页面重试。</Notice> }),
))

export function App() {
  const me = useMe()
  return (
    <>
      {!me.data ? <div className="login"><Loading error={me.error} retry={() => void me.refetch()} /></div>
        : me.data.user ? <BrowserRouter><Frame me={me.data} /></BrowserRouter>
          : <Login me={me.data} />}
      <Toaster />
    </>
  )
}

function Login({ me }: { me: Me }) {
  const [username, setUsername] = useState('admin')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  if (!me.configured) {
    return (
      <main className="login"><div>
        <h1>还没有设置账号</h1>
        <p className="muted">为避免被别人抢先注册，账号只能在服务器上设置。运行下面的命令，然后刷新本页：</p>
        <pre>subhub set-password</pre>
        <Button onClick={() => void queries.invalidateQueries({ queryKey: ['me'] })}>刷新</Button>
      </div></main>
    )
  }
  return (
    <main className="login">
      <Tracks />
      <div>
        <h1>登录 sub-hub</h1>
        {me.insecure && <Notice kind="warn">当前连接没有加密，密码可能被中途截获。请改用 HTTPS 访问。</Notice>}
        <form className="stack" onSubmit={async (e) => {
          e.preventDefault()
          setBusy(true)
          setError('')
          try {
            await api('POST', '/login', { username, password })
            await queries.invalidateQueries({ queryKey: ['me'] })
          } catch (err) {
            setError((err as Error).message)
          }
          setBusy(false)
        }}>
          <TextField label="用户名" value={username} onChange={setUsername} autoComplete="username" required />
          <TextField label="密码" type="password" value={password} onChange={setPassword} autoComplete="current-password" autoFocus required />
          {error && <Notice kind="error">{error}</Notice>}
          <Button kind="primary" type="submit" busy={busy}>登录</Button>
        </form>
      </div>
    </main>
  )
}

/** Tracks from many places meeting behind the form and leaving as one. */
function Tracks() {
  const lines = [['sage', -300], ['clay', -180], ['blue', -60], ['ochre', 60], ['mauve', 180], ['teal', 300]] as const
  return (
    <svg className="tracks" viewBox="-800 -450 1600 900" preserveAspectRatio="xMidYMid slice" aria-hidden>
      {lines.map(([color, y], i) => {
        const end = (i - 2.5) * 16
        return <path key={color} data-color={color} d={`M-2000 ${y}H${-250 - Math.abs(y - end)}L-250 ${end}H0`} />
      })}
      <path className="out" d="M0 0H2000" />
    </svg>
  )
}

const pages = [
  { path: '/', label: '总览', icon: Map },
  { path: '/sources', label: '节点', icon: CloudDownload },
  { path: '/lines', label: '线路', icon: Waypoints },
  { path: '/traffic', label: '流量', icon: ListTree },
  { path: '/devices', label: '设备', icon: MonitorSmartphone },
  { path: '/stats', label: '统计', icon: ChartNoAxesCombined },
  { path: '/ai', label: 'AI', icon: Bot },
  { path: '/settings', label: '设置', icon: Settings2 },
]

export async function signOut() {
  await api('POST', '/logout')
  location.assign('/')
}

function Frame({ me }: { me: Me }) {
  const home = useLocation().pathname === '/'
  const [logout] = useAction(signOut)
  return (
    <div className="app">
      <header className="top">
        <div>
          <Link className="brand" to="/" aria-label="sub-hub 首页"><Mark />sub-hub</Link>
          <nav className="nav" aria-label="主导航">
            {pages.map(({ path, label, icon: Icon }) => (
              <NavLink key={path} to={path} end={path === '/'}><Icon size={18} aria-hidden /><span>{label}</span></NavLink>
            ))}
          </nav>
          <IconButton className="leave" label="退出登录" onClick={() => void logout()}><LogOut size={17} /></IconButton>
        </div>
      </header>
      <main className="main">
        <div className="notices">
          {me.insecure && <Notice kind="warn">当前连接没有加密，请改用 HTTPS 访问。</Notice>}
          <FailedDevices />
          {home && <OpenProblems />}
        </div>
        <Routes>
          <Route path="/" element={<OverviewPage />} />
          <Route path="/sources" element={<SourcesPage />} />
          <Route path="/lines" element={<LinesPage />} />
          <Route path="/traffic" element={<TrafficPage />} />
          <Route path="/settings/advanced" element={<AdvancedPage />} />
          <Route path="/settings/collectors" element={<CollectorsPage />} />
          <Route path="/stats" element={<StatsPage />} />
          <Route path="/ai" element={<Suspense fallback={<Loading />}><AIPage /></Suspense>} />
          <Route path="/devices" element={<DevicesPage />} />
          <Route path="/settings" element={<SettingsPage />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
      </main>
      <PublishBar />
    </div>
  )
}

function FailedDevices() {
  const status = useStatus()
  return status.data?.devices.filter((d) => d.error).map((d) => (
    <Notice key={d.id} kind="error">
      <strong>{d.name} 的订阅没有更新。</strong>{d.error}。
      {d.ready ? `现在提供的仍是 ${ago(d.at)}生成的上一份。` : '它还没有可用的订阅。'}
    </Notice>
  ))
}

function OpenProblems() {
  const draft = useDraft()
  const view = useView()
  const count = view.data?.problems.filter((p) => p.blocking).length ?? 0
  if (!draft.data?.config.base.url || !count) return null
  return <Notice kind="warn" action={<Link className="button" to="/traffic">去处理</Link>}>有 {count} 个问题需要处理，处理好设备才能收到更新。</Notice>
}

function PublishBar() {
  const draft = useDraft()
  const published = usePublished()
  const status = useStatus()
  const [open, setOpen] = useState(false)
  const summary = useSummary(open)
  const [publish, busy] = useAction(publishDraft)
  const [discard, discarding] = useAction(async (revision: number) => {
    await api('POST', '/draft/discard', { revision })
    await queries.invalidateQueries({ queryKey: ['draft'] })
    refresh()
    setOpen(false)
  })
  if (!draft.data || !published.data || !status.data) return null
  const first = published.data.revision === 0
  const count = first ? 0 : changeCount(published.data.config, draft.data.config)
  if (!count && !status.data.dirty) return null
  const run = async () => {
    if (summary.data && await publish(summary.data)) setOpen(false)
  }
  return (
    <>
      <div className="publish" role="region" aria-label="未发布的改动">
        <div>
          <span className="grow">{first ? '发布后，设备才能拿到订阅' : `${Math.max(1, count)} 处改动，发布后设备才会更新`}</span>
          <Button kind="primary" onClick={() => setOpen(true)}>查看改动并发布</Button>
        </div>
      </div>
      {open && (
        <Dialog wide title="发布后会有这些变化" onClose={() => setOpen(false)} footer={
          <>
            {!first && <Button kind="danger" disabled={busy} busy={discarding} onClick={() => void discard(draft.data.revision)}>放弃改动</Button>}
            <span className="grow" />
            <Button kind="primary" disabled={discarding || !summary.isSuccess || summary.isFetching || summary.data.revision !== draft.data.revision} busy={busy} onClick={() => void run()}>发布</Button>
          </>
        }>
          {summary.isSuccess && summary.data.revision === draft.data.revision ? <Changes devices={summary.data.devices ?? []} /> :
            <Loading error={summary.error ?? (summary.isSuccess && !summary.isFetching ? new Error('草稿已变化，请刷新页面') : null)} retry={() => void summary.refetch()} />}
        </Dialog>
      )}
    </>
  )
}

function Changes({ devices }: { devices: DeviceSummary[] }) {
  if (!devices.length) return <p className="muted">还没有设备。现在可以发布，之后添加设备时需要再发布一次。</p>
  return devices.map((d) => <DeviceChanges key={d.device} d={d} />)
}

function DeviceChanges({ d }: { d: DeviceSummary }) {
  const counts = [
    d.rulesAdded && `增加 ${d.rulesAdded} 条规则`, d.rulesRemoved && `减少 ${d.rulesRemoved} 条规则`, d.reordered && '规则顺序有变化',
    d.nodesAdded && `增加 ${d.nodesAdded} 个节点`, d.nodesRemoved && `减少 ${d.nodesRemoved} 个节点`,
  ].filter(Boolean)
  const blocking = d.problems.filter((p) => p.blocking)
  const others = d.problems.length - blocking.length
  return (
    <section className="stack">
      <h2>{d.name}{d.new && <> <span className="tag">新设备</span></>}</h2>
      {blocking.length > 0 && (
        <Notice kind="error">
          这台设备发布后不会更新，{d.new ? '暂时没有可用的订阅' : '会继续使用上一份订阅'}：
          <ul>{blocking.map((p, i) => <li key={i}>{plain(sectionName(p.object))}：{p.message}</li>)}</ul>
        </Notice>
      )}
      {!d.new && d.targets.length > 0 && (
        <div className="change">
          {d.targets.map((t) => (
            <div key={t.category} style={{ display: 'contents' }}>
              <span>{plain(t.category)}</span>
              <span className="muted">{t.from || '新分类'} →</span>
              <span className="to">{t.to || '已移除'}</span>
            </div>
          ))}
        </div>
      )}
      <p className="muted">{counts.length ? `${counts.join('，')}。` : d.targets.length || blocking.length ? '' : '没有变化。'}{others > 0 && `另有 ${others} 处旧改动可以在流量页清理。`}</p>
    </section>
  )
}
