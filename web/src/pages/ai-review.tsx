import { ArrowRight, FileDiff } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { approval, canApprove, lineName, nameOf, previewKey, proposalKind, scopeText, selectGroup, type Change, type Effect, type Preview, type Proposal, type Review, type Workspace } from '../lib/ai'
import { finishPreview, reviewImpact, routeImpact, type PreviewState } from '../lib/ai-review'
import { hasRoutingAccess } from '../lib/ai-readiness'
import { aiPost, proposalLink, runLink, running } from '../lib/ai-api'
import { useAction, useStatus } from '../lib/data'
import { ago, bytes, fullTime } from '../lib/format'
import { toast } from '../lib/toast'
import { Button, Checkbox, Dialog, Empty, Field, FormDialog, Notice } from '../ui'

const states: Record<string, string> = { pending: '待审', published: '已发布', rejected: '已拒绝', superseded: '已取代', expired: '已过期' }
const actions: Record<string, string> = { set: '指定去向', remove: '移除例外', manual_add: '添加手写规则', manual_remove: '删除手写规则', manual_target: '修改分类去向', manual_move: '移动规则段' }

export function Proposals({ data, id }: { data: Workspace; id: string | null }) {
  const pending = data.proposals.filter((p) => p.status === 'pending')
  const history = data.proposals.filter((p) => p.status !== 'pending')
  const [initial] = useState(() => (pending[0] ?? history[0])?.id)
  const current = data.proposals.find((p) => p.id === (id ?? initial)) ?? (id ? undefined : pending[0] ?? history[0])
  if (!data.proposals.length && !id) return <Empty title="还没有分流提案" action={<Link className="button" to="/ai">去分析</Link>}>确认策略后，内置 AI 或有提交权限的 MCP 客户端可以提出建议。没有充分证据时，也可能只给出诊断。</Empty>
  const item = (p: Proposal) => (
    <Link key={p.id} to={proposalLink(p.id)} aria-current={p.id === current?.id ? 'page' : undefined} className="ai-item">
      <strong>{p.title}</strong>
      <span className="inline small muted"><span className={p.manual ? 'tag warn' : 'tag'}>{proposalKind(p)}</span>{states[p.status]} · {ago(p.at)}</span>
    </Link>
  )
  return (
    <div className="ai-columns ai-review">
      <nav className="ai-panel stack ai-index" aria-label="提案列表">
        <h3>待审核 · {pending.length}</h3>
        {pending.map(item)}
        {!!history.length && <h3>处理记录 · {history.length}</h3>}
        {history.map(item)}
      </nav>
      {!current ? <Notice kind="warn">没有找到该提案，记录可能已清除。<Link to="/ai?tab=proposals">查看全部提案</Link></Notice>
        : <ProposalDetails key={current.id} data={data} proposal={current} />}
    </div>
  )
}

function ProposalDetails({ data, proposal: p }: { data: Workspace; proposal: Proposal }) {
  const [action, setAction] = useState<'reject' | 'redo'>()
  const pending = p.status === 'pending'
  const canRedo = data.settings.enabled && hasRoutingAccess(data)
  return (
    <article className="ai-panel stack">
      <header>
        <div className="inline"><h2 className="grow">{p.title}</h2><span className="tag accent">{states[p.status] ?? p.status}</span>
          <span className={p.manual ? 'tag warn' : 'tag'}>{proposalKind(p)}{p.manual && pending && ' · 单独审批'}</span>
        </div>
        <p className="hint">授权范围 · {scopeText(data, p.scope)}</p>
      </header>
      {pending ? <Audit data={data} proposal={p} /> : <>
        {p.changes.map((c, i) => <Group key={i} change={c} data={data} />)}
        <Risk proposal={p} />
        {p.status === 'published' && <Observation data={data} proposal={p} />}
      </>}
      <details><summary>提案依据与来源</summary>
        <p className="hint">#{p.id} · {p.source} · {fullTime(p.at)} · 基于 v{p.base} · 策略 {p.policyVersion}</p>
        <p className="ai-text">{p.reason || '未提供依据'}</p>
      </details>
      <div className="inline small">
        {p.runId && <Link to={runLink(p.runId)}>查看原分析</Link>}
        {p.parentId && <Link to={proposalLink(p.parentId)}>原提案 #{p.parentId}</Link>}
        {data.proposals.filter((other) => other.parentId === p.id).map((other) => <Link key={other.id} to={proposalLink(other.id)}>后续提案：{other.title} · {proposalKind(other)}</Link>)}
        {!!p.version && <Link to="/settings">已发布 v{p.version} · 查看版本历史</Link>}
      </div>
      {p.feedback && <Notice><strong>拒绝原因：</strong>{p.feedback} <Link to="/ai?tab=policy">校准策略</Link></Notice>}
      {p.status === 'expired' && <Notice>这份提案已失效。请在当前授权下<Link to="/ai">重新运行分析</Link>。</Notice>}
      {(pending || (p.status === 'rejected' && canRedo)) && <div className="inline ai-divider">
        {pending && <Button onClick={() => setAction('reject')}>拒绝提案</Button>}
        {canRedo && <Button disabled={running(data)} onClick={() => setAction('redo')}>要求重新分析</Button>}
      </div>}
      {action && (action === 'reject' || canRedo) && <Feedback proposal={p} redo={action === 'redo'} close={() => setAction(undefined)} />}
    </article>
  )
}

function Feedback({ proposal: p, redo, close }: { proposal: Proposal; redo: boolean; close: () => void }) {
  const [feedback, setFeedback] = useState('')
  const navigate = useNavigate()
  const [submit] = useAction(async () => {
    if (redo) {
      await aiPost('run', { kind: 'analysis', proposal: p.id, prompt: feedback.trim() || '请重新分析这份提案并核实依据和风险。' })
      navigate('/ai')
    } else {
      await aiPost('reject', { id: p.id, feedback: feedback.trim() })
      toast({ text: '已拒绝，配置和策略均未改变' })
    }
  })
  return (
    <FormDialog title={redo ? '要求重新分析' : '拒绝这份提案？'} onClose={close} submit={redo ? '交给内置 AI' : '确认拒绝'} danger={!redo} onSubmit={submit}
      description={redo ? '将在当前授权范围内重新检查。新建议另建关联提案，仍需审核。' : '不修改任何配置。反馈不会自动成为长期策略，要留用请在策略页明确确认。'}>
      <Field label={redo ? '需要重新核实什么？（选填）' : '拒绝原因（选填）'}>{(id) => <textarea className="input ai-input" id={id} value={feedback} onChange={(e) => setFeedback(e.target.value)} />}</Field>
    </FormDialog>
  )
}

function Risk({ proposal }: { proposal: Proposal }) {
  return <p className="ai-text"><strong>风险：</strong>{proposal.risk || '未说明，请自行核对'}</p>
}

const matches = { suffix: '后缀 · 含根域和子域', keyword: '关键词 · 子域名包含', regex: '正则 · 子域名全匹配' }

function Group({ change: c, data, confirming }: { change: Change; data: Workspace; confirming?: boolean }) {
  const position = [c.layer && `层 ${c.layer}`, c.section && `段 ${c.section}`, c.before && `移至 ${c.before} 前`].filter(Boolean).join(' · ')
  return <>
    <span className="ai-scope break">
      <span><strong>{c.domain || c.category}</strong> {c.match && <span className="tag warn">含未来匹配主机</span>}</span>
      {c.name && <span>规则名：{c.name} <span className="hint">随规则保留</span></span>}
      {c.match && <span>{matches[c.match]} {c.pattern && <code>{c.pattern}</code>}</span>}
      <span>{c.match && c.action === 'remove' ? '移除动态规则' : actions[c.action] || c.action} {c.line && <strong>{lineName(data, c.line)}</strong>}</span>
    </span>
    {position && (confirming ? <span className="break">{position}</span> : <details><summary>提议位置</summary>{position}</details>)}
  </>
}

function useReview(key: Review['key'], available: boolean) {
  const single = key.count === 1
  const opened = useRef(false)
  const [selected, setSelected] = useState<number[]>(single ? [0] : [])
  const [state, setState] = useState<PreviewState>({})
  const [confirm, setConfirm] = useState(false)
  const [context, setContext] = useState(key.context)
  // Invalidate before rendering children, including when context changes back during a request.
  if (context !== key.context) {
    setContext(key.context)
    setConfirm(false)
    setState(state.review || state.request ? { error: '配置、策略或授权已变化，请重新预览。' } : {})
  }
  const choose = (next: number[]) => {
    setSelected(next)
    setState({})
    setConfirm(false)
  }
  const preview = async () => {
    const request = { key, selected }
    setState({ request })
    setConfirm(false)
    try {
      const result = await aiPost<Preview>('preview', { id: key.id, selected })
      setState((current) => finishPreview(current, request, { preview: result }))
    } catch (error) {
      setState((current) => finishPreview(current, request, { error: (error as Error).message }))
    }
  }
  useEffect(() => {
    if (!single || !available || opened.current) return
    opened.current = true
    void preview()
  }, [single, available, preview])
  return { ...state, selected, choose, preview, confirm, setConfirm, setState }
}

function Audit({ data, proposal: p }: { data: Workspace; proposal: Proposal }) {
  const status = useStatus()
  const current = status.data
  const available = !!current && !status.error && current.version === data.version && current.dirty === data.dirty &&
    (data.revision === undefined || data.revision === current.revision)
  const key = previewKey(data, p, available ? current.revision : -1)
  const dirty = data.dirty || !!current?.dirty
  const { review, request, selected, choose, preview, confirm, setConfirm, setState, error } = useReview(key, available)
  const single = key.count === 1
  const manual = p.manual || !!review?.preview.manual
  const kind = manual ? proposalKind({ ...p, manual }) : undefined
  const ready = review && available && canApprove(review, key, selected, dirty)
  const lock = useRef(false)
  const [publish, publishing] = useAction(async (checked: boolean) => {
    const payload = ready && approval(review, key, selected, dirty, checked)
    if (!payload || lock.current) return
    lock.current = true
    try {
      const { version } = await aiPost<{ version: number }>(payload.action, payload.body)
      setState({})
      toast({ text: `已发布 v${version}，请核对设备生成状态` })
    } catch (err) {
      setState({ error: `${(err as Error).message}。请核对发布记录，重新预览后再确认。` })
    } finally {
      setConfirm(false)
      lock.current = false
    }
  })
  return <section className="stack ai-divider" aria-label="审核变更">
    {single ? <Group change={p.changes[0]} data={data} /> : <GroupSelection data={data} changes={p.changes} selected={selected} choose={choose} />}
    <Risk proposal={p} />
    {review && <PreviewDetails data={data} preview={review.preview} instances={p.scope.instances} kind={kind} />}
    {dirty && <Notice kind="warn">有未发布草稿，处理后请重新预览。</Notice>}
    {!available && !status.isPending && <Notice kind="warn">无法核验当前配置，请刷新。</Notice>}
    {review && !ready && !dirty && <Notice kind="warn">无法核验策略、设备或规则差异，请刷新后重新预览。</Notice>}
    {error && <Notice kind="error">{error}</Notice>}
    <div className="inline">
      <Button busy={!!request} disabled={!available || !selected.length || publishing} onClick={() => void preview()}>
        <FileDiff size={16} aria-hidden />{request ? '正在预览…' : error ? '重试预览' : review || single ? '重新预览' : '预览所选改动'}
      </Button>
      {ready && <Button kind={manual ? 'danger' : 'primary'} onClick={() => setConfirm(true)}>核对并发布</Button>}
    </div>
    {ready && confirm && <Confirm kind={kind} data={data} proposal={p} review={review} busy={publishing} publish={publish} close={() => setConfirm(false)} />}
  </section>
}

function GroupSelection({ data, changes, selected, choose }: {
  data: Workspace; changes: Change[]; selected: number[]; choose: (selected: number[]) => void
}) {
  const all = selected.length === changes.length
  return <>
    <div className="inline"><h3 className="grow">选择变更组 · {selected.length}/{changes.length}</h3>
      <Button kind="quiet" onClick={() => choose(all ? [] : changes.map((_, i) => i))}>{all ? '取消全选' : '全选'}</Button>
    </div>
    {changes.map((change, i) => <Checkbox key={i} checked={selected.includes(i)} onChange={(on) => choose(selectGroup(selected, i, on))}><Group change={change} data={data} /></Checkbox>)}
  </>
}

function Confirm({ kind, data, proposal, review, busy, publish, close }: {
  kind?: ReturnType<typeof proposalKind>; data: Workspace; proposal: Proposal; review: Review; busy: boolean; publish: (checked: boolean) => Promise<boolean>; close: () => void
}) {
  const [checked, setChecked] = useState(false)
  const dynamic = review.key.dynamic
  const title = kind ? `单独确认：${kind}` : '确认发布所选变更？'
  return (
    <Dialog title={title} onClose={() => { if (!busy) close() }}
      footer={<><Button disabled={busy} onClick={close}>取消</Button><span className="grow" />
        <Button kind={kind ? 'danger' : 'primary'} busy={busy} disabled={!!kind && !checked} onClick={() => void publish(checked)}>确认发布</Button></>}>
      {review.selected.map((i) => <Group key={i} data={data} change={proposal.changes[i]} confirming />)}
      <RuleDiff data={data} preview={review.preview} />
      <Risk proposal={proposal} />
      {kind && <Checkbox checked={checked} onChange={setChecked}>{dynamic ? '我已核对所有设备及动态范围，包含未来匹配主机。' : '我已核对规则、优先次序与设备范围。'}</Checkbox>}
    </Dialog>
  )
}

function RuleDiff({ data, preview }: { data: Workspace; preview: Preview }) {
  return (
    <div className="stack break">
      <p><strong>受影响设备：</strong>{preview.devices?.map((id) => `${nameOf(data.devices, id)}（${id}）`).join('、') || '未知'}</p>
      <div className="ai-diff">
        {preview.diff?.map((line, i) => <code key={i} data-sign={line[0]}>{line}</code>)}
      </div>
    </div>
  )
}

export function PreviewDetails({ data, preview: result, instances, kind }: {
  data: Workspace; preview: Preview; instances: string[]; kind?: ReturnType<typeof proposalKind>
}) {
  const { impacts, attributedDomains, conflicts, observations, warnings } = reviewImpact(result)
  const count = result.matchedDomains ?? attributedDomains
  return <div className="stack ai-divider">
    <div className="inline small" role="status">
      <strong>模拟去向</strong>
      {count > 0 && <span>{result.matchedDomains == null ? '已归因改道域名' : '历史匹配域名'} · {count}</span>}
      {result.truncated && <span className="tag warn">样本已截断</span>}
      {instances.length === 1 && result.unknownBytes > 0 && <span className="tag warn">无法判断 {bytes(result.unknownBytes)}</span>}
      <span className="hint">{result.coverage || '没有覆盖率信息'}</span>
    </div>
    {impacts.map((impact) => <DeviceImpact key={impact.device} data={data} impact={impact} dynamic={result.matchedDomains != null} />)}
    {!impacts.length && <p className="muted">没有可展示的路径样本</p>}
    {!!observations.length && <details><summary>实际观测 · {observations.length}</summary>
      {observations.map((text, i) => <p key={i}>{text}</p>)}
    </details>}
    {!!conflicts.length && <div className="ai-conflicts stack">
      {conflicts.map((rows, i) => {
        const { kind, device, rule, line } = rows[0]
        const title = kind === 'manual_move' || kind === 'manual_target' ? '原手写规则' : '优先级冲突'
        const possible = rows.some((row) => row.uncertain)
        return <details className="ai-conflict" key={i}>
          <summary>{title} · {rows.length} · {nameOf(data.devices, device)} · {lineName(data, line)}{possible && ' · 可能命中'}</summary>
          <span className="hint">{kind} · </span><code>{rule}</code>
          {rows.map((row, j) => <p key={j}>{row.detail}</p>)}
        </details>
      })}
    </div>}
    {warnings.map((text, i) => <Notice kind="warn" key={i}>{text}</Notice>)}
    <details><summary>{kind && `${kind} · `}规则与位置 · 完整差异</summary>
      <RuleDiff data={data} preview={result} />
    </details>
  </div>
}

function DeviceImpact({ data, impact, dynamic }: {
  data: Workspace; impact: ReturnType<typeof reviewImpact>['impacts'][number]; dynamic: boolean
}) {
  const device = nameOf(data.devices, impact.device)
  return <section className="ai-impact" aria-label={device}>
    <h3>{device}</h3>
    {!impact.paths.length && <span className="muted">{dynamic ? '无历史匹配样本' : '没有可展示的路径样本'}</span>}
    {impact.paths.map((rows, i) => {
      const first = rows[0]
      const path = `${lineName(data, first.before)} → ${lineName(data, first.after)}`
      const label = `${dynamic ? '匹配主机' : '域名与样本'} · ${new Set(rows.map((row) => row.domain)).size}`
      return <div key={i} className="ai-path">
        <div className="inline">
          <strong>{path}</strong>
          <span className={first.uncertain || first.shadowed ? 'tag warn' : 'tag'}>{routeImpact(first)}</span>
          {first.shadowed && first.uncertain && <span className="tag warn">不确定</span>}
        </div>
        <details><summary aria-label={`${label} · ${device} · ${path}`}>{label}</summary>
          {rows.map((row, j) => <p key={j}>{row.domain || '缺少域名'} {row.instance && nameOf(data.instances, row.instance)} {row.bytes > 0 && bytes(row.bytes)}</p>)}
        </details>
      </div>
    })}
  </section>
}

export function Observation({ data, proposal: p }: { data: Workspace; proposal: Proposal }) {
  const [effect, setEffect] = useState<Effect>()
  const [check, busy] = useAction(async () => setEffect(await aiPost<Effect>('effect', { id: p.id })))
  return (
    <section className="stack ai-divider">
      <div className="inline"><h2 className="grow">发布后观察</h2><Button onClick={() => void check()} busy={busy}>{effect ? '更新观察' : '查看效果'}<ArrowRight size={15} aria-hidden /></Button></div>
      <p className="hint"><Link to="/devices">订阅生成与拉取</Link>不等于已采用。只对比有配置证据的前后等长窗口，不将变化归因于这次发布。</p>
      {effect && <>
        <p className="ai-text">{effect.summary}</p>
        {effect.rows?.length ? <div className="ai-table"><table>
          <thead><tr><th>实例 / 设备</th><th>域名</th><th>实际线路</th><th>发布前</th><th>发布后</th></tr></thead>
          <tbody>{effect.rows.map((r, i) => <tr key={`${r.instance}:${r.device}:${r.domain}:${r.line}:${i}`}>
            <td>{r.instance && <span className="hint">{nameOf(data.instances, r.instance)} / </span>}{nameOf(data.devices, r.device)}</td>
            <td>{r.domain}</td><td>{lineName(data, r.line)}</td><td>{bytes(r.before)}</td><td>{bytes(r.after)}</td>
          </tr>)}</tbody>
        </table></div> : <Notice>待观察：暂时没有可比的路径数据。</Notice>}
      </>}
    </section>
  )
}
