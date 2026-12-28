import { FileCheck2, MessagesSquare, RefreshCw, Send, SlidersHorizontal, Square, Waypoints } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { proposalKind, scopeText, type Policy, type Run, type Workspace } from '../lib/ai'
import { aiPost, proposalLink, runLink, running, useWorkspace } from '../lib/ai-api'
import { hasRoutingAccess, policyProgress, policyText, readiness, replacesEdits, samePolicy } from '../lib/ai-readiness'
import { refresh, useAction, useDraft, useStatus } from '../lib/data'
import { ago, fullTime } from '../lib/format'
import { toast } from '../lib/toast'
import { Button, Dialog, Field, FormDialog, Loading, Notice, PageHeader, Select } from '../ui'
import { Access } from './ai-access'
import { AIAnswer } from './ai-answer'
import { Readiness } from './ai-readiness'
import { Proposals } from './ai-review'
import { PublishedRules } from './ai-rules'
import { ListChecks } from 'lucide-react'
import { RetryRun, RunTrace } from './ai-run'
import './ai.css'

const tabs = [['', '诊断', MessagesSquare], ['proposals', '提案', FileCheck2], ['rules', '已发布规则', ListChecks], ['policy', '策略', Waypoints], ['access', '接入与授权', SlidersHorizontal]] as const
const statusText: Record<string, string> = { running: '运行中', completed: '已完成', failed: '失败', cancelled: '已取消', interrupted: '已中断' }
const kindText: Record<string, string> = { analysis: '分流分析', policy: '推断策略', chat: '对话' }

export function AIPage() {
  const query = useWorkspace()
  const status = useStatus().data
  const [params, setParams] = useSearchParams()
  const data = query.data
  useEffect(() => { if (status) refresh('ai', 'draft') }, [status?.version, status?.revision, status?.dirty])
  if (!data) return <Loading error={query.error} retry={() => void query.refetch()} />
  const tab = params.has('proposal') ? 'proposals' : tabs.find(([id]) => id === params.get('tab'))?.[0] ?? ''
  const pending = data.proposals.filter((p) => p.status === 'pending').length
  return (
    <>
      <PageHeader title="AI 分流诊断" actions={<Button busy={query.isFetching} onClick={() => { refresh('draft', 'status'); void query.refetch() }}><RefreshCw size={15} aria-hidden />刷新</Button>}>
        {data.version ? `v${data.version} 已发布` : '尚未发布'}
      </PageHeader>
      <div className="tabs ai-tabs" role="tablist" aria-label="AI 工作台">
        {tabs.map(([id, label, Icon]) => <button key={id} type="button" role="tab" aria-selected={tab === id} onClick={() => setParams(id ? { tab: id } : {})}>
          <Icon size={16} aria-hidden />{label}{id === 'proposals' && pending > 0 && <span className="tag accent">{pending}</span>}
          {id === 'policy' && !policyProgress(data.lines, data.policy).ready && <span className="tag warn">待确认</span>}
        </button>)}
      </div>
      <div className="stack" role="tabpanel">
        {query.error && <Loading error={query.error} retry={() => void query.refetch()} />}
        {!data.version && <Notice kind="warn">还没有发布过。请先在<Link to="/">总览</Link>完成线路和设备配置，在页面下方人工发布。</Notice>}
        {tab === 'access' && !query.error && <Access data={data} />}
        {tab === 'policy' && <PolicyEditor key={data.policy.version} data={data} />}
        {tab === 'proposals' && !query.error && <Proposals data={data} id={params.get('proposal')} />}
        {tab === 'rules' && !query.error && <PublishedRules data={data} />}
        {!tab && <Diagnosis data={data} stale={!!query.error} runId={params.get('run')} fetching={query.isFetching} load={async () => (await query.refetch({ throwOnError: true })).data} />}
      </div>
    </>
  )
}

function Diagnosis({ data, stale, runId, fetching, load }: { data: Workspace; stale: boolean; runId: string | null; fetching: boolean; load: () => Promise<Workspace | undefined> }) {
  const [clear, setClear] = useState(false)
  const [remove] = useAction(async () => { await aiPost('clear'); toast({ text: '已清除对话、分析和未确认的策略草案' }) })
  const selected = data.runs.find((r) => r.id === runId)
  const runs = runId ? data.runs.filter((r) => r.id === runId) : data.runs
  const draft = useDraft()
  const [source, setSource] = useState('')
  const [policy, setPolicy] = useState(false)
  const current = !stale && draft.isSuccess ? draft.data : undefined
  const state = readiness(data, source, current)
  const builtin = state.source?.id === 'builtin'
  const pending = data.proposals.filter((p) => p.status === 'pending')
  const hasRecords = !!(data.runs.length || data.proposals.length || data.suggestions.length)
  const proposals = <section className="ai-panel stack">
    <header className="inline"><h2 className="grow">待审提案 · {pending.length}</h2><Link to="/ai?tab=proposals">全部提案与发布效果</Link></header>
    {pending.slice(0, 5).map((p) => <Link className="ai-item" key={p.id} to={proposalLink(p.id)}>
      <strong>{p.title}</strong><span className="hint">{proposalKind(p)}{p.manual && ' · 单独审批'} · {p.changes.length} 组 · {ago(p.at)}</span>
    </Link>)}
  </section>
  const suggestions = <section className="ai-panel stack">
    <header className="inline"><h2 className="grow">策略草案 · {data.suggestions.length}</h2>
      <Button onClick={() => setPolicy(true)}>{data.suggestions.length ? '对比草案' : '编辑策略'}</Button>
    </header>
    {!!data.suggestions.length && <p className="ai-text">{data.suggestions[0].global.slice(0, 100)}</p>}
  </section>
  const records = (runId || hasRecords) && <div className="stack">
    <div className="inline">
      <h2 className="grow">{runId ? '原分析' : `分析记录 · ${runs.length}`}</h2>
      {runId ? <Link to="/ai">返回全部记录</Link> : <Button kind="quiet" onClick={() => setClear(true)}>清除记录</Button>}
    </div>
    {runId && !selected && (fetching ? <Loading /> : <Notice kind="warn">没有找到这次分析，可能已过期或清除。</Notice>)}
    {runs.map((r) => <RunCard key={r.id} run={r} data={data} load={load} />)}
    {!!runs.length && <p className="hint">对话和分析默认保留 35 天。到期或清除后，未审提案会失效。</p>}
  </div>
  return <>
    <Readiness data={data} state={state} draft={current} select={setSource} policy={() => setPolicy(true)} />
    {builtin && state.canDiagnose ? <div className="ai-columns">
      <div className="stack">
        <Composer data={data} previous={selected?.status === 'completed' ? selected : undefined} />
        {records}
      </div>
      <div className="stack">{proposals}{suggestions}</div>
    </div> : <>
      {runId && records}
      {(state.source || hasRecords) && <div className="ai-columns">{proposals}{suggestions}</div>}
      {!runId && records}
    </>}
    {policy && <Dialog wide title="校准策略" onClose={() => setPolicy(false)}>
      <PolicyEditor key={data.policy.version} data={data} close={() => setPolicy(false)} />
    </Dialog>}
    {clear && <FormDialog title="清除记录？" submit="确认清除" danger onClose={() => setClear(false)} onSubmit={remove}
      description="对话、结论、分析证据和未确认的策略草案将被清除，未审提案失效。已发布规则、版本来源、已确认策略和已发送到外部的数据不在清除范围。" />}
  </>
}

function Composer({ data, previous }: { data: Workspace; previous?: Run }) {
  const [prompt, setPrompt] = useState('')
  const navigate = useNavigate()
  const [send, busy] = useAction(async (kind: 'chat' | 'analysis') => {
    await aiPost('run', { kind, prompt: prompt.trim(), previous: kind === 'chat' ? previous?.id : undefined })
    setPrompt('')
    navigate('/ai')
  })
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
        {r.status === 'completed' && data.settings.enabled && hasRoutingAccess(data) && <Link to={runLink(r.id)}>继续追问</Link>}
        {r.previous && <Link to={runLink(r.previous)}>上一轮</Link>}
        {r.proposal && <Link to={proposalLink(r.proposal)}>原提案</Link>}
        {r.kind === 'policy' && <Link to="/ai?tab=policy">校准策略</Link>}
        {data.proposals.filter((p) => p.runId === r.id).map((p) => <Link key={p.id} to={proposalLink(p.id)}>提案：{p.title} · {proposalKind(p)}</Link>)}
      </div>
    </article>
  )
}

function PolicyEditor({ data, close }: { data: Workspace; close?: () => void }) {
  const [draft, setDraft] = useState(data.policy)
  const [confirm, setConfirm] = useState(false)
  const [replace, setReplace] = useState<Policy>()
  const [index, setIndex] = useState(0)
  const selected = data.suggestions[index] ? index : 0
  const suggestion = data.suggestions[selected]
  const editor = useRef<HTMLElement>(null)
  // Keep fields in place as the user types; re-sort only when loading another policy.
  const [baseline, setBaseline] = useState(data.policy)
  const ordered = policyProgress(data.lines, baseline)
  const { done, stale, items } = policyProgress(data.lines, draft)
  const missing = done < items.length
  const focus = () => editor.current?.querySelector<HTMLTextAreaElement>('textarea[data-missing="true"]')?.focus()
  const apply = (next: Policy) => {
    setBaseline(next)
    setDraft(next)
  }
  const load = (next: Policy) => {
    if (replacesEdits(data.policy, draft, next)) setReplace(next)
    else apply(next)
  }
  const navigate = useNavigate()
  const [infer, busy] = useAction(async () => {
    await aiPost('run', { kind: 'policy', prompt: '从已发布线路、规则和流量推断全局分流策略和各条线路的用途，注明依据和不确定之处，提交策略草案。' })
    close?.()
    navigate('/ai')
  })
  const [save] = useAction(async () => {
    const lines = Object.fromEntries(data.lines.map(({ id }) => [id, policyText(draft, id).trim()]))
    await aiPost('policy', { version: data.policy.version, global: draft.global.trim(), lines })
    close?.()
    toast({ text: '已确认新策略，不会自动发布规则' })
  })
  const feedback = data.proposals.filter((p) => p.feedback)
  return (
    <div className={close || (!data.settings.enabled && !feedback.length) ? 'stack' : 'ai-columns'}>
      <section ref={editor} className="ai-panel stack">
        <header className="inline">
          <h2 className="grow">分流策略 · {done}/{items.length}</h2>
          <span className="tag">{!samePolicy(data.policy, draft) ? '未保存' : ordered.ready ? `已确认 v${data.policy.version}` : '待确认'}</span>
          {missing && <Button onClick={focus}>补全缺项</Button>}
        </header>
        {suggestion && <div className="inline ai-prompt">
          <Select label="对比策略草案" value={String(selected)} onChange={(id) => setIndex(Number(id))}
            options={data.suggestions.map((s, i) => ({ value: String(i), label: `草案 ${i + 1} · ${s.global.slice(0, 20)}` }))} />
          <Button onClick={() => load(suggestion)}>载入并编辑</Button>
        </div>}
        {!!stale.length && <Notice kind="warn">确认时移除失效线路：{stale.join('、')}</Notice>}
        {ordered.items.map(({ id, label }, i) => {
          const value = policyText(draft, id)
          const proposed = suggestion && policyText(suggestion, id)
          return <div key={id} className={suggestion ? 'ai-compare' : undefined}>
            <Field label={`${label}${!value.trim() ? ' · 待补全' : ''}`}>
              {(field) => <textarea id={field} className="input ai-input" data-missing={!value.trim()} value={value} autoFocus={i === 0 && (!!close || missing)}
                placeholder={id ? '这条线路适合什么？有哪些例外？' : '例如：会议优先稳定性，下载优先成本。'}
                onChange={(e) => setDraft(id ? { ...draft, lines: { ...draft.lines, [id]: e.target.value } } : { ...draft, global: e.target.value })} />}
            </Field>
            {suggestion && <div className="ai-prompt"><strong className="small">草案 {selected + 1}</strong><p className="ai-text">{value === proposed && value ? '与编辑内容相同' : proposed || '未填写'}</p></div>}
          </div>
        })}
        <div className="inline">
          <Button kind="primary" disabled={!data.version || missing} onClick={() => setConfirm(true)}>确认新策略</Button>
          <Button kind="quiet" onClick={() => load(data.policy)}>恢复当前策略</Button>
        </div>
      </section>
      {(data.settings.enabled || !!feedback.length) && <div className="stack">
        {data.settings.enabled && <div><Button disabled={!hasRoutingAccess(data) || running(data)} busy={busy} onClick={() => void infer()}>让内置 AI 推断</Button></div>}
        {!!feedback.length && <section className="ai-panel stack">
          <h2>拒绝反馈</h2>
          {feedback.map((p) => <div className="ai-divider" key={p.id}><Link to={proposalLink(p.id)}>{p.title}</Link><p className="ai-text">{p.feedback}</p></div>)}
        </section>}
      </div>}
      {replace && <FormDialog title="覆盖未保存的策略编辑？" description="仅替换编辑框，不会确认或发布。" submit="确认覆盖" danger onClose={() => setReplace(undefined)}
        onSubmit={async () => { apply(replace); return true }} />}
      {confirm && <FormDialog disabled={!data.version || missing} title="确认这份长期策略？" description="将生成新的策略版本。旧策略下的待审提案可能失效，不会更改已发布配置。" onClose={() => setConfirm(false)} submit="确认策略" onSubmit={save}>
        <p className="ai-text">{draft.global}</p>
        {data.lines.map((l) => <p className="ai-text" key={l.id}><strong>{l.name}：</strong>{draft.lines[l.id]}</p>)}
      </FormDialog>}
    </div>
  )
}
