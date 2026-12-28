import { Clock3, FileCheck2, MessagesSquare, RefreshCw, Send, SlidersHorizontal, Square, Waypoints } from 'lucide-react'
import { useEffect, useState } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { scopeText, type Policy, type Run, type Workspace } from '../lib/ai'
import { aiPost, proposalLink, runLink, running, useWorkspace } from '../lib/ai-api'
import { refresh, useAction, useStatus } from '../lib/data'
import { ago, fullTime } from '../lib/format'
import { toast } from '../lib/toast'
import { Button, Empty, Field, FormDialog, Loading, Notice, PageHeader } from '../ui'
import { Access } from './ai-access'
import { AIAnswer } from './ai-answer'
import { Proposals } from './ai-review'
import { RetryRun, RunTrace } from './ai-run'
import './ai.css'

const tabs = [['', '诊断', MessagesSquare], ['proposals', '提案', FileCheck2], ['policy', '策略', Waypoints], ['access', '接入与授权', SlidersHorizontal]] as const
const statusText: Record<string, string> = { running: '运行中', completed: '已完成', failed: '失败', cancelled: '已取消', interrupted: '已中断' }
const kindText: Record<string, string> = { analysis: '分流分析', policy: '推断策略', chat: '对话' }
const incomplete = (data: Workspace, policy: Policy) => !policy.global.trim() || data.lines.some(({ id }) => !policy.lines[id]?.trim())

export function AIPage() {
  const query = useWorkspace()
  const status = useStatus().data
  const [params, setParams] = useSearchParams()
  const data = query.data
  useEffect(() => { if (status) refresh('ai') }, [status?.version, status?.revision, status?.dirty])
  if (!data) return <Loading error={query.error} retry={() => void query.refetch()} />
  const tab = params.has('proposal') ? 'proposals' : tabs.find(([id]) => id === params.get('tab'))?.[0] ?? ''
  const pending = data.proposals.filter((p) => p.status === 'pending').length
  return (
    <>
      <PageHeader title="AI 分流诊断" actions={<Button busy={query.isFetching} onClick={() => void query.refetch()}><RefreshCw size={15} aria-hidden />刷新</Button>}>
        {data.version ? `只分析已发布的 v${data.version}，不改草稿。` : '先发布一份配置，再从实际线路开始分析。'}每份提案都由你审核、发布。
      </PageHeader>
      <div className="tabs ai-tabs" role="tablist" aria-label="AI 工作台">
        {tabs.map(([id, label, Icon]) => <button key={id} type="button" role="tab" aria-selected={tab === id} onClick={() => setParams(id ? { tab: id } : {})}>
          <Icon size={16} aria-hidden />{label}{id === 'proposals' && pending > 0 && <span className="tag accent">{pending}</span>}
        </button>)}
      </div>
      <div className="stack" role="tabpanel">
        {query.error && <Loading error={query.error} retry={() => void query.refetch()} />}
        {!data.version && <Notice kind="warn">还没有发布过。请先在<Link to="/">总览</Link>完成线路和设备配置，在页面下方人工发布。</Notice>}
        {tab === 'access' && <Access data={data} />}
        {tab === 'policy' && <PolicyEditor key={data.policy.version} data={data} />}
        {tab === 'proposals' && !query.error && <Proposals data={data} id={params.get('proposal')} />}
        {!tab && <Diagnosis data={data} runId={params.get('run')} fetching={query.isFetching} load={async () => (await query.refetch({ throwOnError: true })).data} />}
      </div>
    </>
  )
}

function Diagnosis({ data, runId, fetching, load }: { data: Workspace; runId: string | null; fetching: boolean; load: () => Promise<Workspace | undefined> }) {
  const [clear, setClear] = useState(false)
  const [remove] = useAction(async () => { await aiPost('clear'); toast({ text: '已清除对话、分析和未确认的策略草案' }) })
  const selected = data.runs.find((r) => r.id === runId)
  const runs = runId ? data.runs.filter((r) => r.id === runId) : data.runs
  return (
    <div className="ai-columns">
      <div className="stack">
        <Composer data={data} previous={selected && selected.status === 'completed' ? selected : undefined} />
        <div className="inline">
          <h2 className="grow">{runId ? '原分析' : '对话与分析'}</h2>
          {runId ? <Link to="/ai">返回全部记录</Link> : !!(data.runs.length || data.proposals.length || data.suggestions.length) && <Button kind="quiet" onClick={() => setClear(true)}>清除记录</Button>}
        </div>
        {runId && !selected && (fetching ? <Loading /> : <Notice kind="warn">没有找到这次分析，可能已过期或清除。</Notice>)}
        {!runId && !runs.length && <p className="muted">暂无记录。可以先问“哪些域名经常走兜底线路？”</p>}
        {runs.map((r) => <RunCard key={r.id} run={r} data={data} load={load} />)}
        <p className="hint">对话和分析默认保留 35 天。到期或清除后，未审提案会失效。</p>
      </div>
      <div className="stack">
        <Readiness data={data} />
        <section className="ai-panel stack">
          <h2>待审提案</h2>
          {!data.proposals.some((p) => p.status === 'pending') && <p className="muted">还没有待审建议。没有足够证据时，只给出疑点，不会为了改动而改动。</p>}
          {data.proposals.filter((p) => p.status === 'pending').slice(0, 5).map((p) => <Link className="ai-item" key={p.id} to={proposalLink(p.id)}>
            <strong>{p.title}</strong><span className="hint">{p.manual ? '需单独审批手写规则' : 'AI 专用层'} · {p.changes.length} 组 · {ago(p.at)}</span>
          </Link>)}
          <Link to="/ai?tab=proposals">全部提案与发布效果</Link>
        </section>
      </div>
      {clear && <FormDialog title="清除记录？" submit="确认清除" danger onClose={() => setClear(false)} onSubmit={remove}
        description="对话、结论、分析证据和未确认的策略草案将被清除，未审提案失效。已发布规则、版本来源、已确认策略和已发送到外部的数据不在清除范围。" />}
    </div>
  )
}

function Readiness({ data }: { data: Workspace }) {
  const { settings, policy } = data
  const ready = policy.version > 0 && !incomplete(data, policy) && Object.keys(policy.lines).length === data.lines.length
  return (
    <section className="ai-panel stack">
      <h2>分析条件</h2>
      <dl className="ai-status">
        <div><dt>内置 AI</dt><dd>{settings.enabled ? settings.model : '关闭'}</dd></div>
        <div><dt>MCP</dt><dd>{settings.mcpEnabled ? `开启 · ${data.tokens.length} 个令牌` : '关闭'}</dd></div>
        <div><dt>策略</dt><dd><Link to="/ai?tab=policy">{ready ? `已确认 · 第 ${policy.version} 版` : '待校准'}</Link></dd></div>
        <div><dt>专用层</dt><dd><Link to="/ai?tab=access">{data.layer ? '已发布' : '选择启用设备'}</Link></dd></div>
      </dl>
      {!ready && <Notice>策略还不完整，目前只能诊断或拟定策略，不能据此调整线路。</Notice>}
      {!!data.suggestions.length && <Link to="/ai?tab=policy">查看 {data.suggestions.length} 份策略草案</Link>}
      <p className="inline hint"><Clock3 size={15} aria-hidden />{settings.schedule ? `每天 ${settings.time} · ${settings.timezone}` : '定时分析已关闭'}</p>
      <Link to="/ai?tab=access">管理接入、授权和定时任务</Link>
    </section>
  )
}

function Composer({ data, previous }: { data: Workspace; previous?: Run }) {
  const [prompt, setPrompt] = useState('')
  const navigate = useNavigate()
  const [send, busy] = useAction(async (kind: 'chat' | 'analysis') => {
    await aiPost('run', { kind, prompt: prompt.trim(), previous: kind === 'chat' ? previous?.id : undefined })
    setPrompt('')
    navigate('/ai')
  })
  if (!data.settings.enabled) return <Empty title="内置 AI 尚未启用" action={<Link className="button primary" to="/ai?tab=access">设置接入与授权</Link>}>
    连接支持工具调用的模型，再选择可读取的实例和设备。也可以只启用 MCP，让外部客户端带来提案。
  </Empty>
  const disabled = !data.version || running(data) || busy
  return (
    <section className="ai-panel stack">
      <header><h2>哪些流量走错了线路？</h2><p className="hint">内置 AI · {scopeText(data, data.settings.scope)}</p></header>
      <Field label={previous ? `追问这次${kindText[previous.kind ?? ''] ?? '分析'}` : '想核实什么？'} hint="直接开始分析会检查兜底遗漏、重复与遮挡。也可写下关注点，或发送为对话。">
        {(id) => <textarea id={id} className="input ai-input" value={prompt} onChange={(e) => setPrompt(e.target.value)} placeholder="例如：下载流量里，哪些服务没有走经济线路？请区分手动选路和规则问题。" />}
      </Field>
      <div className="inline">
        <Button kind="primary" busy={busy} disabled={disabled} onClick={() => void send('analysis')}>开始分析</Button>
        <Button disabled={disabled || !prompt.trim()} onClick={() => void send('chat')}><Send size={15} aria-hidden />{previous ? '追问' : '发送对话'}</Button>
        {running(data) && <span className="hint" role="status">正在运行，可在记录里取消。</span>}
      </div>
    </section>
  )
}

function RunCard({ run: r, data, load }: { run: Run; data: Workspace; load: () => Promise<Workspace | undefined> }) {
  const [cancel, busy] = useAction(() => aiPost('cancel', { id: r.id }))
  return (
    <article className="ai-panel stack">
      <header className="inline">
        <strong>{kindText[r.kind ?? ''] ?? '分析'}</strong>
        <span className="tag">{statusText[r.status] || r.status}</span>
        <span className="grow muted small" title={fullTime(r.at)}>{r.source} · {ago(r.at)}</span>
        {r.status === 'running' && <Button busy={busy} onClick={() => void cancel()}><Square size={13} aria-hidden />取消运行</Button>}
      </header>
      {r.scope && <p className="hint">{scopeText(data, r.scope)}</p>}
      {r.prompt && <p className="ai-text ai-prompt">{r.prompt}</p>}
      {r.answer && <AIAnswer text={r.answer} />}
      {r.error && <Notice kind="error">{r.error}</Notice>}
      <RunTrace run={r} />
      {r.status === 'failed' && <RetryRun run={r} data={data} load={load} />}
      <div className="inline small">
        {r.status === 'completed' && data.settings.enabled && <Link to={runLink(r.id)}>继续追问</Link>}
        {r.previous && <Link to={runLink(r.previous)}>上一轮</Link>}
        {r.proposal && <Link to={proposalLink(r.proposal)}>原提案</Link>}
        {r.kind === 'policy' && <Link to="/ai?tab=policy">校准策略</Link>}
        {data.proposals.filter((p) => p.runId === r.id).map((p) => <Link key={p.id} to={proposalLink(p.id)}>提案：{p.title}</Link>)}
      </div>
    </article>
  )
}

function PolicyEditor({ data }: { data: Workspace }) {
  const [draft, setDraft] = useState(data.policy)
  const [confirm, setConfirm] = useState(false)
  const navigate = useNavigate()
  const [infer, busy] = useAction(async () => {
    await aiPost('run', { kind: 'policy', prompt: '从已发布线路、规则和流量推断全局分流策略和各条线路的用途，注明依据和不确定之处，提交策略草案。' })
    navigate('/ai')
  })
  const [save] = useAction(async () => {
    const lines = Object.fromEntries(data.lines.map(({ id }) => [id, draft.lines[id]?.trim()]))
    await aiPost('policy', { version: data.policy.version, global: draft.global.trim(), lines })
    toast({ text: '已确认新策略，不会自动发布规则' })
  })
  const feedback = data.proposals.filter((p) => p.feedback)
  const stale = Object.keys(draft.lines).filter((id) => !data.lines.some((l) => l.id === id))
  return (
    <div className="ai-columns">
      <section className="ai-panel stack">
        <header className="inline"><h2 className="grow">分流策略</h2><span className="tag">{data.policy.version ? `当前第 ${data.policy.version} 版` : '未确认'}</span></header>
        <p className="muted">先写清取舍，再逐条确认线路用途。策略与配置独立，回滚配置不会恢复旧策略。</p>
        {stale.length > 0 && <Notice kind="warn">线路 {stale.join('、')} 已失效，确认时会移除这些引用。</Notice>}
        <Field label="全局策略">{(id) => <textarea id={id} className="input ai-input" value={draft.global} placeholder="例如：会议优先稳定性，下载优先成本。证据不足的服务保持原样。" onChange={(e) => setDraft({ ...draft, global: e.target.value })} />}</Field>
        {data.lines.map((line) => <Field key={line.id} label={`${line.name} · ${line.id}`} hint={!data.policy.lines[line.id] && '尚未确认用途'}>
          {(id) => <textarea id={id} className="input ai-input" value={draft.lines[line.id] ?? ''} placeholder="这条线路适合什么？有哪些例外？" onChange={(e) => setDraft({ ...draft, lines: { ...draft.lines, [line.id]: e.target.value } })} />}
        </Field>)}
        <div className="inline">
          <Button kind="primary" disabled={!data.version || incomplete(data, draft)} onClick={() => setConfirm(true)}>确认新策略</Button>
          <Button kind="quiet" onClick={() => setDraft(data.policy)}>恢复当前策略</Button>
        </div>
      </section>
      <div className="stack">
        <section className="ai-panel stack">
          <h2>策略草案</h2>
          <p className="hint">可直接手填，或让 AI 推断后再修订。载入只替换编辑框，不会自动确认。</p>
          <div><Button disabled={!data.version || !data.settings.enabled || running(data)} busy={busy} onClick={() => void infer()}>让内置 AI 推断</Button></div>
          {data.suggestions.map((s, i) => <details key={i} className="ai-divider">
            <summary>草案 {i + 1} · {s.global.slice(0, 50)}</summary>
            <div className="stack"><p className="ai-text">{s.global}</p>
              {Object.entries(s.lines).map(([id, text]) => <p className="ai-text" key={id}><strong>{data.lines.find((l) => l.id === id)?.name || id}：</strong>{text}</p>)}
              <div><Button onClick={() => setDraft(s)}>载入并编辑</Button></div>
            </div>
          </details>)}
        </section>
        {!!feedback.length && <section className="ai-panel stack">
          <h2>拒绝反馈</h2><p className="hint">仅供参考。如需长期保留，请写入策略并确认。</p>
          {feedback.map((p) => <div className="ai-divider" key={p.id}><Link to={proposalLink(p.id)}>{p.title}</Link><p className="ai-text">{p.feedback}</p></div>)}
        </section>}
      </div>
      {confirm && <FormDialog title="确认这份长期策略？" description="将生成新的策略版本。旧策略下的待审提案可能失效，不会更改已发布配置。" onClose={() => setConfirm(false)} submit="确认策略" onSubmit={save}>
        <p className="ai-text">{draft.global}</p>
        {data.lines.map((l) => <p className="ai-text" key={l.id}><strong>{l.name}：</strong>{draft.lines[l.id]}</p>)}
      </FormDialog>}
    </div>
  )
}
