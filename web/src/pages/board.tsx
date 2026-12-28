import {
  DndContext, DragOverlay, KeyboardSensor, MouseSensor, pointerWithin, rectIntersection, TouchSensor, useDraggable, useDroppable, useSensor, useSensors,
  type CollisionDetection, type DragEndEvent, type KeyboardCoordinateGetter,
} from '@dnd-kit/core'
import { GripVertical } from 'lucide-react'
import { useState } from 'react'
import { useSources } from '../lib/data'
import { plain, targetLabel } from '../lib/format'
import { AI_LAYER } from '../lib/layers'
import { setFinal, setTargets } from '../lib/overlay'
import type { Category, Source, Target, View } from '../lib/types'
import { Badge } from '../ui'
import { CategorySheet } from './category'
import { changedIn, followers } from './editing'
import { RouteHead, routeOf, routes, type Route } from './overview'
import type { Editing } from './sections'

/** A pointer decides by itself; the keyboard moves the chip from zone to zone. */
const collision: CollisionDetection = (args) => (args.pointerCoordinates ? pointerWithin(args) : rectIntersection(args))

const nextZone: KeyboardCoordinateGetter = (event, { currentCoordinates, context }) => {
  const step = event.code === 'ArrowDown' ? 1 : event.code === 'ArrowUp' ? -1 : 0
  if (!step) return
  event.preventDefault()
  const y = currentCoordinates.y
  const tops = [...context.droppableRects.values()].map((r) => r.top + 12).sort((a, b) => a - b)
  const to = step > 0 ? tops.find((t) => t > y + 14) : tops.findLast((t) => t < y - 14)
  return to === undefined ? undefined : { x: currentCoordinates.x, y: to }
}

/** One zone per line. Dragging a category to another zone sends it there. */
export function Board({ v, e, hit, show }: { v: View; e: Editing; hit?: string; show: string }) {
  const sources = useSources()
  const [open, setOpen] = useState(show)
  const [dragged, setDragged] = useState('')
  const sensors = useSensors(
    useSensor(MouseSensor, { activationConstraint: { distance: 5 } }),
    useSensor(TouchSensor, { activationConstraint: { delay: 220, tolerance: 6 } }), // a short touch still scrolls
    useSensor(KeyboardSensor, { coordinateGetter: nextZone, keyboardCodes: { start: ['Space'], cancel: ['Escape'], end: ['Space', 'Enter'] } }),
  )

  const zones = routes(v, e.c, true)
  const visible = v.categories.filter((x) => x.origin !== AI_LAYER)
  const lost = visible.filter((x) => !zones.some((z) => z.stations.includes(x)))
  const drop = ({ active, over }: DragEndEvent) => {
    setDragged('')
    const x = visible.find((y) => y.name === active.id)
    const zone = zones.find((z) => z.key === over?.id)
    if (!x || !zone || routeOf(x.target, e.c) === zone.key) return
    const target: Target = zone.line ? { kind: 'line', line: zone.line.id } : { kind: zone.key as 'direct' | 'reject' }
    const last = x.name === v.final
    void e.edit(
      (c, layer) => (last ? setFinal(c, layer, x.name, target, followers(v)) : setTargets(c, layer, [x.name], target)),
      `${last ? '其他所有' : plain(x.name)} 改走 ${targetLabel(target, e.c).text}`,
      (old) => ({ ...old, categories: old.categories.map((y) => (y.name === x.name ? { ...y, target, targetFrom: e.layer, changedBy: [...(y.changedBy ?? []), e.layer] } : y)) }),
    )
  }
  const chip = (x: Category) => (
    <Chip key={x.name} x={x} last={x.name === v.final} changed={changedIn(x, v).length > 0} fixed={x.origin === AI_LAYER || e.above.includes(x.targetFrom ?? '')} open={open === x.name} hit={hit === x.name} onOpen={() => setOpen(open === x.name ? '' : x.name)} />
  )
  const moving = visible.find((x) => x.name === dragged)
  const opened = visible.find((x) => x.name === open)
  return (
    <>
      <DndContext sensors={sensors} collisionDetection={collision} onDragStart={({ active }) => setDragged(String(active.id))} onDragCancel={() => setDragged('')} onDragEnd={drop}
        accessibility={{ announcements: announcements(zones), screenReaderInstructions: { draggable: '按回车键查看里面的网站。按空格键拿起，用上下方向键换线路，再按空格键放下，按 Esc 取消。' } }}>
        <div className={`board ${dragged ? 'moving' : ''}`}>
          {lost.length > 0 && (
            <section className="zone" data-color="reject" aria-label="线路不存在">
              <div className="route-head"><Badge name="？" color="reject" /><strong>线路不存在</strong><span className="warn-text small">拖到别的线路</span></div>
              <div className="chips">{lost.map(chip)}</div>
            </section>
          )}
          {zones.map((z) => <Zone key={z.key} z={z} sources={sources.data ?? []} from={!!moving && z.stations.includes(moving)} chips={z.stations.map(chip)} />)}
        </div>
        <DragOverlay dropAnimation={null}>{moving && <span className="chip lifted"><GripVertical size={14} aria-hidden /><strong>{moving.name === v.final ? '其他所有' : plain(moving.name)}</strong></span>}</DragOverlay>
      </DndContext>
      {opened && <CategorySheet key={opened.name} x={opened} v={v} e={e} onClose={() => setOpen('')} />}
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

function Zone({ z, sources, from, chips }: { z: Route; sources: Source[]; from: boolean; chips: React.ReactNode[] }) {
  const { setNodeRef, isOver } = useDroppable({ id: z.key })
  return (
    <section ref={setNodeRef} className={`zone ${isOver && !from ? 'over' : ''}`} data-color={z.color} data-zone={z.key} aria-label={z.name}>
      <RouteHead r={z} sources={sources} />
      <div className="chips">{chips.length ? chips : <span className="muted small">暂无普通分类</span>}</div>
    </section>
  )
}

function Chip({ x, last, changed, fixed, open, hit, onOpen }: { x: Category; last: boolean; changed: boolean; fixed: boolean; open: boolean; hit: boolean; onOpen: () => void }) {
  const { setNodeRef, attributes, listeners, isDragging } = useDraggable({ id: x.name, disabled: fixed, attributes: { roleDescription: '可拖动的分类' } })
  return (
    <button ref={setNodeRef} type="button" {...attributes} {...listeners} aria-disabled={undefined} title={fixed ? '它走哪里由更上面一层规则决定，见“我的规则”' : undefined}
      className={`chip ${fixed ? 'fixed' : ''} ${isDragging ? 'gone' : ''} ${hit ? 'hit' : ''}`} aria-expanded={open} onClick={onOpen}>
      {!fixed && <GripVertical size={14} aria-hidden />}
      <strong>{last ? '其他所有' : plain(x.name)}</strong>
      {changed && <span className="mine" role="img" aria-label="有你的改动" title="有你的改动" />}
      {x.isNew && <span className="tag accent" title="规则库里新出现的分类">新</span>}
    </button>
  )
}
