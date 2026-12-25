// What one layer changes, arranged for reading: by category, then by section.
import { plain, sectionName } from './format'
import type { Overlay, SectionOp, Target, View } from './types'

export interface SectionChange {
  id: string
  url?: string
  own: boolean // added by this layer
  moved: boolean
  disabled: boolean
  rules: string[]
  removed: string[]
}
/** The name is empty for changes to sections that no longer exist. */
export interface CategoryChange { name: string; added: boolean; disabled: boolean; target?: Target; sections: SectionChange[] }

/** `below` is the result of the layers under this one. */
export function layerChanges(o: Overlay, below: View, q = ''): CategoryChange[] {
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
