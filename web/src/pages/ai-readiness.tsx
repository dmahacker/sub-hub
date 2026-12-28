import { useState } from 'react'
import { Link } from 'react-router'
import type { Workspace } from '../lib/ai'
import { stageBindings } from '../lib/ai-api'
import type { readiness } from '../lib/ai-readiness'
import { useAction } from '../lib/data'
import { toast } from '../lib/toast'
import type { Draft } from '../lib/types'
import { Button, Select } from '../ui'
import { AccessPanel, type AccessTarget } from './ai-access'

type State = ReturnType<typeof readiness>
interface Props {
  data: Workspace; state: State; draft?: Draft
  select: (id: string) => void; policy: () => void
}

export function Readiness({ data, state, draft, select, policy }: Props) {
  const [access, setAccess] = useState<{ target: AccessTarget; focusDevice?: string }>()
  const { source, sources, rows } = state
  const { done, items, ready } = state.policy
  const builtin = source?.id === 'builtin'
  const [stage, busy] = useAction(async (id: string) => {
    if (await stageBindings(data, draft, [id])) toast({ text: '已写入草稿，请在页面下方查看改动并发布' })
  })
  return <section className="ai-panel stack" aria-label="来源与设备">
    <header className="inline">
      {source ? <>
        <Select label="诊断来源" value={source.id} options={sources.map((s) => ({ value: s.id, label: s.name }))} onChange={select} />
        <Button kind="quiet" onClick={() => setAccess({ target: builtin ? 'grant' : 'token' })}>{builtin ? '调整授权' : '新建令牌'}</Button>
      </> : <>
        <Button onClick={() => setAccess({ target: 'builtin' })}>接入内置 AI</Button>
        <Button onClick={() => setAccess({ target: data.settings.mcpEnabled ? 'token' : 'mcp' })}>接入 MCP</Button>
      </>}
      <span className="grow" />
      <span className="small">策略 {done}/{items.length}</span>
      <Button kind={ready ? 'quiet' : 'primary'} onClick={policy}>{ready ? '已确认 · 编辑' : done < items.length ? '补全缺项' : '核对策略'}</Button>
    </header>
    <Capabilities data={data} state={state} fix={() => setAccess({ target: builtin ? 'grant' : 'token', focusDevice: state.uncovered[0].id })} />
    {source && !!rows.length && <table className="ai-devices" aria-label={`${source.name} 的设备权限`}>
      <thead><tr><th>设备</th><th>流量权限</th><th>提交权限</th><th>AI 规则</th></tr></thead>
      <tbody>{rows.map((row) => <DeviceRow key={row.id} row={row} whole={source.scope.allTraffic}
        busy={busy} stage={state.canEdit ? stage : undefined} />)}</tbody>
    </table>}
    {source && !!data.version && !rows.length && <Link to="/devices">添加设备</Link>}
    {data.dirty && <p className="hint" role="status">草稿待发布 · 请在页面下方「查看改动并发布」</p>}
    {access && <AccessPanel data={data} {...access} close={() => setAccess(undefined)} />}
  </section>
}

function Capabilities({ data, state, fix }: { data: Workspace; state: State; fix: () => void }) {
  const { source, rows, uncovered, known, enabled, canSubmit, canPropose, canDiagnose } = state
  if (!source) return null
  const diagnosis = rows.some((row) => row.granted) ? '✓ 可诊断' : '仅可查整实例流量'
  return <div className="inline small" role="status">
    {data.version > 0 && <span className="tag">{canDiagnose ? diagnosis : '缺少设备授权'}</span>}
    {!source.write && <span className="tag warn">令牌只读</span>}
    {!state.policy.ready && <span className="tag warn">策略待确认</span>}
    {canPropose && <span className="tag accent">✓ 可提议 AI 规则</span>}
    {canSubmit && !canPropose && <span className="tag">手写提案按范围校验</span>}
    {!known && <span className="tag warn">绑定未知</span>}
    {known && !enabled && <span className="tag">AI 规则未启用</span>}
    {!!uncovered.length && <Button className="ai-uncovered" kind="quiet" onClick={fix}>共享范围未覆盖 · {uncovered.map((d) => d.name).join('、')}</Button>}
    <span className="hint">仅管理员发布</span>
    {source.id === 'builtin' && data.settings.schedule && <span className="hint">每天 {data.settings.time} · {data.settings.timezone}</span>}
  </div>
}

function DeviceRow({ row, whole, busy, stage }: { row: State['rows'][number]; whole: boolean; busy: boolean; stage?: (id: string) => void }) {
  const action = row.ai ? '停用' : '启用'
  const traffic = whole ? '✓ 整实例' : '✓ 可查'
  const denied = row.granted ? '— 只读' : '— 未授权'
  return <tr>
    <th scope="row">{row.name}</th>
    <td data-label="流量权限">{row.traffic ? traffic : '— 未授权'}</td>
    <td data-label="提交权限">{row.submit ? '✓ 可提交' : denied}</td>
    <td data-label="AI 规则"><div className="inline">
      <span>{row.ai === undefined ? '未知' : row.ai ? '已启用' : '未启用'}</span>
      {row.pending && <span className="tag warn">{row.pending}</span>}
      {stage && <Button disabled={busy} aria-label={`${action}${row.name}的 AI 规则`} onClick={() => stage(row.id)}>{action}</Button>}
    </div></td>
  </tr>
}
