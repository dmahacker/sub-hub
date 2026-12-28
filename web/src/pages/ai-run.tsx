import { useRef, useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { scopeText, type Run, type RunStep, type Workspace } from '../lib/ai'
import { aiPost, proposalLink, runLink, running } from '../lib/ai-api'
import { hasRoutingAccess } from '../lib/ai-readiness'
import { useAction } from '../lib/data'
import { fullTime } from '../lib/format'
import { Button, FormDialog, Notice } from '../ui'

const stepStatuses = new Map([
  ['running', '运行中'], ['completed', '已完成'], ['failed', '失败'], ['recoverable', '可纠正'],
  ['interrupted', '已中断'], ['cancelled', '已取消'],
])
const toolNames = new Map([
  ['get_routing', '读取分流配置'], ['query_traffic', '查询流量'], ['explain_route', '解释命中路径'],
  ['list_versions', '查看发布版本'], ['simulate_changes', '模拟变更'],
  ['suggest_policy', '建议策略'], ['propose_changes', '提交待审提案'],
])
const stepName = ({ kind, name }: RunStep) => kind === 'model' ? '调用模型' : kind === 'tool' ? toolNames.get(name ?? '') ?? '工具调用' : '未知步骤'
// Input, output and error are server-sanitized summaries, not raw model or tool payloads.
const hasStepSummaries = ({ kind, name, status }: RunStep) => stepStatuses.has(status) && (kind === 'model' || (kind === 'tool' && toolNames.has(name ?? '')))
const reported = (value: unknown): value is number => typeof value === 'number' && Number.isSafeInteger(value) && value >= 0
const usageFields = [['promptTokens', '输入'], ['completionTokens', '输出'], ['totalTokens', '合计']] as const

function tokenUsage(models: RunStep[]) {
  return usageFields.flatMap(([field, label]) => {
    const values = models.map((step) => step[field]).filter(reported)
    if (!values.length) return []
    return [`${label} ${values.reduce((sum, n) => sum + n, 0)}${values.length < models.length ? '（部分）' : ''}`]
  }).join(' · ')
}

export function RunTrace({ run }: { run: Run }) {
  const steps = run.steps?.toSorted((a, b) => a.index - b.index) ?? []
  const models = steps.filter((step) => step.kind === 'model')
  const tools = steps.filter((step) => step.kind === 'tool')
  const usage = tokenUsage(models)
  const active = steps.findLast((step) => step.status === 'running')
  const lastFailure = steps.findLast((step) => step.status === 'failed' && hasStepSummaries(step))
  const duration = run.status !== 'running' && reported(run.durationMs) ? `耗时 ${run.durationMs} ms` : undefined
  const progress = active ? `正在执行：${stepName(active)}` : steps.length ? '正在运行，等待下一步或运行结果' : '正在运行，等待步骤记录'
  return (
    <div className="stack ai-divider">
      {run.status === 'running' && <p className="hint" role="status">{progress}</p>}
      {run.status === 'failed' && lastFailure?.error && lastFailure.error !== run.error && <Notice kind="error">{stepName(lastFailure)}：{lastFailure.error}</Notice>}
      {steps.length > 0 ? <>
        <p className="hint">已记录：模型 {models.length} 次 · 工具 {tools.length} 次{duration && ` · ${duration}`}</p>
        <p className="hint">{usage ? `Token 用量（由模型服务报告）：${usage}` : '暂无已报告的 Token 用量'}</p>
        <details>
          <summary>运行步骤（{steps.length}）</summary>
          <ol className="stack ai-run-steps" role="list">
            {steps.map((step) => <TraceStep key={step.index} step={step} runIsActive={run.status === 'running'} />)}
          </ol>
        </details>
      </> : <>
        {duration && <p className="hint">{duration}</p>}
        {run.status !== 'running' && <p className="hint">未记录运行步骤。</p>}
      </>}
    </div>
  )
}

function TraceStep({ step, runIsActive }: { step: RunStep; runIsActive: boolean }) {
  const { index, kind, status, at, durationMs, input, output, error } = step
  const state = status === 'running' && !runIsActive ? undefined : stepStatuses.get(status)
  const usage = kind === 'model' && tokenUsage([step])
  const time = at && Number.isFinite(Date.parse(at)) && fullTime(at)
  return (
    <li className="ai-run-step">
      <div className="inline"><strong>{index}. {stepName(step)}</strong><span className={`tag${status === 'recoverable' || status === 'failed' ? ' warn' : ''}`}>{state ?? '状态未知'}</span></div>
      <div className="inline hint">
        {time && <time dateTime={at}>{time}</time>}
        {status !== 'running' && reported(durationMs) && <span>耗时 {durationMs} ms</span>}
        {usage && <span>Token：{usage}</span>}
      </div>
      {hasStepSummaries(step) && <>
        {input && <p className="hint">输入摘要：{input}</p>}
        {output && <p className="hint">输出摘要：{output}</p>}
        {error && <p className="hint">原因：{error}</p>}
      </>}
    </li>
  )
}

function retryBody(run: Run) {
  const { kind, prompt, previous, proposal } = run
  return run.status === 'failed' && (kind === 'analysis' || kind === 'policy' || kind === 'chat') && (kind !== 'chat' || prompt?.trim())
    ? { kind, prompt, previous, proposal } : undefined
}

function retryUnavailable(data: Workspace, run: Run) {
  if (!retryBody(run)) return '原任务类型或提示词不可用。'
  if (!data.settings.enabled) return '请先启用内置 AI。'
  if (!data.version) return '请先发布配置。'
  if (run.kind !== 'chat' && !hasRoutingAccess(data)) return '请先授权已发布设备。'
  if (running(data)) return '已有 AI 任务在运行。'
  return ''
}

function retryContext(data: Workspace) {
  const { model, baseUrl, scope } = data.settings
  return JSON.stringify([data.version, model, baseUrl, scope])
}

export function RetryRun({ data, run, load }: { data: Workspace; run: Run; load: () => Promise<Workspace | undefined> }) {
  const [confirm, setConfirm] = useState(false)
  const navigate = useNavigate()
  const unavailable = retryUnavailable(data, run)
  return (
    <div className="inline">
      <Button disabled={!!unavailable} onClick={() => setConfirm(true)}>重新运行</Button>
      {unavailable && <span className="hint">{unavailable}</span>}
      {confirm && <RetryRunDialog run={run} data={data} load={load} close={() => setConfirm(false)} onStarted={(id) => navigate(runLink(id))} />}
    </div>
  )
}
export function RetryRunDialog({ data, run, load, close, onStarted }: {
  data: Workspace; run: Run; load: () => Promise<Workspace | undefined>; close: () => void; onStarted: (id: string) => void
}) {
  const submitting = useRef(false)
  const unavailable = retryUnavailable(data, run)
  const [submit] = useAction(async () => {
    const body = retryBody(run)
    if (!body || unavailable) throw new Error(unavailable || '这次运行无法重跑。')
    const fresh = await load()
    const original = fresh?.runs.find(({ id }) => id === run.id)
    if (!fresh || !original || retryUnavailable(fresh, original) || JSON.stringify(retryBody(original)) !== JSON.stringify(body) || retryContext(fresh) !== retryContext(data)) {
      throw new Error('原记录、运行条件、模型或授权已变化。请核对最新内容后再确认。')
    }
    // The server rechecks authorization and selects the current model; no historical settings are sent.
    const { id } = await aiPost<{ id: string }>('run', body)
    onStarted(id)
  })
  return (
    <FormDialog title="确认重新运行？" submit="确认重新运行" disabled={!!unavailable} onClose={() => { if (!submitting.current) close() }}
      onSubmit={async () => {
        if (submitting.current) return false
        submitting.current = true
        try { return await submit() } finally { submitting.current = false }
      }}
      description="会用当前模型和授权重新发送原提示词，创建新任务，可能产生费用。不会发布规则或确认策略。">
      <div className="stack ai-retry-context">
        <p><strong>原提示词：</strong></p>
        <p className="ai-text ai-prompt">{run.prompt || '未填写（按原任务类型运行）'}</p>
        <div className="inline"><strong>原上下文：</strong>
          {run.previous && <Link to={runLink(run.previous)}>上一轮</Link>}
          {run.proposal && <Link to={proposalLink(run.proposal)}>原提案</Link>}
          {!run.previous && !run.proposal && '没有关联记录'}
        </div>
        {(run.previous || run.proposal) && <p className="hint">关联记录只会在当前授权允许时读取。</p>}
        <p><strong>当前模型：</strong>{data.settings.model}</p>
        <p><strong>当前授权：</strong>{scopeText(data, data.settings.scope)}</p>
        {unavailable && <Notice kind="warn">{unavailable}</Notice>}
      </div>
    </FormDialog>
  )
}
