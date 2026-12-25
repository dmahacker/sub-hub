// Pure edits of the draft. Every function changes one layer and returns a new
// configuration, so undoing means putting the previous one back.
import type { Config, Overlay, Problem, RuleOp, SectionOp, Target } from './types'

export interface Place { before?: string; after?: string }

const categories = (o: Overlay) => o.categories ?? []
const sections = (o: Overlay) => o.sections ?? []
const rules = (o: Overlay) => o.rules ?? []

function edit(c: Config, layer: string, change: (o: Overlay) => Overlay): Config {
  return { ...c, layers: c.layers.map((l) => (l.id === layer ? { ...l, overlay: change(l.overlay) } : l)) }
}

/** Identifies a rule the way the server does: by type and value. */
export function ruleKey(rule: string): string {
  const at = rule.indexOf(',')
  const type = rule.slice(0, at).trim().toUpperCase()
  let value = rule.slice(at + 1).trim()
  if (type !== 'DOMAIN-REGEX') {
    value = value.split(',')[0].trim()
    if (type.startsWith('DOMAIN')) value = value.toLowerCase()
  }
  return `${type},${value}`
}

export function setTargets(c: Config, layer: string, names: string[], target: Target): Config {
  return edit(c, layer, (o) => {
    let list = categories(o)
    for (const name of names) {
      const known = list.some((x) => x.name === name && x.op !== 'disable')
      list = known
        ? list.map((x) => (x.name === name && x.op !== 'disable' ? { ...x, target } : x))
        : [...list, { op: 'set', name, target }]
    }
    return { ...o, categories: list }
  })
}

export function addCategory(c: Config, layer: string, name: string, target: Target): Config {
  return edit(c, layer, (o) => ({ ...o, categories: [...categories(o), { op: 'add', name, target }] }))
}

/** Drops the target this layer chose. A category added here stays. */
export function restoreCategory(c: Config, layer: string, name: string): Config {
  return edit(c, layer, (o) => ({ ...o, categories: categories(o).filter((x) => x.name !== name || x.op !== 'set') }))
}

export function enableCategory(c: Config, layer: string, name: string): Config {
  return edit(c, layer, (o) => ({ ...o, categories: categories(o).filter((x) => x.name !== name || x.op !== 'disable') }))
}

const refersTo = (s: SectionOp, ids: string[]) =>
  !ids.includes(s.id) && (ids.includes(s.before ?? '') || ids.includes(s.after ?? ''))

/** Rewrites the positions of this layer so that the sections in `order` end up
 * in that order without relying on the sections in `without`. Sections this
 * layer never moved are already in the right order among themselves; the others
 * are placed one by one, each after the one that precedes it. */
function arrange(o: Overlay, order: string[], without: string[]): Overlay {
  const list = sections(o)
  const kept = order.filter((id) => !without.includes(id))
  const placed = new Set(list.filter((s) => s.op !== 'disable' && kept.includes(s.id)).map((s) => s.id))
  const anchor = kept.find((id) => !placed.has(id))
  const result: SectionOp[] = []
  kept.forEach((id, i) => {
    if (!placed.has(id)) return
    const place: Place = i > 0 ? { after: kept[i - 1] } : anchor ? { before: anchor } : {}
    const add = list.find((s) => s.op === 'add' && s.id === id)
    if (add) result.push({ ...add, before: undefined, after: undefined, ...place })
    else if (place.before || place.after) result.push({ op: 'move', id, ...place })
  })
  // What is not visible now, such as disabled sections, moves only itself.
  const exists = (id: string) => !without.includes(id) || !id.startsWith('own:') || list.some((s) => s.op === 'add' && s.id === id)
  const rest = list.filter((s) => s.op === 'disable' || !placed.has(s.id)).map((s) => {
    const ref = s.before ?? s.after
    if (!ref || exists(ref)) return s
    const at = order.indexOf(ref)
    const next = order.slice(at + 1).find((id) => !without.includes(id))
    const previous = order.slice(0, Math.max(at, 0)).findLast((id) => !without.includes(id))
    return { ...s, before: next, after: next ? undefined : previous }
  })
  return { ...o, sections: [...result, ...rest.filter((s) => s.op !== 'move' || s.before || s.after)] }
}

/** Deletes sections this layer added, with everything about them. */
function deleteOwn(o: Overlay, ids: string[], order: string[]): Overlay {
  const next: Overlay = {
    ...o,
    sections: sections(o).filter((s) => !ids.includes(s.id)),
    rules: rules(o).filter((r) => !ids.includes(r.section)),
  }
  return sections(next).some((s) => refersTo(s, ids)) ? arrange(next, order, ids) : next
}

const isOwnCategory = (o: Overlay, name: string) => categories(o).some((x) => x.op === 'add' && x.name === name)
const ownSections = (o: Overlay, category: string) => sections(o).filter((s) => s.op === 'add' && s.category === category)

/** Deletes a category added here. Others are only hidden: all changes to them
 * are kept and return with enableCategory. `order` lists the visible sections. */
export function disableCategory(c: Config, layer: string, name: string, order: string[] = []): Config {
  return edit(c, layer, (o) => {
    if (!isOwnCategory(o, name)) return { ...o, categories: [...categories(o), { op: 'disable', name }] }
    const next = deleteOwn(o, ownSections(o, name).map((s) => s.id), order)
    return { ...next, categories: categories(o).filter((x) => x.name !== name), rules: rules(next) }
  })
}

export function addSection(c: Config, layer: string, s: Omit<SectionOp, 'op'>): Config {
  return edit(c, layer, (o) => ({ ...o, sections: [...sections(o), { op: 'add', ...s }] }))
}

/** Like disableCategory, for a section. */
export function disableSection(c: Config, layer: string, id: string, order: string[] = []): Config {
  return edit(c, layer, (o) => {
    const own = sections(o).find((s) => s.op === 'add' && s.id === id)
    if (!own) return { ...o, sections: [...sections(o), { op: 'disable', id }] }
    const next = deleteOwn(o, [id], order)
    const category = own.category ?? ''
    if (!isOwnCategory(o, category) || ownSections(next, category).length) return next
    return { ...next, categories: categories(o).filter((x) => x.name !== category) } // it would be empty
  })
}

export function enableSection(c: Config, layer: string, id: string): Config {
  return edit(c, layer, (o) => ({ ...o, sections: sections(o).filter((s) => s.id !== id || s.op !== 'disable') }))
}

/** Moves consecutive sections together, keeping their order. */
export function moveSections(c: Config, layer: string, ids: string[], place: Place): Config {
  return edit(c, layer, (o) => {
    let list = sections(o)
    if (!list.some((s) => refersTo(s, ids))) list = list.filter((s) => s.op !== 'move' || !ids.includes(s.id))
    const moves = ids.map((id, i): SectionOp => ({ op: 'move', id, ...(i === 0 ? place : { after: ids[i - 1] }) }))
    return { ...o, sections: [...list, ...moves] }
  })
}

export const moveSection = (c: Config, layer: string, id: string, place: Place) => moveSections(c, layer, [id], place)

/** Drops this layer's changes to a section, or only its position, without
 * disturbing the order of the others. A section added here stays. */
export function restoreSection(c: Config, layer: string, id: string, order: string[] = [], onlyPlace = false): Config {
  return edit(c, layer, (o) => {
    const next = { ...o, sections: sections(o).filter((s) => s.id !== id || s.op !== 'move'), rules: rules(o).filter((r) => onlyPlace || r.section !== id) }
    const moved = next.sections.length < sections(o).length
    return moved && next.sections.some((s) => refersTo(s, [id])) ? arrange(next, order, [id]) : next
  })
}

const ownList = (o: Overlay, id: string) => sections(o).find((s) => s.op === 'add' && s.id === id && !s.url)

function setOwnList(o: Overlay, id: string, list: string[]): Overlay {
  return { ...o, sections: sections(o).map((s) => (s.op === 'add' && s.id === id ? { ...s, rules: list } : s)) }
}

export function addRule(c: Config, layer: string, section: string, rule: string, position: 'start' | 'end'): Config {
  const key = ruleKey(rule)
  return edit(c, layer, (o) => {
    const own = ownList(o, section)
    if (own) {
      const rest = (own.rules ?? []).filter((r) => ruleKey(r) !== key)
      return setOwnList(o, section, position === 'start' ? [rule, ...rest] : [...rest, rule])
    }
    const same = (r: RuleOp) => r.section === section && ruleKey(r.rule) === key
    const rest = rules(o).filter((r) => !same(r))
    if (rules(o).some((r) => same(r) && r.op === 'remove')) return { ...o, rules: rest }
    return { ...o, rules: [...rest, { op: 'add', section, position, rule }] }
  })
}

export function removeRule(c: Config, layer: string, section: string, rule: string, order: string[] = []): Config {
  const key = ruleKey(rule)
  const current = c.layers.find((l) => l.id === layer)?.overlay ?? {}
  const own = ownList(current, section)
  if (own?.rules?.some((r) => ruleKey(r) === key)) {
    const rest = (own.rules ?? []).filter((r) => ruleKey(r) !== key)
    if (rest.length) return edit(c, layer, (o) => setOwnList(o, section, rest))
    const added = (r: RuleOp) => r.op === 'add' && r.section === section
    const more = rules(current).filter(added).map((r) => r.rule)
    if (!more.length) return disableSection(c, layer, section, order)
    return edit(c, layer, (o) => ({ ...setOwnList(o, section, more), rules: rules(o).filter((r) => !added(r)) }))
  }
  return edit(c, layer, (o) => {
    const same = (r: RuleOp) => r.section === section && ruleKey(r.rule) === key
    const rest = rules(o).filter((r) => !same(r))
    const below = rules(o).some((r) => same(r) && r.op === 'remove') // it was replaced, so it exists there too
    if (!below && rules(o).some((r) => same(r) && r.op === 'add')) return { ...o, rules: rest }
    return { ...o, rules: [...rest, { op: 'remove', section, rule: key }] }
  })
}

/** Edits a rule. Those from below are removed and added again at the start. */
export function replaceRule(c: Config, layer: string, section: string, old: string, rule: string): Config {
  const from = ruleKey(old)
  const to = ruleKey(rule)
  return edit(c, layer, (o) => {
    const list = ownList(o, section)?.rules ?? []
    if (list.some((r) => ruleKey(r) === from)) {
      return setOwnList(o, section, list.flatMap((r) => (ruleKey(r) === from ? [rule] : ruleKey(r) === to ? [] : [r])))
    }
    const is = (r: RuleOp, op: RuleOp['op'], key: string) => r.op === op && r.section === section && ruleKey(r.rule) === key
    const added = rules(o).some((r) => is(r, 'add', from))
    if (from !== to && rules(o).some((r) => is(r, 'remove', to))) { // back to what the layers below have
      const rest = rules(o).filter((r) => !is(r, 'add', from) && !is(r, 'remove', to))
      return { ...o, rules: added ? rest : [...rest, { op: 'remove', section, rule: from }] }
    }
    if (added) {
      const rest = from === to ? rules(o) : rules(o).filter((r) => !is(r, 'add', to))
      return { ...o, rules: rest.map((r) => (is(r, 'add', from) ? { ...r, rule } : r)) }
    }
    return { ...o, rules: [...rules(o), { op: 'remove', section, rule: from }, { op: 'add', section, position: 'start', rule }] }
  })
}

/** Resolves a problem that the server traced back to one change of a layer. */
export function dropStale(c: Config, layer: string, p: Problem): Config {
  const change = p.change
  if (!change) return c
  return edit(c, layer, (o) => {
    const at = change.index
    if (change.list === 'categories') return categories(o)[at]?.name === p.object ? { ...o, categories: categories(o).toSpliced(at, 1) } : o
    if (change.list === 'rules') return rules(o)[at]?.section === p.object ? { ...o, rules: rules(o).toSpliced(at, 1) } : o
    const s = sections(o)[at]
    if (s?.id !== p.object) return o
    if (change.fix === 'place') return { ...o, sections: sections(o).with(at, { ...s, before: undefined, after: undefined }) }
    const left = change.fix === 'rule' ? s.rules?.filter((r) => r !== change.rule) : undefined
    return { ...o, sections: left?.length || (left && s.url) ? sections(o).with(at, { ...s, rules: left }) : sections(o).toSpliced(at, 1) }
  })
}

function listChanges(a: unknown[] | null | undefined, b: unknown[] | null | undefined): number {
  const old = (a ?? []).map((x) => JSON.stringify(x))
  const now = (b ?? []).map((x) => JSON.stringify(x))
  const diff = Math.max(old.filter((x) => !now.includes(x)).length, now.filter((x) => !old.includes(x)).length)
  return diff || (old.join() === now.join() ? 0 : 1)
}

export function changeCount(a: Config, b: Config): number {
  const differs = (x: unknown, y: unknown) => (JSON.stringify(x) === JSON.stringify(y) ? 0 : 1)
  let n = differs(a.base, b.base) + differs(a.defaultLine, b.defaultLine) + differs(a.test, b.test)
  n += listChanges(a.lines, b.lines) + listChanges(a.devices, b.devices)
  n += listChanges(a.layers.map((l) => [l.id, l.name, l.feed]), b.layers.map((l) => [l.id, l.name, l.feed]))
  for (const l of b.layers) {
    const old = a.layers.find((x) => x.id === l.id)?.overlay ?? {}
    n += listChanges(old.categories, l.overlay.categories)
    n += listChanges(old.sections, l.overlay.sections)
    n += listChanges(old.rules, l.overlay.rules)
  }
  return n
}
