import { DndContext, DragOverlay, MouseSensor, pointerWithin, TouchSensor, useDraggable, useDroppable, useSensor, useSensors, type DragEndEvent } from '@dnd-kit/core'
import { GripVertical, Plus, X } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useSearchParams } from 'react-router'
import { changeDraft, useSources } from '../lib/data'
import { layerName, plain, targetLabel } from '../lib/format'
import { disableCategory, restoreCategory, setTargets } from '../lib/overlay'
import type { Category, Source, Target, View } from '../lib/types'
import { Badge, Button, IconButton, Select } from '../ui'
import { RouteHead, routeOf, routes, type Route } from './overview'
import { AddDialog, decode, encode, SectionItem, targetOptions, type Editing } from './sections'

/** Who may move a category: not in read-only views, nor when a layer above decides. */
const locked = (x: Category, e: Editing) => e.readOnly || e.above.includes(x.targetFrom ?? '')

/** One zone per line. Dragging a category to another zone sends it there. */
export function Board({ v, e, hit }: { v: View; e: Editing; hit?: string }) {
  const sources = useSources()
  const [params] = useSearchParams()
  const show = params.get('show') // a category to open, from the overview
  const [open, setOpen] = useState(show && v.categories.some((x) => x.name === show) ? show : '')
  const [dragged, setDragged] = useState('')
  const [adding, setAdding] = useState(false)
  useEffect(() => {
    if (show) document.getElementById('category')?.scrollIntoView({ block: 'center' })
  }, [])
  const sensors = useSensors(
    useSensor(MouseSensor, { activationConstraint: { distance: 5 } }),
    useSensor(TouchSensor, { activationConstraint: { delay: 220, tolerance: 6 } }), // a short touch still scrolls
  )

  const zones = routes(v, e.c, true)
  const lost = v.categories.filter((x) => !zones.some((z) => z.stations.includes(x)))
  const retarget = (name: string, t: Target) => e.edit((c, layer) => setTargets(c, layer, [name], t), `${plain(name)} 改走 ${targetLabel(t, e.c).text}`, (old) => ({
    ...old, categories: old.categories.map((x) => (x.name === name ? { ...x, target: t, targetFrom: e.layer } : x)),
  }))
  const drop = ({ active, over }: DragEndEvent) => {
    setDragged('')
    const category = v.categories.find((x) => x.name === active.id)
    const zone = zones.find((z) => z.key === over?.id)
    if (!category || !zone || routeOf(category.target, e.c) === zone.key) return
    void retarget(category.name, zone.line ? { kind: 'line', line: zone.line.id } : { kind: zone.key as 'direct' | 'reject' })
  }
  const chip = (x: Category) => (
    <Chip key={x.name} x={x} v={v} fixed={locked(x, e)} open={open === x.name} hit={hit === x.name} onOpen={() => setOpen(open === x.name ? '' : x.name)} />
  )
  const detail = (list: Category[]) => {
    const x = list.find((y) => y.name === open)
    return x && <Detail key={x.name} x={x} v={v} e={e} onTarget={(t) => void retarget(x.name, t)} onClose={() => setOpen('')} />
  }
  const moving = v.categories.find((x) => x.name === dragged)
  return (
    <>
      {!e.readOnly && <p className="hint board-hint">拖到另一条线路，就改走那里。点一下可以查看和修改里面的规则。</p>}
      <DndContext sensors={sensors} collisionDetection={pointerWithin} onDragStart={({ active }) => setDragged(String(active.id))} onDragCancel={() => setDragged('')} onDragEnd={drop}
        accessibility={{ announcements: announcements(zones) }}>
        <div className={`board ${dragged ? 'moving' : ''}`}>
          {lost.length > 0 && (
            <section className="zone" data-color="reject" aria-label="线路不存在">
              <div className="route-head"><Badge name="？" color="reject" /><strong>线路不存在</strong><span className="warn-text small">拖到别的线路</span></div>
              <div className="chips">{lost.map(chip)}</div>
              {detail(lost)}
            </section>
          )}
          {zones.map((z) => <Zone key={z.key} z={z} sources={sources.data ?? []} from={!!moving && z.stations.includes(moving)} chips={z.stations.map(chip)} detail={detail(z.stations)} />)}
        </div>
        <DragOverlay dropAnimation={null}>{moving && <span className="chip lifted"><GripVertical size={14} aria-hidden /><ChipText x={moving} v={v} /></span>}</DragOverlay>
      </DndContext>
      {!e.readOnly && <p style={{ marginTop: 14 }}><Button onClick={() => setAdding(true)}><Plus size={16} aria-hidden />新增规则</Button></p>}
      {adding && <AddDialog v={v} e={e} onClose={() => setAdding(false)} />}
    </>
  )
}

function announcements(zones: Route[]) {
  const zone = (id: unknown) => zones.find((z) => z.key === id)?.name
  type Move = { active: { id: unknown }; over: { id: unknown } | null }
  return {
    onDragStart: ({ active }: Pick<Move, 'active'>) => `已拿起 ${plain(String(active.id))}`,
    onDragOver: ({ over }: Move) => (over ? `在 ${zone(over.id)} 上` : undefined),
    onDragEnd: ({ active, over }: Move) => (over ? `${plain(String(active.id))} 放到 ${zone(over.id)}` : '已放回原处'),
    onDragCancel: () => '已放回原处',
  }
}

function Zone({ z, sources, from, chips, detail }: { z: Route; sources: Source[]; from: boolean; chips: React.ReactNode[]; detail: React.ReactNode }) {
  const { setNodeRef, isOver } = useDroppable({ id: z.key })
  return (
    <section ref={setNodeRef} className={`zone ${isOver && !from ? 'over' : ''}`} data-color={z.color} data-zone={z.key} aria-label={z.name}>
      <RouteHead r={z} sources={sources} />
      <div className="chips">{chips.length ? chips : <span className="muted small">还没有流量走这里</span>}</div>
      {detail}
    </section>
  )
}

function ChipText({ x, v }: { x: Category; v: View }) {
  const count = v.sections.reduce((n, s) => n + (s.category === x.name ? s.count : 0), 0)
  return x.name === v.final
    ? <><strong>其他所有</strong><span className="muted small">{plain(x.name)}</span></>
    : <><strong>{plain(x.name)}</strong><span className="muted small">{count}</span></>
}

function Chip({ x, v, fixed, open, hit, onOpen }: { x: Category; v: View; fixed: boolean; open: boolean; hit: boolean; onOpen: () => void }) {
  const { setNodeRef, listeners, isDragging } = useDraggable({ id: x.name, disabled: fixed })
  return (
    <button ref={setNodeRef} type="button" className={`chip ${fixed ? 'fixed' : ''} ${isDragging ? 'gone' : ''} ${hit ? 'hit' : ''}`} aria-expanded={open} onClick={onOpen} {...listeners}>
      {!fixed && <GripVertical size={14} aria-hidden />}
      <ChipText x={x} v={v} />
      {x.isNew && <span className="tag accent">新增</span>}
    </button>
  )
}

function Detail({ x, v, e, onTarget, onClose }: { x: Category; v: View; e: Editing; onTarget: (t: Target) => void; onClose: () => void }) {
  const name = plain(x.name)
  const fixed = locked(x, e)
  const last = x.name === v.final
  const options = targetOptions(e.c)
  const value = encode(x.target)
  const from = layerName(x.targetFrom, e.c.layers)
  return (
    <div id="category" className="category" role="region" aria-label={`${name} 的规则`}>
      <div className="inline">
        <h3>{last ? '其他所有' : name}</h3>
        <Select label={`${name} 走哪里`} value={options.some((o) => o.value === value) ? value : ''} placeholder="线路不存在" options={options} disabled={fixed} onChange={(t) => onTarget(decode(t))} />
        <span className="muted small">{fixed && !e.readOnly ? `由“${from}”决定，它在当前写入的层上面` : `去向来自${x.targetFrom ? `“${from}”` : '基础规则'}`}</span>
        {!e.readOnly && x.targetFrom === e.layer && x.origin !== e.layer && <Button kind="quiet" onClick={() => void e.edit((c, layer) => restoreCategory(c, layer, x.name), `已还原 ${name} 的去向`)}>还原去向</Button>}
        {x.isNew && <Button kind="quiet" onClick={() => void changeDraft((c) => ({ ...c, knownCategories: [...(c.knownCategories ?? []), x.name] }))}>不再标为新增</Button>}
        <span className="grow" />
        <IconButton label={`收起 ${name}`} onClick={onClose}><X size={16} /></IconButton>
      </div>
      {last && <p className="muted small">前面的规则都没匹配到的流量走这里。</p>}
      {v.sections.filter((s) => s.category === x.name).map((s) => <SectionItem key={s.id} s={s} e={e} />)}
      {!last && !e.readOnly && !e.above.includes(x.origin ?? '') && (
        <div><Button kind="quiet" onClick={() => void e.edit((c, layer) => disableCategory(c, layer, x.name, e.order), x.origin === e.layer ? `已删除 ${name}` : `已停用 ${name}`)}>{x.origin === e.layer ? '删除' : '停用'}整个分类</Button></div>
      )}
    </div>
  )
}
