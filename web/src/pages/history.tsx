import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { api, queries, refresh, useAction, useHistory, useStatus } from '../lib/data'
import { ago, fullTime } from '../lib/format'
import { toast } from '../lib/toast'
import type { Version } from '../lib/types'
import { Button, Dialog, Loading, Notice, Select } from '../ui'

type Action = 'undo' | 'rollback'
type Selection = { from: number; to: number }
type Row = { kind: string; path: string; before: string; after: string }
type Review = { base: number; diff: Row[] | null; stamp: string }
type Entry = Version & {
  parent?: number; title?: string; source?: string; approver?: string; proposalId?: string; undo?: number; rollback?: number
}

const source: Record<string, string> = { manual: '人工', builtin: '内置', agent: '内置', mcp: 'MCP', unknown: '旧版未知' }
const actions = { undo: '撤销这次发布', rollback: '整版回滚' }
const kinds: Record<string, string> = { add: '新增', remove: '删除', modify: '修改', move: '移动' }

export function comparison(versions: number[], from?: number, to?: number): Selection {
  return {
    from: from !== undefined && versions.includes(from) ? from : versions[1] ?? versions[0],
    to: to !== undefined && versions.includes(to) ? to : versions[0],
  }
}

export function historyAction(versions: number[], version: number, parent?: number) {
  return { undo: !!parent && versions.includes(parent), rollback: version !== versions[0] }
}

export function HistoryDiff({ diff }: { diff: Row[] | null }) {
  if (!diff?.length) return <p className="muted">没有变化。</p>
  return <ol className="stack" style={{ padding: 0, listStyle: 'none', overflowWrap: 'anywhere' }}>
    {diff.map(({ kind, path, before, after }, i) => <li key={i}>
      <span className="tag">{kinds[kind]}</span> {path}
      <div className="ai-diff">
        {before && <code data-sign="-">− {before}</code>}
        {after && <code data-sign="+">+ {after}</code>}
      </div>
    </li>)}
  </ol>
}

export function History() {
  const history = useHistory()
  const status = useStatus()
  const [selected, setSelected] = useState<Selection>()
  const [compare, setCompare] = useState<Selection>()
  const [target, setTarget] = useState<{ version: number; action: Action }>()
  const [retry, busy] = useAction(async () => {
    await api('POST', '/history/regenerate')
    refresh('status')
    toast({ text: '已重试生成，请检查设备状态' })
  })
  if (history.isPending || history.isError) return <Loading error={history.error} retry={() => void history.refetch()} />
  const entries: Entry[] = history.data ?? []
  if (!entries.length) return <p className="muted">还没有发布过。</p>
  const versions = entries.map(v => v.version)
  const options = versions.map(v => ({ value: String(v), label: `v${v}` }))
  const { from, to } = comparison(versions, selected?.from, selected?.to)
  const reference = (id: number) => `v${id}${versions.includes(id) ? '' : '（已过期）'}`
  return <>
    {versions.length > 1 && <div className="inline" style={{ flexWrap: 'wrap' }}>
      <Select label="从版本" options={options} value={String(from)} onChange={v => setSelected({ from: Number(v), to })} /> →
      <Select label="到版本" options={options} value={String(to)} onChange={v => setSelected({ from, to: Number(v) })} />
      <Button kind="quiet" onClick={() => setSelected({ from: to, to: from })}>交换</Button>
      <Button disabled={from === to} onClick={() => setCompare({ from, to })}>比较</Button>
    </div>}
    {status.data?.dirty && <Notice kind="warn">请先发布或放弃草稿，再撤销或回滚。</Notice>}
    {status.data?.devices?.some(d => d.error || !d.ready) && <Button busy={busy} onClick={() => void retry()}>重试生成（不发布）</Button>}
    <ul className="stack scroll" style={{ width: '100%', padding: 0, listStyle: 'none' }}>
      {entries.map(v => {
        const allowed = historyAction(versions, v.version, v.parent)
        return <li key={v.version} style={{ overflowWrap: 'anywhere' }}>
          <strong>v{v.version} · {v.title || '配置发布'}</strong> {v.version === versions[0] && <span className="tag accent">正在使用</span>}
          <div className="muted" title={fullTime(v.at)}>
            {ago(v.at)} · {source[v.source ?? 'unknown'] ?? v.source}{v.approver && ` · ${v.approver} 审批`}
            {v.proposalId && <> · <a href={`/ai?proposal=${encodeURIComponent(v.proposalId)}`}>查看提案</a></>}{!!v.parent && ` · 父版 ${reference(v.parent)}`}
            {!!v.undo && ` · 撤销 ${reference(v.undo)}`}{!!v.rollback && ` · 回滚至 ${reference(v.rollback)}`}
          </div>
          <div className="inline" style={{ flexWrap: 'wrap' }}>
            <Button kind="quiet" onClick={() => setCompare({ from: 0, to: v.version })}>查看快照</Button>
            {(['undo', 'rollback'] as const).map(action => allowed[action] && <Button key={action} kind="quiet" disabled={status.data?.dirty}
              onClick={() => setTarget({ version: v.version, action })}>{actions[action]}</Button>)}
          </div>
        </li>
      })}
    </ul>
    {compare && <Compare selection={compare} onClose={() => setCompare(undefined)} />}
    {target && <Restore {...target} onClose={() => setTarget(undefined)} />}
  </>
}

function Compare({ selection, onClose }: { selection: Selection; onClose: () => void }) {
  const { from, to } = selection
  const result = useQuery({ queryKey: ['history', 'compare', from, to], queryFn: () => api<Row[]>('POST', '/history/compare', selection) })
  return <Dialog wide title={from ? `比较 v${from} → v${to}` : `配置快照 v${to}`} onClose={onClose}
    description="只比较配置，不还原当时的外部缓存或运行效果。敏感链接已隐藏。">
    {result.isSuccess ? <HistoryDiff diff={result.data} /> : <Loading error={result.error} retry={() => void result.refetch()} />}
  </Dialog>
}

function Restore({ version, action, onClose }: { version: number; action: Action; onClose: () => void }) {
  const preview = useQuery({ queryKey: ['history-preview', action, version], queryFn: () => api<Review>('POST', '/history/preview', { action, version }),
    gcTime: 0, retry: false, refetchOnWindowFocus: false, refetchOnReconnect: false })
  const [confirm, busy] = useAction(async () => {
    const stamp = preview.data?.stamp
    if (!stamp) return
    const result = await api<{ version: number }>('POST', '/history/confirm', { action, version, stamp })
    await queries.invalidateQueries({ queryKey: ['draft'] })
    refresh()
    toast({ text: `已发布 v${result.version}，设备生成结果见设备状态` })
    onClose()
  })
  return <Dialog wide title={`${actions[action]} · v${version}`} onClose={onClose}
    description="以下改动将作为新版本发布，保留中间版本。不会恢复机场、节点缓存、设备密钥、统计或 AI 设置和策略。"
    footer={<><Button disabled={busy || preview.isFetching} onClick={() => void preview.refetch()}>重新预览</Button>
      <Button kind="danger" busy={busy} disabled={!preview.isSuccess || preview.isFetching || !preview.data?.stamp} onClick={() => void confirm()}>确认并发布</Button></>}>
    {preview.isSuccess ? <><h3>当前 v{preview.data.base} → 新版本</h3><HistoryDiff diff={preview.data.diff} /></> :
      <Loading error={preview.error} retry={() => void preview.refetch()} />}
  </Dialog>
}
