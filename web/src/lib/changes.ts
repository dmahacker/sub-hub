// What one layer changes, arranged for reading: by category, then by section.
import { plain, routeId, sectionName } from './format'
import type { CategoryOp, Overlay, SectionOp, Target, View } from './types'

export interface SectionChange {
  id: string
  url?: string
  own: boolean // added by this layer
  moved: boolean
  disabled: boolean
  rules: string[]
  removed: string[]
}
/** `target` is only there if it differs from what the layers below say. The name is empty for changes to sections that no longer exist. */
export interface CategoryChange { name: string; added: boolean; disabled: boolean; target?: Target; sections: SectionChange[] }

/** Whether the operation has any effect. Choosing the line that a category has
 * anyway is no change to the reader. */
function matters(x: CategoryOp, below: View, defaultLine: string): boolean {
  if (x.op !== 'set') return true
  const before = below.categories.find((y) => y.name === x.name)
  return !before || routeId(before.target, defaultLine) !== routeId(x.target ?? { kind: 'default' }, defaultLine)
}

/** `below` is the result of the layers under this one. */
export function layerChanges(o: Overlay, below: View, defaultLine: string, q = ''): CategoryChange[] {
  const own = new Map((o.sections ?? []).filter((s) => s.op === 'add').map((s): [string, SectionOp] => [s.id, s]))
  const groups = new Map<string, CategoryChange>()
  const group = (name: string) => {
    if (!groups.has(name)) groups.set(name, { name, added: false, disabled: false, sections: [] })
    return groups.get(name)!
  }
  const section = (id: string) => {
    const base = below.sections.find((s) => s.id === id)
    const g = group(own.get(id)?.category ?? base?.category ?? '')
    let s = g.sections.find((x) => x.id === id)
    if (!s) g.sections.push(s = { id, url: own.get(id)?.url ?? base?.url, own: own.has(id), moved: false, disabled: false, rules: [], removed: [] })
    return s
  }
  for (const x of o.categories ?? []) {
    if (!matters(x, below, defaultLine)) continue
    const g = group(x.name)
    if (x.op === 'add') g.added = true
    if (x.op === 'disable') g.disabled = true
    else g.target = x.target
  }
  for (const x of o.sections ?? []) {
    const s = section(x.id)
    if (x.op === 'add') s.rules.push(...(x.rules ?? []))
    if (x.op === 'move') s.moved = true
    if (x.op === 'disable') s.disabled = true
  }
  for (const x of o.rules ?? []) {
    const s = section(x.section)
    if (x.op === 'remove') s.removed.push(x.rule)
    else if (x.position === 'start') s.rules.unshift(x.rule)
    else s.rules.push(x.rule)
  }

  const place = (g: CategoryChange) => {
    if (g.added) return -1
    const at = below.categories.findIndex((x) => x.name === g.name)
    return at < 0 || !g.name ? below.categories.length : at
  }
  const all = [...groups.values()].sort((a, b) => place(a) - place(b))
  const text = q.trim().toLowerCase()
  if (!text) return all
  const has = (s: string) => s.toLowerCase().includes(text)
  return all.flatMap((g) => {
    if (has(plain(g.name))) return [g]
    const sections = g.sections.flatMap((s) => {
      if (has(sectionName(s.id, s.url))) return [s]
      const found = { ...s, rules: s.rules.filter(has), removed: s.removed.filter(has) }
      return found.rules.length || found.removed.length ? [found] : []
    })
    return sections.length ? [{ ...g, sections }] : []
  })
}

interface RuleChange { section: string; rule: string }

/** The changes to one category without the files they are in. Lists written on
 * the page come first, the latest at the top, so that a new site is in sight. */
export function flatten(g: CategoryChange) {
  const written = (s: SectionChange) => s.own && !s.url
  const sections = [...g.sections.filter(written).reverse(), ...g.sections.filter((s) => !written(s))]
  const pick = (key: 'rules' | 'removed') => sections.flatMap((s) => s[key].map((rule): RuleChange => ({ section: s.id, rule })))
  return {
    added: pick('rules'), removed: pick('removed'),
    files: g.sections.filter((s) => s.own && s.url),
    moved: g.sections.filter((s) => s.moved), off: g.sections.filter((s) => s.disabled),
  }
}

/** One line about a category, for the list. */
export function summary(g: CategoryChange): string {
  if (g.disabled) return '已删除'
  const { added, removed, files, moved, off } = flatten(g)
  return [
    g.added ? '新建的分类' : g.target && '换了线路',
    files.length > 0 && `加入 ${files.length} 个规则文件`, added.length > 0 && `加入 ${added.length} 项`,
    removed.length > 0 && `去掉 ${removed.length} 项`, off.length > 0 && `不用 ${off.length} 个规则文件`, moved.length > 0 && '调整过先后',
  ].filter(Boolean).join('，')
}

export function changeTotal(o: Overlay, below: View, defaultLine: string): number {
  const sections = (o.sections ?? []).reduce((n, s) => n + (s.op === 'add' ? (s.url ? 1 : 0) + (s.rules?.length ?? 0) : 1), 0)
  return (o.categories ?? []).filter((x) => matters(x, below, defaultLine)).length + sections + (o.rules?.length ?? 0)
}
