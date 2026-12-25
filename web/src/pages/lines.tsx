import { ArrowDown, ArrowUp, Pencil, Plus } from 'lucide-react'
import { useState } from 'react'
import { changeDraft, useDraft, usePreview, useSources } from '../lib/data'
import { COLORS, MODES, newId, plain, REGIONS } from '../lib/format'
import type { Line, LineMode, Source } from '../lib/types'
import { Badge, Button, Checkbox, Dot, Empty, FormDialog, IconButton, Loading, PageHeader, TextField } from '../ui'

const modeHints: Record<LineMode, string> = {
  auto: '在所有符合条件的节点里自动选最快的。',
  fallback: '按来源的顺序使用：前一个机场整体不可用时，才换下一个。每个机场内自动选最快的。',
  manual: '在设备的面板里自己选节点，IP 不会自动变化。适合需要固定登录地点的服务。',
}

export function LinesPage() {
  const draft = useDraft()
  const sources = useSources()
  const [editing, setEditing] = useState<Line | null>(null)
  if (!draft.data || !sources.data) return <Loading error={draft.error ?? sources.error} />
  const c = draft.data.config
  const create = () => {
    const used = c.lines.map((l) => l.color)
    setEditing({ id: newId(), name: '', color: COLORS.find((x) => !used.includes(x)) ?? COLORS[0], sources: [], regions: [], include: '', exclude: '', mode: 'auto' })
  }
  const add = <Button kind="primary" onClick={create}><Plus size={16} aria-hidden />新建线路</Button>
  return (
    <>
      <PageHeader title="线路" actions={c.lines.length ? add : undefined}>把机场组合成线路，再在流量页决定什么走哪条。</PageHeader>
      {c.lines.length ? (
        <div className="list">
          {c.lines.map((l) => <LineRow key={l.id} l={l} all={sources.data} isDefault={l.id === c.defaultLine} onEdit={() => setEditing(l)} />)}
        </div>
      ) : <Empty title="还没有线路" action={add}>比如把稳定的机场放进“高质量”，把便宜的放进“大流量”。</Empty>}
      {editing && <LineDialog line={editing} all={sources.data} exists={c.lines.some((l) => l.id === editing.id)} onClose={() => setEditing(null)} />}
    </>
  )
}

function LineRow({ l, all, isDefault, onEdit }: { l: Line; all: Source[]; isDefault: boolean; onEdit: () => void }) {
  const preview = usePreview(l)
  const names = (l.sources ?? []).map((id) => all.find((s) => s.id === id)?.name).filter(Boolean)
  const count = preview.data?.reduce((n, g) => n + g.nodes.length, 0)
  const filters = [...(l.regions ?? []).map((r) => REGIONS[r]), l.include && `包含 ${l.include}`, l.exclude && `排除 ${l.exclude}`].filter(Boolean)
  return (
    <div className="item">
      <div className="row line-row">
        <Badge name={l.name} color={l.color} />
        <div className="title">{l.name}{isDefault && <span className="tag accent">默认</span>}</div>
        <div className="from">
          {names.length ? names.join(l.mode === 'fallback' ? ' → ' : '、') : <span className="warn-text">没有选择来源</span>}
          {filters.length > 0 && <div className="sub">{filters.join(' · ')}</div>}
        </div>
        <div className="mode muted">{MODES[l.mode]}</div>
        <div className={`number ${count === 0 ? 'warn-text' : ''}`}>{count === undefined ? '' : `${count} 个`}</div>
        <div className="buttons"><IconButton label={`编辑 ${l.name}`} onClick={onEdit}><Pencil size={16} /></IconButton></div>
      </div>
    </div>
  )
}

function LineDialog({ line, all, exists, onClose }: { line: Line; all: Source[]; exists: boolean; onClose: () => void }) {
  const [l, setL] = useState(line)
  const set = (change: Partial<Line>) => setL({ ...l, ...change })
  const chosen = (l.sources ?? []).filter((id) => all.some((s) => s.id === id))
  const regions = l.regions ?? []
  const preview = usePreview(l)
  const total = preview.data?.reduce((n, g) => n + g.nodes.length, 0) ?? 0
  const swap = (i: number, by: number) => {
    const list = [...chosen]
    ;[list[i], list[i + by]] = [list[i + by], list[i]]
    set({ sources: list })
  }
  const save = () => changeDraft((c) => ({
    ...c,
    lines: c.lines.some((x) => x.id === l.id) ? c.lines.map((x) => (x.id === l.id ? { ...l, name: l.name.trim() } : x)) : [...c.lines, { ...l, name: l.name.trim() }],
    defaultLine: c.defaultLine || l.id,
  }), `${exists ? '已保存' : '已新建'}线路 ${l.name}`)
  const remove = async () => {
    if (await changeDraft((c) => ({ ...c, lines: c.lines.filter((x) => x.id !== l.id) }), `已删除线路 ${line.name}`)) onClose()
  }
  const ordered = [...chosen.map((id) => all.find((s) => s.id === id)!), ...all.filter((s) => !chosen.includes(s.id))]
  return (
    <FormDialog wide title={exists ? `编辑 ${line.name}` : '新建线路'} submit={exists ? '保存' : '新建'} disabled={!l.name.trim()} onClose={onClose} onSubmit={save}
      extra={exists && <Button kind="danger" onClick={() => void remove()}>删除</Button>}>
      <div className="fields">
        <TextField label="名称" value={l.name} required autoFocus onChange={(name) => set({ name })} placeholder="高质量" />
        <div className="field">
          <span className="label">颜色</span>
          <div className="swatches" role="radiogroup" aria-label="颜色">
            {COLORS.map((color, i) => (
              <button key={color} type="button" role="radio" className="swatch" aria-checked={l.color === color} aria-label={`颜色 ${i + 1}`} onClick={() => set({ color })}><Dot color={color} /></button>
            ))}
          </div>
        </div>
      </div>
      <div className="field">
        <span className="label">选择方式</span>
        <div className="choices" role="radiogroup" aria-label="选择方式">
          {(Object.keys(MODES) as LineMode[]).map((mode) => (
            <button key={mode} type="button" role="radio" className="choice" aria-checked={l.mode === mode} onClick={() => set({ mode })}>{MODES[mode]}</button>
          ))}
        </div>
        <p className="hint">{modeHints[l.mode]}</p>
      </div>
      <div className="field">
        <span className="label">来源</span>
        {all.length ? (
          <ul className="list">
            {ordered.map((s) => {
              const i = chosen.indexOf(s.id)
              return (
                <li key={s.id} className="item inline" style={{ minHeight: 40 }}>
                  <span className="grow">
                    <Checkbox checked={i >= 0} onChange={(on) => set({ sources: on ? [...chosen, s.id] : chosen.filter((id) => id !== s.id) })}>
                      {s.name} <span className="muted">{s.nodes} 个节点{!s.enabled && '，已停用'}</span>
                    </Checkbox>
                  </span>
                  {i >= 0 && chosen.length > 1 && (
                    <>
                      <IconButton label={`${s.name} 上移`} disabled={i === 0} onClick={() => swap(i, -1)}><ArrowUp size={15} /></IconButton>
                      <IconButton label={`${s.name} 下移`} disabled={i === chosen.length - 1} onClick={() => swap(i, 1)}><ArrowDown size={15} /></IconButton>
                    </>
                  )}
                </li>
              )
            })}
          </ul>
        ) : <p className="muted">还没有来源，请先到来源页添加。</p>}
      </div>
      <div className="field">
        <span className="label">只用这些地区</span>
        <div className="choices">
          {Object.entries(REGIONS).map(([code, name]) => (
            <button key={code} type="button" className="choice" aria-pressed={regions.includes(code)}
              onClick={() => set({ regions: regions.includes(code) ? regions.filter((r) => r !== code) : [...regions, code] })}>{name}</button>
          ))}
        </div>
        <p className="hint">不选表示不限。地区根据节点名称识别。</p>
      </div>
      <div className="fields">
        <TextField label="名称包含" value={l.include} onChange={(include) => set({ include })} placeholder="IPLC|专线" hint="支持正则表达式，不区分大小写。" />
        <TextField label="名称排除" value={l.exclude} onChange={(exclude) => set({ exclude })} placeholder="游戏|x10" />
      </div>
      <div className="field">
        <span className="label">{preview.error ? '筛选条件有误' : `符合条件的节点：${total} 个`}</span>
        {preview.error ? <p className="error-text">{preview.error.message}</p> : (
          <ul className="columns scroll" aria-live="polite">
            {preview.data?.flatMap((g) => g.nodes).map((n) => <li key={n} className="truncate" title={n}>{plain(n)}</li>)}
          </ul>
        )}
      </div>
    </FormDialog>
  )
}
