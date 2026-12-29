import { ArrowDown, ArrowUp, Pencil, Plus } from 'lucide-react'
import { useState } from 'react'
import { changeDraft, useDraft, usePreview, useSources, useView } from '../lib/data'
import { COLORS, MODES, newId, plain, REGIONS } from '../lib/format'
import { aiUsesLine } from '../lib/layers'
import { replaceLine } from '../lib/overlay'
import type { Config, Line, LineMode, Source } from '../lib/types'
import { HealthEditor, healthName } from './line-health'
import { Badge, Button, Checkbox, Choices, Dot, Empty, FormDialog, IconButton, Loading, More, PageHeader, TextField } from '../ui'
import { decode, destinations, followers, makeEditing } from './editing'
import { routeOf } from './overview'

const modeHints: Record<LineMode, string> = {
  auto: '自动用最快的节点。',
  fallback: '先用排在前面的机场或节点，它整个连不上时才换下一个。',
  manual: '在客户端里自己选节点，不会自动换。适合要求固定登录地点的服务。',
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
      <PageHeader title="线路" actions={c.lines.length ? add : undefined}>把机场和节点组合成线路，再在流量页决定什么走哪条。</PageHeader>
      {c.lines.length ? (
        <div className="list">
          {c.lines.map((l) => <LineRow key={l.id} l={l} all={sources.data} onEdit={() => setEditing(l)} />)}
        </div>
      ) : <Empty title="还没有线路" action={add}>比如把稳定的机场放进“高质量”，把便宜的放进“大流量”。</Empty>}
      {editing && <LineDialog line={editing} defaults={c.test} all={sources.data} exists={c.lines.some((l) => l.id === editing.id)} onClose={() => setEditing(null)} />}
    </>
  )
}

function LineRow({ l, all, onEdit }: { l: Line; all: Source[]; onEdit: () => void }) {
  const preview = usePreview(l)
  const names = (l.sources ?? []).map((id) => all.find((s) => s.id === id)?.name).filter(Boolean)
  const count = preview.data?.reduce((n, g) => n + g.nodes.length, 0)
  const filters = [...(l.regions ?? []).map((r) => REGIONS[r]), l.include && `包含 ${l.include}`, l.exclude && `排除 ${l.exclude}`].filter(Boolean)
  return (
    <div className="item">
      <div className="row line-row">
        <Badge name={l.name} color={l.color} />
        <div className="title">{l.name}</div>
        <div className="from">
          {names.length ? names.join(l.mode === 'fallback' ? ' → ' : '、') : <span className="warn-text">还没有机场或节点</span>}
          {filters.length > 0 && <div className="sub">{filters.join(' · ')}</div>}
        </div>
        <div className="mode muted">{MODES[l.mode]}{l.mode !== 'manual' && l.health && <div className="sub">{healthName(l.health)} · {l.health.interval}s</div>}</div>
        <div className={`number ${count === 0 ? 'warn-text' : ''}`}>{count === undefined ? '' : `${count} 个`}</div>
        <div className="buttons"><IconButton label={`编辑 ${l.name}`} onClick={onEdit}><Pencil size={16} /></IconButton></div>
      </div>
    </div>
  )
}

function LineDialog({ line, defaults, all, exists, onClose }: { line: Line; defaults: Config['test']; all: Source[]; exists: boolean; onClose: () => void }) {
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
  const save = () => {
    const next = { ...l, name: l.name.trim(), health: l.mode === 'manual' ? undefined : l.health }
    return changeDraft((c) => ({
      ...c,
      lines: c.lines.some((x) => x.id === l.id) ? c.lines.map((x) => (x.id === l.id ? next : x)) : [...c.lines, next],
      defaultLine: c.defaultLine || l.id,
    }), `${exists ? '已保存' : '已新建'}线路 ${next.name}`)
  }
  const [removing, setRemoving] = useState(false)
  if (removing) return <DeleteLine line={line} onClose={onClose} />
  const ordered = [...chosen.map((id) => all.find((s) => s.id === id)!), ...all.filter((s) => !chosen.includes(s.id))]
  return (
    <FormDialog wide title={exists ? `编辑 ${line.name}` : '新建线路'} submit={exists ? '保存' : '新建'} disabled={!l.name.trim()} onClose={onClose} onSubmit={save}
      extra={exists && <Button kind="danger" onClick={() => setRemoving(true)}>删除</Button>}>
      <TextField label="名称" value={l.name} required autoFocus onChange={(name) => set({ name })} placeholder="高质量" />
      <div className="field">
        <span className="label">用哪些机场和节点</span>
        {all.length ? (
          <ul className="list">
            {ordered.map((s) => {
              const i = chosen.indexOf(s.id)
              return (
                <li key={s.id} className="item inline" style={{ minHeight: 40 }}>
                  <span className="grow">
                    <Checkbox checked={i >= 0} onChange={(on) => set({ sources: on ? [...chosen, s.id] : chosen.filter((id) => id !== s.id) })}>
                      {s.name} <span className="muted">{s.kind ? '自己的节点' : `${s.nodes} 个节点`}{!s.enabled && '，已停用'}</span>
                    </Checkbox>
                  </span>
                  {l.mode === 'fallback' && i >= 0 && chosen.length > 1 && (
                    <>
                      <IconButton label={`${s.name} 上移`} disabled={i === 0} onClick={() => swap(i, -1)}><ArrowUp size={15} /></IconButton>
                      <IconButton label={`${s.name} 下移`} disabled={i === chosen.length - 1} onClick={() => swap(i, 1)}><ArrowDown size={15} /></IconButton>
                    </>
                  )}
                </li>
              )
            })}
          </ul>
        ) : <p className="muted">还没有机场或节点，请先到节点页添加。</p>}
      </div>
      <Choices label="怎么选节点" value={l.mode} onChange={(mode) => set({ mode })} options={(Object.keys(MODES) as LineMode[]).map((mode) => ({ value: mode, label: MODES[mode] }))} hint={modeHints[l.mode]} />
      <HealthEditor mode={l.mode} defaults={defaults} value={l.health} onChange={(health) => set({ health })} />
      <div className="field">
        <span className="label">只用这些地区的节点</span>
        <div className="choices">
          {Object.entries(REGIONS).map(([code, name]) => (
            <button key={code} type="button" className="choice" aria-pressed={regions.includes(code)}
              onClick={() => set({ regions: regions.includes(code) ? regions.filter((r) => r !== code) : [...regions, code] })}>{name}</button>
          ))}
        </div>
        <p className="hint">不选就是都用。只筛选机场的节点，自己的节点总会用上。</p>
      </div>
      <More open={!!line.include || !!line.exclude}>
        <div className="fields">
          <TextField label="只要名称包含" value={l.include} onChange={(include) => set({ include })} placeholder="IPLC|专线" hint="多个词用 | 隔开，也可以写正则表达式。" />
          <TextField label="不要名称包含" value={l.exclude} onChange={(exclude) => set({ exclude })} placeholder="游戏|x10" />
        </div>
        <div className="field">
          <span className="label">颜色</span>
          <div className="swatches" role="radiogroup" aria-label="颜色">
            {COLORS.map((color, i) => (
              <button key={color} type="button" role="radio" className="swatch" aria-checked={l.color === color} aria-label={`颜色 ${i + 1}`} onClick={() => set({ color })}><Dot color={color} /></button>
            ))}
          </div>
        </div>
      </More>
      {preview.error ? <p className="error-text">{preview.error.message}</p> : chosen.length > 0 && (
        <details className="preview">
          <summary className={total ? '' : 'warn-text'}>{total ? `会用到 ${total} 个节点` : '没有符合条件的节点'}</summary>
          <ul className="columns scroll">{preview.data?.flatMap((g) => g.nodes).map((n) => <li key={n} className="truncate" title={n}>{plain(n)}</li>)}</ul>
        </details>
      )}
    </FormDialog>
  )
}

/** Asks where the traffic of the line goes instead. */
function DeleteLine({ line, onClose }: { line: Line; onClose: () => void }) {
  const draft = useDraft()
  const view = useView()
  const [to, setTo] = useState('')
  const c = draft.data?.config
  if (!c || !view.data) return null
  if (aiUsesLine(c, line.id)) return <FormDialog title="这条线路还不能删除" submit="知道了" onClose={onClose} onSubmit={async () => true}
    description={`AI 专用层仍指向“${line.name}”。请先在 AI 工作台审核并发布改道或移除规则的提案。`} />
  const v = view.data
  const users = v.categories.filter((x) => routeOf(x.target, c) === line.id).map((x) => (x.name === v.final ? '其他所有' : plain(x.name)))
  const hidden = c.layers.some((l) => l.overlay.categories?.some((x) => x.target?.line === line.id))
  const { layer } = makeEditing(c, v)
  const rest = { ...c, lines: c.lines.filter((l) => l.id !== line.id) }
  const target = decode(to || (rest.lines[0] ? `line:${rest.lines[0].id}` : 'direct'))
  return (
    <FormDialog danger title={`删除 ${line.name}？`} submit="删除" disabled={users.length > 0 && !to} onClose={onClose}
      onSubmit={() => changeDraft((x) => (users.length || hidden || x.defaultLine === line.id ? replaceLine(x, line.id, target, layer, followers(v)) : { ...x, lines: x.lines.filter((l) => l.id !== line.id) }), `已删除线路 ${line.name}`)}>
      {users.length > 0 ? <Choices label={`现在走这条线路的 ${users.join('、')}，之后改走`} value={to} options={destinations(rest)} onChange={setTo} /> : <p className="muted">现在没有流量走这条线路。</p>}
    </FormDialog>
  )
}
