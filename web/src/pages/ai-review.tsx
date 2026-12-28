import { ArrowRight, FileDiff } from 'lucide-react'
import { useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { approval, canApprove, lineName, nameOf, previewKey, scopeText, selectGroup, type Change, type Effect, type Preview, type Proposal, type Review, type Workspace } from '../lib/ai'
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
      <span className="inline small muted"><span className={p.manual ? 'tag warn' : 'tag'}>{p.manual ? '手写规则' : 'AI 专用层'}</span>{states[p.status]} · {ago(p.at)}</span>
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
  return (
    <article className="ai-panel stack">
      <header>
        <div className="inline"><h2 className="grow">{p.title}</h2><span className="tag accent">{states[p.status] ?? p.status}</span></div>
        <p className="hint">#{p.id} · {p.source} · {fullTime(p.at)} · 基于 v{p.base} · 策略 {p.policyVersion}</p>
        <p className="hint">{scopeText(data, p.scope)}</p>
      </header>
      <div className="inline small">
        {p.runId && <Link to={runLink(p.runId)}>查看原分析</Link>}
        {p.parentId && <Link to={proposalLink(p.parentId)}>原提案 #{p.parentId}</Link>}
        {data.proposals.filter((other) => other.parentId === p.id).map((other) => <Link key={other.id} to={proposalLink(other.id)}>后续提案：{other.title}</Link>)}
        {!!p.version && <Link to="/settings">已发布 v{p.version} · 查看版本历史</Link>}
      </div>
      <div><h3>提案依据</h3><p className="ai-text">{p.reason || '未提供依据'}</p></div>
      <div><h3>可能的风险</h3><p className="ai-text">{p.risk || '未说明，请自行核对'}</p></div>
      {p.feedback && <Notice><strong>拒绝原因：</strong>{p.feedback} <Link to="/ai?tab=policy">校准策略</Link></Notice>}
      {p.manual && <Notice kind="warn">涉及手写规则或其优先级，只能单独审核。发布前请核对原规则、位置变化和全部受影响设备。</Notice>}
      {pending ? <Audit data={data} proposal={p} /> : <>
        {!!p.changes.length && <div className="stack ai-divider"><h3>变更组</h3>{p.changes.map((c, i) => <Group key={i} change={c} data={data} />)}</div>}
        {p.status === 'published' && <Observation data={data} proposal={p} />}
      </>}
      {p.status === 'expired' && <Notice>这份提案已失效。请在当前授权下<Link to="/ai">重新运行分析</Link>。</Notice>}
      {(pending || p.status === 'rejected') && <div className="inline ai-divider">
        {pending && <Button onClick={() => setAction('reject')}>拒绝提案</Button>}
        <Button disabled={!data.settings.enabled || running(data) || !data.version} onClick={() => setAction('redo')}>要求重新分析</Button>
        {!data.settings.enabled && <span className="hint">重做需启用内置 AI，或请原 MCP 客户端重新提交。</span>}
      </div>}
      {action && <Feedback proposal={p} redo={action === 'redo'} close={() => setAction(undefined)} />}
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

function Group({ change: c, data }: { change: Change; data: Workspace }) {
  return (
    <span className="break">
      <strong>{actions[c.action] || c.action}</strong> {c.domain && <code>DOMAIN,{c.domain}</code>} {c.category} {c.line && <>→ {lineName(data, c.line)}</>}
      <span className="hint"> {[c.layer && `层 ${c.layer}`, c.section && `段 ${c.section}`, c.before && `移至 ${c.before} 前`].filter(Boolean).join(' · ')}</span>
    </span>
  )
}

function Audit({ data, proposal: p }: { data: Workspace; proposal: Proposal }) {
  const status = useStatus()
  const key = previewKey(data, p, status.data?.revision ?? -1)
  const dirty = data.dirty || !!status.data?.dirty
  const [review, setReview] = useState<Review>()
  const [selected, setSelected] = useState(() => p.changes.map((_, i) => i))
  const [confirm, setConfirm] = useState(false)
  const [error, setError] = useState('')
  const [preview, busy] = useAction(async () => {
    setReview(undefined)
    setConfirm(false)
    setError('')
    const result = await aiPost<Preview>('preview', { id: p.id, selected })
    setReview({ key, selected, preview: result })
  })
  const choose = (next: number[]) => {
    setSelected(next)
    setReview(undefined)
    setError('')
    setConfirm(false)
  }
  const fresh = review?.key.context === key.context ? review : undefined
  const manual = p.manual || !!fresh?.preview.manual
  const ready = fresh && status.data?.version === data.version && !status.error && canApprove(fresh, key, selected, dirty)
  const [publish, publishing] = useAction(async (checked: boolean) => {
    const request = ready && approval(fresh, key, selected, dirty, checked)
    if (!request) return
    try {
      const { version } = await aiPost<{ version: number }>(request.action, request.body)
      toast({ text: `已发布 v${version}，请核对设备生成状态` })
    } catch (err) {
      setError(`${(err as Error).message}。请核对发布记录，重新预览后再确认。`)
    } finally {
      setReview(undefined)
      setConfirm(false)
    }
  })
  return (
    <section className="stack ai-divider">
      <div className="inline"><h3 className="grow">独立变更组 · {selected.length}/{p.changes.length}</h3>
        <Button kind="quiet" disabled={busy} onClick={() => choose(selected.length === p.changes.length ? [] : p.changes.map((_, i) => i))}>{selected.length === p.changes.length ? '取消全选' : '全选'}</Button>
      </div>
      {p.changes.map((change, i) => <Checkbox key={i} disabled={busy} checked={selected.includes(i)} onChange={(on) => choose(selectGroup(selected, i, on))}><Group change={change} data={data} /></Checkbox>)}
      <div className="inline">
        <Button busy={busy} disabled={!selected.length} onClick={() => void preview()}><FileDiff size={16} aria-hidden />{fresh ? '重新预览' : '预览所选改动'}</Button>
        <span className="hint">未选的组不会一起发布，须另行预览。</span>
      </div>
      {dirty && <Notice kind="warn">可以查看差异，但不能发布。请先处理页面下方的未发布草稿。</Notice>}
      {review && !fresh && <Notice kind="warn">配置、策略或授权有变化，原预览已失效。请重新预览。</Notice>}
      {error && <Notice kind="error">{error}</Notice>}
      {fresh && <>
        <PreviewDetails data={data} preview={fresh.preview} instances={p.scope.instances} manual={manual} />
        {!ready && !dirty && <Notice kind="warn">无法核验草稿、设备或规则差异，请刷新后重新预览。</Notice>}
        <div><Button kind={manual ? 'danger' : 'primary'} disabled={!ready} onClick={() => setConfirm(true)}>{manual ? '单独审批手写规则' : '发布所选变更'}</Button></div>
        {ready && confirm && <Confirm manual={manual} data={data} review={fresh} busy={publishing} publish={publish} close={() => setConfirm(false)} />}
      </>}
    </section>
  )
}

function Confirm({ manual, data, review, busy, publish, close }: {
  manual: boolean; data: Workspace; review: Review; busy: boolean; publish: (checked: boolean) => Promise<boolean>; close: () => void
}) {
  const [checked, setChecked] = useState(false)
  return (
    <Dialog title={manual ? '单独确认手写规则变更' : '确认发布所选变更？'} onClose={() => { if (!busy) close() }}
      description={`仅发布已预览的 ${review.selected.length} 组改动。发布后将重新生成设备订阅，不代表客户端已采用。`}
      footer={<><Button disabled={busy} onClick={close}>取消</Button><span className="grow" />
        <Button kind={manual ? 'danger' : 'primary'} busy={busy} disabled={manual && !checked} onClick={() => void publish(checked)}>{manual ? '批准手写变更并发布' : '确认发布'}</Button></>}>
      <RuleDiff data={data} preview={review.preview} />
      {manual && <Checkbox checked={checked} onChange={setChecked}>我已逐项核对原手写规则、优先次序与设备范围，同意更改其内容或效果。</Checkbox>}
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

export function PreviewDetails({ data, preview: result, instances, manual }: { data: Workspace; preview: Preview; instances: string[]; manual: boolean }) {
  const hasSamples = result.unknownBytes > 0 || result.routes?.some((r) => r.bytes > 0)
  return (
    <div className="stack ai-divider">
      <h2>{manual ? '手写规则与优先级 · 实际差异' : '实际规则差异'}</h2>
      <RuleDiff data={data} preview={result} />
      {result.warnings?.map((warning, i) => <Notice kind="warn" key={i}>{warning}</Notice>)}
      <div><h2>模拟去向</h2><p className="hint">
        {result.coverage || '没有覆盖率信息'}
        {instances.length === 1 && hasSamples && ` · 无法判断 ${bytes(result.unknownBytes)}`}
        {result.truncated && ' · 样本已截断'}
      </p></div>
      {result.routes?.length ? <div className="ai-table"><table>
        <thead><tr><th>实例 / 设备</th><th>域名</th><th>原去向</th><th>预计去向</th><th>样本流量 / 预计影响</th></tr></thead>
        <tbody>{result.routes.map((r, i) => (
          <tr key={`${r.instance}:${r.device}:${r.domain}:${i}`}>
            <td>{r.instance && <span className="hint">{nameOf(data.instances, r.instance)} / </span>}{nameOf(data.devices, r.device)}</td>
            <td>{r.domain || '缺少域名'}</td><td>{lineName(data, r.before)}</td><td>{lineName(data, r.after)}</td>
            <td>{r.bytes > 0 && bytes(r.bytes)} <span className={r.uncertain ? 'tag warn' : 'tag'}>
              {r.uncertain ? '不确定' : r.before === r.after ? '不变' : r.bytes > 0 ? '预计改道' : '仅静态模拟'}
            </span></td>
          </tr>
        ))}</tbody>
      </table></div> : <p className="muted">没有可展示的路径样本，请核对静态规则差异。</p>}
      <p className="hint">仅按现有样本模拟，不是客户端完整回放。不确定流量不计入预计改道；不同实例可能重复记录同一流量，不能据此推算节省费用或提速。</p>
    </div>
  )
}

function Observation({ data, proposal: p }: { data: Workspace; proposal: Proposal }) {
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
