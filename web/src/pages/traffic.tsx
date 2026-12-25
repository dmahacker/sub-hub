import { closestCenter, DndContext, KeyboardSensor, PointerSensor, useSensor, useSensors, type DragEndEvent } from '@dnd-kit/core'
import { SortableContext, sortableKeyboardCoordinates, useSortable, verticalListSortingStrategy } from '@dnd-kit/sortable'
import { CSS } from '@dnd-kit/utilities'
import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { ArrowDown, ArrowUp, ChevronRight, GripVertical, Plus, Search, Trash2, X } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useSearchParams } from 'react-router'
import { api, changeDraft, queries, refresh, useDraft, useView } from '../lib/data'
import { layerName, newId, plain, sectionName, targetLabel } from '../lib/format'
import { addLayer } from '../lib/layers'
import {
  addCategory, addRule, addSection, disableCategory, disableSection, dropStale, enableCategory, enableSection, moveSections, removeRule,
  restoreCategory, restoreSection, setTargets, type Place,
} from '../lib/overlay'
import type { Category, Config, Match, Problem, Rule, Section, Target, View } from '../lib/types'
import { Button, Checkbox, Dot, Empty, Field, FormDialog, IconButton, Loading, Notice, PageHeader, Select, SelectField, TextField, type Option } from '../ui'
import { RulesTab } from './rules'

/** Adjacent sections of one category are shown as a single row. */
interface Group { id: string; category: Category; sections: Section[] }

interface Editing {
  c: Config
  layers?: string[] // what is shown; undefined: all
  layer: string // where changes go
  readOnly: boolean
  above: string[] // layers on top of it, whose objects it cannot refer to
  order: string[] // sections it can refer to
  edit: (change: (c: Config, layer: string) => Config, message: string, show?: (v: View) => View) => Promise<boolean>
}

const encode = (t: Target) => (t.kind === 'line' ? `line:${t.line}` : t.kind)
const decode = (v: string): Target => (v.startsWith('line:') ? { kind: 'line', line: v.slice(5) } : { kind: v as Target['kind'] })

function targetOptions(c: Config): Option[] {
  const fallback = targetLabel({ kind: 'default' }, c)
  return [
    { value: 'default', label: fallback.text, color: fallback.color },
    ...c.lines.map((l) => ({ value: `line:${l.id}`, label: l.name, color: l.color })),
    { value: 'direct', label: '直连', separated: true },
    { value: 'reject', label: '拦截' },
  ]
}

export function TrafficPage() {
  const [params, setParams] = useSearchParams()
  const rules = params.get('tab') === 'rules'
  return (
    <>
      <PageHeader title="流量">决定什么流量走哪条线路。从上往下匹配，先匹配到的生效。</PageHeader>
      <div className="tabs" role="tablist">
        <button type="button" role="tab" aria-selected={!rules} onClick={() => setParams({})}>分流</button>
        <button type="button" role="tab" aria-selected={rules} onClick={() => setParams({ tab: 'rules' })}>规则来源</button>
      </div>
      {rules ? <RulesTab /> : <Split onSetup={() => setParams({ tab: 'rules' })} />}
    </>
  )
}

function Split({ onSetup }: { onSetup: () => void }) {
  const draft = useDraft()
  const [shown, setShown] = useState('all')
  const [target, setTarget] = useState('')
  const c = draft.data?.config
  const device = c?.devices.find((d) => d.id === shown)
  const layers = shown === 'all' || !c ? undefined : (device?.layers ?? [])
  const view = useView(layers)
  if (!c) return <Loading error={draft.error} />
  if (!c.base.url) return <Empty title="先选一份基础规则" action={<Button kind="primary" onClick={onSetup}>去选择</Button>}>基础规则决定流量怎么分类，例如 ACL4SSR。选好后就能在这里给每一类指定线路。</Empty>
  if (!view.data) return <Loading error={view.error} retry={() => void view.refetch()} />

  const pages = c.layers.filter((l) => !l.feed)
  const layer = pages.some((l) => l.id === target) ? target : (pages.at(-1)?.id ?? '')
  const edit: Editing['edit'] = async (change, message, show) => {
    if (show) queries.setQueryData<View>(['view', layers ?? 'all'], (v) => v && show(v))
    const ok = await changeDraft((x) => {
      if (x.layers.some((l) => l.id === layer)) return change(x, layer)
      const made = addLayer(x, { name: '我的规则', overlay: {} }) // the first edit creates a layer
      return change(made.config, made.id)
    }, message)
    if (!ok) refresh('view')
    return ok
  }
  const above = layer ? c.layers.slice(c.layers.findIndex((l) => l.id === layer) + 1).map((l) => l.id) : []
  const order = view.data.sections.filter((s) => !above.includes(s.origin)).map((s) => s.id)
  const e: Editing = { c, layers, layer, readOnly: shown === 'base', above, order, edit }
  return (
    <>
      <div className="toolbar">
        <SelectField label="查看" value={shown} onChange={setShown} options={[
          { value: 'all', label: '最终结果' }, { value: 'base', label: '只看基础规则' },
          ...c.devices.map((d, i) => ({ value: d.id, label: `${d.name} 的结果`, separated: i === 0 })),
        ]} />
        <SelectField label="改动写入" value={layer} onChange={setTarget} disabled={!pages.length || shown === 'base'} placeholder="我的规则（自动新建）"
          options={pages.map((l) => ({ value: l.id, label: l.name }))} />
        <MatchForm e={e} />
      </div>
      {device && layer && !device.layers?.includes(layer) && <div className="notices"><Notice kind="warn">{device.name} 没有使用“{layerName(layer, c.layers)}”，写入这一层的改动对它无效。</Notice></div>}
      <Problems v={view.data} c={c} />
      <Table v={view.data} e={e} />
      <Disabled e={e} />
      <Skipped v={view.data} />
      <p className="hint" style={{ marginTop: 18, maxWidth: '68ch' }}>
        如果在设备的面板上给某一类手动选过别的线路，会以设备上的选择为准。在面板里选回“默认”，就会重新跟随这里的设置。
      </p>
    </>
  )
}

function Problems({ v, c }: { v: View; c: Config }) {
  if (!v.problems.length) return null
  const blocking = v.problems.some((p) => p.blocking)
  const name = (p: Problem) => (v.categories.some((x) => x.name === p.object) ? plain(p.object) : plain(sectionName(p.object)))
  const editable = (p: Problem) => !p.blocking && p.change && c.layers.some((l) => l.id === p.layer && !l.feed)
  return (
    <div className="notices">
      <Notice kind={blocking ? 'error' : 'warn'}>
        <strong>需要处理</strong>{blocking ? '，处理前不会更新订阅' : '，不影响发布'}
        <ul>
          {v.problems.map((p, i) => (
            <li key={i}>
              <span className="grow">{name(p)}：{p.message}{p.layer && <span className="muted">（{layerName(p.layer, c.layers)}）</span>}</span>
              {editable(p) && <Button onClick={() => void changeDraft((x) => dropStale(x, p.layer!, p), '已移除失效的改动')}>移除这项改动</Button>}
            </li>
          ))}
        </ul>
      </Notice>
    </div>
  )
}

function Table({ v, e }: { v: View; e: Editing }) {
  const [selected, setSelected] = useState<string[]>([])
  const [params] = useSearchParams()
  const show = params.get('show') // a category to open, from the overview
  const shownRow = show === v.final ? 'final' : v.sections.find((s) => s.category === show)?.id
  const [open, setOpen] = useState<string[]>(shownRow ? [shownRow] : [])
  useEffect(() => {
    if (shownRow) document.getElementById(`row-${shownRow}`)?.scrollIntoView({ block: 'center' })
  }, [])
  const [adding, setAdding] = useState(false)
  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 5 } }),
    useSensor(KeyboardSensor, { coordinateGetter: sortableKeyboardCoordinates }),
  )
  const byName = new Map(v.categories.map((x) => [x.name, x]))
  const groups: Group[] = []
  for (const s of v.sections) {
    const last = groups.at(-1)
    if (last?.category.name === s.category) last.sections.push(s)
    else groups.push({ id: s.id, category: byName.get(s.category)!, sections: [s] })
  }
  const final = byName.get(v.final)
  if (!final) return null

  const retarget = (names: string[], value: string) => {
    const t = decode(value)
    const what = names.length === 1 ? plain(names[0]) : `${names.length} 个分类`
    return e.edit((c, layer) => setTargets(c, layer, names, t), `${what} 改走 ${targetLabel(t, e.c).text}`, (old) => ({
      ...old, categories: old.categories.map((x) => (names.includes(x.name) ? { ...x, target: t, targetFrom: e.layer } : x)),
    }))
  }
  const move = (ids: string[], place: Place) => e.edit((c, layer) => moveSections(c, layer, ids, place), '已调整顺序', (old) => {
    const rest = old.sections.filter((s) => !ids.includes(s.id))
    const at = rest.findIndex((s) => s.id === (place.before ?? place.after)) + (place.after ? 1 : 0)
    rest.splice(at, 0, ...ids.map((id) => old.sections.find((s) => s.id === id)!))
    return { ...old, sections: rest }
  })
  const dragEnd = ({ active, over }: DragEndEvent) => {
    const from = groups.findIndex((g) => g.id === active.id)
    const to = groups.findIndex((g) => g.id === over?.id)
    if (from < 0 || to < 0 || from === to) return
    const ids = groups[from].sections.map((s) => s.id).filter((id) => e.order.includes(id))
    const usable = (list: Group[]) => list.flatMap((g) => g.sections).map((s) => s.id).filter((id) => e.order.includes(id) && !ids.includes(id))
    const previous = usable(groups.slice(0, to > from ? to + 1 : to)).at(-1)
    const next = usable(groups.slice(to > from ? to + 1 : to))[0]
    if (to > from && previous) void move(ids, { after: previous })
    else if (next) void move(ids, { before: next })
    else if (previous) void move(ids, { after: previous })
  }
  const toggle = (list: string[], x: string) => (list.includes(x) ? list.filter((y) => y !== x) : [...list, x])
  const row = (g: Group, last = false) => (
    <Row key={last ? 'final' : g.id} g={g} last={last} e={e} open={open.includes(g.id)} selected={selected.includes(g.category.name)}
      onOpen={() => setOpen(toggle(open, g.id))} onSelect={() => setSelected(toggle(selected, g.category.name))}
      onTarget={(value) => void retarget([g.category.name], value)}>
      {g.sections.map((s) => {
        const at = e.order.indexOf(s.id)
        return <SectionItem key={s.id} s={s} e={e} up={at > 0 ? () => void move([s.id], { before: e.order[at - 1] }) : undefined}
          down={at >= 0 && at < e.order.length - 1 ? () => void move([s.id], { after: e.order[at + 1] }) : undefined} />
      })}
    </Row>
  )
  return (
    <>
      {selected.length > 0 && (
        <div className="selection" role="region" aria-label="批量修改">
          <span className="grow">已选 {selected.length} 个分类</span>
          <Select label="一起改走" placeholder="一起改走…" value="" options={targetOptions(e.c)} onChange={async (value) => { if (await retarget(selected, value)) setSelected([]) }} />
          <Button kind="quiet" onClick={() => setSelected([])}>取消选择</Button>
        </div>
      )}
      <div className="list">
        <DndContext sensors={sensors} collisionDetection={closestCenter} onDragEnd={dragEnd} accessibility={accessibility(groups)}>
          <SortableContext items={groups.map((g) => g.id)} strategy={verticalListSortingStrategy} disabled={e.readOnly}>
            {groups.map((g) => row(g))}
          </SortableContext>
        </DndContext>
        {row({ id: 'final', category: final, sections: [] }, true)}
      </div>
      {!e.readOnly && <p style={{ marginTop: 14 }}><Button onClick={() => setAdding(true)}><Plus size={16} aria-hidden />新增规则</Button></p>}
      {adding && <AddDialog v={v} e={e} onClose={() => setAdding(false)} />}
    </>
  )
}

/** Spoken by screen readers while dragging. */
function accessibility(groups: Group[]) {
  const name = (id: unknown) => plain(groups.find((g) => g.id === id)?.category.name ?? '')
  const place = (id: unknown) => `第 ${groups.findIndex((g) => g.id === id) + 1} 位`
  return {
    screenReaderInstructions: { draggable: '按空格键拿起，用上下方向键移动，再按空格键放下，按 Esc 取消。' },
    announcements: {
      onDragStart: ({ active }: { active: { id: unknown } }) => `已拿起 ${name(active.id)}`,
      onDragOver: ({ active, over }: { active: { id: unknown }; over: { id: unknown } | null }) => (over ? `${name(active.id)} 移到${place(over.id)}` : undefined),
      onDragEnd: ({ active, over }: { active: { id: unknown }; over: { id: unknown } | null }) => (over ? `${name(active.id)} 放在${place(over.id)}` : undefined),
      onDragCancel: ({ active }: { active: { id: unknown } }) => `已取消移动 ${name(active.id)}`,
    },
  }
}

function Row({ g, last, e, open, selected, onOpen, onSelect, onTarget, children }: {
  g: Group; last: boolean; e: Editing; open: boolean; selected: boolean
  onOpen: () => void; onSelect: () => void; onTarget: (value: string) => void; children: React.ReactNode
}) {
  // Everything here belongs to a layer above the one being edited.
  const fixed = e.readOnly || (!last && !g.sections.some((s) => e.order.includes(s.id)))
  const { attributes, listeners, setNodeRef, setActivatorNodeRef, transform, transition, isDragging } = useSortable({ id: g.id, disabled: last || fixed })
  const { category } = g
  const name = plain(category.name)
  const count = g.sections.reduce((n, s) => n + s.count, 0)
  const added = category.origin ?? (g.sections.every((s) => s.origin) ? g.sections[0]?.origin : undefined)
  const notes = [layerName(added || undefined, e.c.layers)]
  if (category.targetFrom && category.targetFrom !== category.origin) notes.push(`${layerName(category.targetFrom, e.c.layers)}改了去向`)
  if (g.sections.some((s) => s.changedBy.length)) notes.push('规则有改动')
  const restorable = category.targetFrom === e.layer && category.origin !== e.layer
  const decided = e.above.includes(category.targetFrom ?? '')
  const value = encode(category.target)
  const options = targetOptions(e.c)
  return (
    <div ref={setNodeRef} id={`row-${g.id}`} data-color={targetLabel(category.target, e.c).color ?? category.target.kind} className={`item on-track ${isDragging ? 'dragging' : ''}`} style={{ transform: CSS.Translate.toString(transform), transition }}>
      <div className="traffic row">
        {last || fixed ? <span /> : (
          <button ref={setActivatorNodeRef} type="button" className="icon-button handle" {...attributes} {...listeners} aria-label={`拖动 ${name} 调整顺序`}><GripVertical size={16} /></button>
        )}
        {e.readOnly || decided ? <span /> : <Checkbox label={`选择 ${name}`} checked={selected} onChange={onSelect} />}
        {last ? <span className="expand" /> : (
          <IconButton className="expand" label={open ? `收起 ${name}` : `查看 ${name} 的规则`} aria-expanded={open} onClick={onOpen}><ChevronRight size={17} className={open ? 'turned' : ''} /></IconButton>
        )}
        <div className="where">
          <div className="title">{last ? <>其他所有 <span className="muted" style={{ fontWeight: 400 }}>{name}</span></> : name}{category.isNew && <button type="button" className="tag accent new" title="基础规则里新出现的分类。点一下表示知道了" aria-label={`${name} 是新增的分类，点击表示知道了`}
            onClick={() => void changeDraft((c) => ({ ...c, knownCategories: [...(c.knownCategories ?? []), category.name] }))}>新增</button>}</div>
          <div className="sub inline" style={{ gap: 4 }}>
            <span>{notes.join(' · ')}</span>
            {restorable && !e.readOnly && <button type="button" className="button quiet small" style={{ minHeight: 0, padding: '0 4px' }}
              onClick={() => void e.edit((c, layer) => restoreCategory(c, layer, category.name), `已还原 ${name} 的去向`)}>还原</button>}
          </div>
        </div>
        <div className="files muted small truncate">{last ? '前面都没匹配到的流量' : [...new Set(g.sections.map((s) => sectionName(s.id, s.url)))].join('、')}</div>
        <div className="number">{last ? '' : `${count} 条`}</div>
        <div className="target">
          <Select label={`${name} 走哪里`} value={options.some((o) => o.value === value) ? value : ''} placeholder="线路不存在" options={options} disabled={e.readOnly || decided} onChange={onTarget}
            title={decided ? `由“${layerName(category.targetFrom, e.c.layers)}”决定，它在当前写入的层上面` : undefined} />
        </div>
      </div>
      {open && !last && (
        <div className="sections">
          {children}
          {!e.readOnly && !e.above.includes(category.origin ?? '') && <div><Button kind="quiet" onClick={() => void e.edit((c, layer) => disableCategory(c, layer, category.name, e.order), `已停用 ${name}`)}>停用整个分类</Button></div>}
        </div>
      )}
    </div>
  )
}

function SectionItem({ s, e, up, down }: { s: Section; e: Editing; up?: () => void; down?: () => void }) {
  const [open, setOpen] = useState(false)
  const name = sectionName(s.id, s.url)
  const readOnly = e.readOnly || !e.order.includes(s.id)
  const changed = s.changedBy.includes(e.layer) && s.origin !== e.layer
  return (
    <div className="section">
      <div className="bar">
        <IconButton label={open ? `收起 ${name}` : `展开 ${name}`} aria-expanded={open} onClick={() => setOpen(!open)}><ChevronRight size={15} className={open ? 'turned' : ''} /></IconButton>
        <span className="name truncate" title={s.url || s.id}>{name} <span className="muted small">{s.count} 条 · {layerName(s.origin || undefined, e.c.layers)}{s.changedBy.length > 0 && ` · ${s.changedBy.map((id) => layerName(id, e.c.layers)).join('、')}有改动`}</span></span>
        {!readOnly && (
          <>
            {changed && <Button kind="quiet" onClick={() => void e.edit((c, layer) => restoreSection(c, layer, s.id, e.order), `已还原 ${name}`)}>还原</Button>}
            <IconButton label={`${name} 上移`} disabled={!up} onClick={up}><ArrowUp size={15} /></IconButton>
            <IconButton label={`${name} 下移`} disabled={!down} onClick={down}><ArrowDown size={15} /></IconButton>
            <Button kind="quiet" onClick={() => void e.edit((c, layer) => disableSection(c, layer, s.id, e.order), s.origin === e.layer ? `已删除 ${name}` : `已停用 ${name}`)}>{s.origin === e.layer ? '删除' : '停用'}</Button>
          </>
        )}
      </div>
      {open && <Rules s={s} e={readOnly ? { ...e, readOnly } : e} />}
    </div>
  )
}

const ruleText = (r: Rule) => `${r.type},${r.value}${r.noResolve ? ',no-resolve' : ''}`
const ruleTypes: Option[] = [
  { value: 'DOMAIN-SUFFIX', label: '域名及子域名' }, { value: 'DOMAIN', label: '完整域名' }, { value: 'DOMAIN-KEYWORD', label: '域名关键词' },
  { value: 'DOMAIN-REGEX', label: '域名正则' }, { value: 'IP-CIDR', label: 'IP 网段' }, { value: 'PROCESS-NAME', label: '进程名' }, { value: 'DST-PORT', label: '目标端口' },
]

function Rules({ s, e }: { s: Section; e: Editing }) {
  const [q, setQ] = useState('')
  const [type, setType] = useState('DOMAIN-SUFFIX')
  const [value, setValue] = useState('')
  const [position, setPosition] = useState('start')
  const [resolve, setResolve] = useState(false)
  const list = useInfiniteQuery({
    queryKey: ['rules', s.id, q, e.layers ?? 'all'],
    queryFn: ({ pageParam }) => {
      const p = new URLSearchParams({ section: s.id, q, offset: String(pageParam) })
      if (e.layers) p.set('layers', e.layers.join(','))
      return api<{ total: number; rules: Rule[] }>('GET', `/view/rules?${p}`)
    },
    initialPageParam: 0,
    getNextPageParam: (page, pages) => {
      const n = pages.reduce((sum, x) => sum + x.rules.length, 0)
      return n < page.total ? n : undefined
    },
    placeholderData: (old) => old,
  })
  const rules = list.data?.pages.flatMap((p) => p.rules) ?? []
  const total = list.data?.pages[0].total ?? 0
  return (
    <div className="rules">
      {s.count > 12 && <input className="input" type="search" aria-label="搜索规则" placeholder={`在 ${s.count} 条里搜索`} value={q} onChange={(ev) => setQ(ev.target.value)} />}
      {list.error ? <Loading error={list.error} /> : (
        <ul className="scroll">
          {rules.map((r) => (
            <li key={ruleText(r)}>
              <span className="type small">{r.type}</span>
              <code className="grow break">{r.value}</code>
              {r.origin && <span className="tag">{layerName(r.origin, e.c.layers)}</span>}
              {!e.readOnly && <IconButton label={`删除 ${r.value}`} onClick={() => void e.edit((c, layer) => removeRule(c, layer, s.id, ruleText(r), e.order), `已删除 ${r.value}`)}><Trash2 size={14} /></IconButton>}
            </li>
          ))}
          {list.data && !rules.length && <li className="muted">没有匹配的规则</li>}
        </ul>
      )}
      {list.hasNextPage && <div className="inline muted small">已显示 {rules.length} / {total} 条 <Button kind="quiet" busy={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()}>再显示一些</Button></div>}
      {!e.readOnly && (
        <form className="add-rule" onSubmit={async (ev) => {
          ev.preventDefault()
          const rule = `${type},${value.trim()}${type === 'IP-CIDR' && !resolve ? ',no-resolve' : ''}`
          if (await e.edit((c, layer) => addRule(c, layer, s.id, rule, position as 'start' | 'end'), `已添加 ${value.trim()}`)) setValue('')
        }}>
          <Select label="规则类型" value={type} options={ruleTypes} onChange={setType} />
          <input className="input" aria-label="规则内容" placeholder={type === 'IP-CIDR' ? '192.0.2.0/24' : type === 'DST-PORT' ? '443' : 'example.com'} value={value} onChange={(ev) => setValue(ev.target.value)} />
          <Select label="加在哪里" value={position} options={[{ value: 'start', label: '加在开头' }, { value: 'end', label: '加在末尾' }]} onChange={setPosition} />
          <Button type="submit" disabled={!value.trim()}>添加</Button>
          {type === 'IP-CIDR' && <Checkbox checked={resolve} onChange={setResolve}>访问域名时也解析 IP 来匹配（会多一次 DNS 查询）</Checkbox>}
        </form>
      )}
    </div>
  )
}

function AddDialog({ v, e, onClose }: { v: View; e: Editing; onClose: () => void }) {
  const [category, setCategory] = useState('new')
  const [name, setName] = useState('')
  const [target, setTarget] = useState('default')
  const [kind, setKind] = useState<'rules' | 'url'>('rules')
  const [text, setText] = useState('')
  const [url, setUrl] = useState('')
  const [place, setPlace] = useState('start')
  const fresh = category === 'new'
  const submit = () => e.edit((c, layer) => {
    const label = fresh ? name.trim() : category
    if (fresh) c = addCategory(c, layer, label, decode(target))
    const first = e.order[0]
    return addSection(c, layer, {
      id: newId('own:'), category: label,
      ...(kind === 'url' ? { url: url.trim() } : { rules: text.split('\n').map((x) => x.trim()).filter((x) => x && !x.startsWith('#')).map((x) => (x.includes(',') ? x : `DOMAIN-SUFFIX,${x}`)) }),
      ...(place === 'start' && first ? { before: first } : {}),
    })
  }, `已新增 ${plain(fresh ? name : category)}`)
  const hidden = fresh && !!e.c.layers.find((l) => l.id === e.layer)?.overlay.categories?.some((x) => x.op === 'disable' && x.name === name.trim())
  const taken = hidden || (fresh && v.categories.some((x) => x.name === name.trim()))
  return (
    <FormDialog title="新增规则" submit="新增" onClose={onClose} onSubmit={submit} disabled={taken || (fresh && !name.trim()) || !(kind === 'url' ? url : text).trim()}>
      <SelectField label="属于哪个分类" value={category} onChange={setCategory}
        options={[{ value: 'new', label: '新建一个分类' }, ...v.categories.map((x, i) => ({ value: x.name, label: plain(x.name), separated: i === 0 }))]} />
      {fresh && (
        <div className="fields">
          <TextField label="分类名称" value={name} required autoFocus onChange={setName} hint={taken ? <span className="error-text">{hidden ? '这个分类被停用了，请先在页面下方恢复它' : '已有这个分类，请在上面直接选择它'}</span> : undefined} />
          <SelectField label="走哪里" value={target} onChange={setTarget} options={targetOptions(e.c)} />
        </div>
      )}
      <div className="field">
        <span className="label">规则内容</span>
        <div className="choices" role="radiogroup" aria-label="规则内容">
          <button type="button" role="radio" className="choice" aria-checked={kind === 'rules'} onClick={() => setKind('rules')}>自己写</button>
          <button type="button" role="radio" className="choice" aria-checked={kind === 'url'} onClick={() => setKind('url')}>规则文件链接</button>
        </div>
      </div>
      {kind === 'rules'
        ? <Field label="每行一条" hint="直接写域名表示该域名及其子域名，也可以写成 IP-CIDR,192.0.2.0/24,no-resolve 这样的完整格式。">{(id) => <textarea id={id} className="input" value={text} onChange={(ev) => setText(ev.target.value)} spellCheck={false} placeholder={'example.com\nDOMAIN-KEYWORD,example'} />}</Field>
        : <TextField label="链接" type="url" value={url} onChange={setUrl} placeholder="https://…/rules.list" hint="ACL4SSR 的 .list 格式，会缓存在服务器上，和基础规则一起更新。" />}
      <SelectField label="位置" value={place} onChange={setPlace} options={[{ value: 'start', label: '最前面，优先匹配' }, { value: 'end', label: '最后，其他规则都没匹配到时才用' }]} hint="之后可以拖动调整。" />
    </FormDialog>
  )
}

function Disabled({ e }: { e: Editing }) {
  const o = e.c.layers.find((l) => l.id === e.layer)?.overlay
  const categories = o?.categories?.filter((x) => x.op === 'disable') ?? []
  const sections = o?.sections?.filter((x) => x.op === 'disable') ?? []
  if (e.readOnly || !categories.length && !sections.length) return null
  return (
    <section style={{ marginTop: 26 }}>
      <h2>在“{layerName(e.layer, e.c.layers)}”里停用的</h2>
      <ul className="pairs" style={{ marginTop: 6 }}>
        {categories.map((x) => <li key={x.name}><span>{plain(x.name)}</span><Button kind="quiet" onClick={() => void e.edit((c, layer) => enableCategory(c, layer, x.name), `已恢复 ${plain(x.name)}`)}>恢复</Button></li>)}
        {sections.map((x) => <li key={x.id}><span>{sectionName(x.id)}</span><Button kind="quiet" onClick={() => void e.edit((c, layer) => enableSection(c, layer, x.id), `已恢复 ${sectionName(x.id)}`)}>恢复</Button></li>)}
      </ul>
    </section>
  )
}

function Skipped({ v }: { v: View }) {
  const list = Object.entries(v.skipped)
  if (!list.length) return null
  return <p className="hint" style={{ marginTop: 18 }}>有 {list.reduce((n, [, x]) => n + x, 0)} 条规则 mihomo 不支持，已跳过：{list.map(([type, n]) => `${type} ${n} 条`).join('，')}。</p>
}

export function MatchForm({ e, onMatch }: { e: Pick<Editing, 'c' | 'layers'>; onMatch?: (m?: Match) => void }) {
  const [host, setHost] = useState('')
  const [asked, setAsked] = useState('')
  // Under the key of the rules, so that it is asked again after every edit.
  const result = useQuery({
    queryKey: ['rules', 'match', asked, e.layers ?? 'all'],
    queryFn: () => {
      const p = new URLSearchParams({ host: asked })
      if (e.layers) p.set('layers', e.layers.join(','))
      return api<Match>('GET', `/match?${p}`)
    },
    enabled: !!asked,
    placeholderData: (old) => old,
    retry: false,
  })
  const m = asked ? result.data : undefined
  const to = m && targetLabel(m.target, e.c)
  useEffect(() => onMatch?.(result.error ? undefined : m), [m, result.error])
  return (
    <>
      <form className="field" onSubmit={(ev) => { ev.preventDefault(); setAsked(host.trim()) }}>
        <label htmlFor="match">查一个域名走哪条线路</label>
        <div className="search">
          <input id="match" className="input" value={host} onChange={(ev) => setHost(ev.target.value)} placeholder="copilot.microsoft.com" spellCheck={false} autoCapitalize="off" />
          <IconButton type="submit" label="测试"><Search size={16} /></IconButton>
        </div>
      </form>
      {asked && (m || result.error) && (
        <div className="match" style={{ flexBasis: '100%', margin: 0 }} role="status">
          <IconButton label="关闭结果" onClick={() => setAsked('')}><X size={15} /></IconButton>
          {result.error && <span className="error-text">{result.error.message}</span>}
          {m && to && !result.error && (
            <>
              <span className="inline"><strong>{m.host}</strong> 属于 {plain(m.category)}，走 {to.color && <Dot color={to.color} />}<strong>{to.text}</strong></span>
              <span className="muted small break">{m.rule === 'FINAL' ? '没有匹配到任何规则，按“其他所有”处理。' : <>匹配的规则：<code>{m.rule}</code>，在 {sectionName(m.section ?? '')}（{layerName(m.layer, e.c.layers)}）</>}</span>
              {m.ipRule && <span className="warn-text small break">这里没有解析 IP，前面还有按 IP 判断的规则。例如匹配到 <code>{m.ipRule}</code> 时，会改按 {plain(m.ipCategory ?? '')} 处理。</span>}
            </>
          )}
        </div>
      )}
    </>
  )
}
