import { closestCenter, DndContext, KeyboardSensor, PointerSensor, useSensor, useSensors, type DragEndEvent } from '@dnd-kit/core'
import { SortableContext, sortableKeyboardCoordinates, useSortable, verticalListSortingStrategy } from '@dnd-kit/sortable'
import { CSS } from '@dnd-kit/utilities'
import { ChevronRight, GripVertical } from 'lucide-react'
import { useState } from 'react'
import { changeDraft, useView } from '../lib/data'
import { layerName, plain, sectionTitle, targetLabel } from '../lib/format'
import { Link } from 'react-router'
import { AI_LAYER, aiRulesLink, aiScope } from '../lib/layers'
import { ManualCopy } from './manual-copy'
import { disableCategory, moveSections, type Place } from '../lib/overlay'
import type { Category, Config, Section, View } from '../lib/types'
import { Button, Dot, IconButton, Loading, Notice, SelectField } from '../ui'
import { makeEditing } from './editing'
import { MatchForm } from './match'
import { SectionItem, type Editing } from './sections'

/** Adjacent sections of one category are shown as a single row. */
interface Group { id: string; category: Category; sections: Section[] }

const same = (a: string[], b: string[]) => a.length === b.length && a.every((x) => b.includes(x))

/** What is matched first. Devices are told apart only if they use different layers. */
export function OrderTab({ c }: { c: Config }) {
  const [shown, setShown] = useState('all')
  const all = c.layers.map((l) => l.id)
  const special = c.devices.filter((d) => !same(d.layers ?? [], all))
  const device = special.find((d) => d.id === shown)
  const layers = device ? (device.layers ?? []) : undefined
  const view = useView(layers)
  if (!view.data) return <Loading error={view.error} retry={() => void view.refetch()} />
  const e = makeEditing(c, view.data, layers)
  return (
    <>
      <div className="toolbar">
        {special.length > 0 && <SelectField label="看哪台设备的" value={device ? shown : 'all'} onChange={setShown} options={[{ value: 'all', label: '用全部规则的设备' }, ...special.map((d) => ({ value: d.id, label: d.name }))]} />}
        <MatchForm c={c} layers={layers} detail />
      </div>
      {device && e.layer && !device.layers?.includes(e.layer) && <div className="notices"><Notice kind="warn">{device.name} 没有使用“{layerName(e.layer, c.layers)}”，在这里调整对它无效。</Notice></div>}
      <Order v={view.data} e={e} />
      <Skipped v={view.data} />
    </>
  )
}

function Skipped({ v }: { v: View }) {
  const list = Object.entries(v.skipped)
  if (!list.length) return null
  return <p className="hint" style={{ marginTop: 18 }}>有 {list.reduce((n, [, x]) => n + x, 0)} 条规则 mihomo 不支持，已跳过：{list.map(([type, n]) => `${type} ${n} 条`).join('，')}。</p>
}

/** All sections in the order they are matched. */
export function Order({ v, e }: { v: View; e: Editing }) {
  const [open, setOpen] = useState<string[]>([])
  const ai = new Map(e.c.layers.find((l) => l.id === AI_LAYER)?.overlay.sections?.map((s) => [s.id, s.rules?.[0]]))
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
    <Row key={last ? 'final' : g.id} g={g} last={last} aiRule={ai.get(g.id)} e={e} open={open.includes(g.id)} onOpen={() => setOpen(toggle(open, g.id))}>
      {g.sections.map((s) => {
        if (g.category.origin === AI_LAYER) {
          const rule = ai.get(s.id)
          return <div className="stack" key={s.id}>
            <code className="break">{rule}</code>
            <div className="inline">
              <Link to={aiRulesLink(s.id)}>查看已发布规则</Link>
              {rule && !e.readOnly && <ManualCopy c={e.c} section={s.id} rule={rule} />}
            </div>
          </div>
        }
        const at = e.order.indexOf(s.id)
        return <SectionItem key={s.id} s={s} e={e} up={at > 0 ? () => void move([s.id], { before: e.order[at - 1] }) : undefined}
          down={at >= 0 && at < e.order.length - 1 ? () => void move([s.id], { after: e.order[at + 1] }) : undefined} />
      })}
    </Row>
  )
  return (
    <div className="list">
      <DndContext sensors={sensors} collisionDetection={closestCenter} onDragEnd={dragEnd} accessibility={accessibility(groups)}>
        <SortableContext items={groups.map((g) => g.id)} strategy={verticalListSortingStrategy} disabled={e.readOnly}>
          {groups.map((g) => row(g))}
        </SortableContext>
      </DndContext>
      {row({ id: 'final', category: final, sections: [] }, true)}
    </div>
  )
}

/** Spoken by screen readers while dragging. */
function accessibility(groups: Group[]) {
  const name = (id: unknown) => {
    const category = groups.find((g) => g.id === id)?.category
    return category?.origin === AI_LAYER ? 'AI 规则' : plain(category?.name ?? '')
  }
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

function Row({ g, last, aiRule, e, open, onOpen, children }: {
  aiRule?: string
  g: Group; last: boolean; e: Editing; open: boolean; onOpen: () => void; children: React.ReactNode
}) {
  // Everything here belongs to a layer above the one being edited.
  const fixed = e.readOnly || (!last && !g.sections.some((s) => e.order.includes(s.id)))
  const { attributes, listeners, setNodeRef, setActivatorNodeRef, transform, transition, isDragging } = useSortable({ id: g.id, disabled: last || fixed })
  const { category } = g
  const isAI = category.origin === AI_LAYER
  const name = isAI ? aiScope(aiRule ?? '') : plain(category.name)
  const count = g.sections.reduce((n, s) => n + s.count, 0)
  const added = category.origin ?? (g.sections.every((s) => s.origin) ? g.sections[0]?.origin : undefined)
  const notes = isAI ? ['AI · 只读'] : added ? [layerName(added, e.c.layers)] : []
  if (g.sections.some((s) => s.changedBy.length)) notes.push('规则有改动')
  const to = targetLabel(category.target, e.c)
  return (
    <div ref={setNodeRef} id={`row-${g.id}`} data-color={to.color ?? category.target.kind} className={`item on-track ${isDragging ? 'dragging' : ''}`} style={{ transform: CSS.Translate.toString(transform), transition }}>
      <div className="traffic row">
        {last || fixed ? <span /> : (
          <button ref={setActivatorNodeRef} type="button" className="icon-button handle" {...attributes} {...listeners} aria-label={`拖动 ${name} 调整顺序`}><GripVertical size={16} /></button>
        )}
        {last ? <span className="expand" /> : (
          <IconButton className="expand" label={open ? `收起 ${name}` : `查看 ${name} 的规则`} aria-expanded={open} onClick={onOpen}><ChevronRight size={17} className={open ? 'turned' : ''} /></IconButton>
        )}
        <div className="where">
          <div className="title">{last ? <>其他所有 <span className="muted" style={{ fontWeight: 400 }}>{name}</span></> : name}{!isAI && category.isNew && <button type="button" className="tag accent new" title="规则库里新出现的分类。点一下表示知道了" aria-label={`${name} 是新增的分类，点击表示知道了`}
            onClick={() => void changeDraft((c) => ({ ...c, knownCategories: [...(c.knownCategories ?? []), category.name] }))}>新增</button>}</div>
          {notes.length > 0 && <div className="sub">{notes.join(' · ')}</div>}
        </div>
        <div className="files muted small truncate">{last ? '前面都没匹配到的流量' : isAI ? 'AI 专用层' : [...new Set(g.sections.map((s) => sectionTitle(s)))].join('、')}</div>
        <div className="number">{last ? '' : `${count} 条`}</div>
        <div className="target inline">{to.color && <Dot color={to.color} />}{to.text}</div>
      </div>
      {open && !last && (
        <div className="sections">
          {children}
          {!e.readOnly && category.origin !== AI_LAYER && !e.above.includes(category.origin ?? '') && <div><Button kind="quiet" onClick={() => void e.edit((c, layer) => disableCategory(c, layer, category.name, e.order), `已删除 ${name}`)}>删除整个分类</Button></div>}
        </div>
      )}
    </div>
  )
}
