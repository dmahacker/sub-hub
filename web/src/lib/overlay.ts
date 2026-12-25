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

/** Drops this layer's target and disabling. A category added here stays. */
export function restoreCategory(c: Config, layer: string, name: string): Config {
  return edit(c, layer, (o) => ({ ...o, categories: categories(o).filter((x) => x.name !== name || x.op === 'add') }))
}

const refersTo = (s: SectionOp, ids: string[]) =>
  !ids.includes(s.id) && (ids.includes(s.before ?? '') || ids.includes(s.after ?? ''))

export function disableCategory(c: Config, layer: string, name: string): Config {
  return edit(c, layer, (o) => {
    const own = categories(o).some((x) => x.op === 'add' && x.name === name)
    const ids = sections(o).filter((s) => s.op === 'add' && s.category === name).map((s) => s.id)
    if (own && !sections(o).some((s) => refersTo(s, ids))) {
      return {
        categories: categories(o).filter((x) => x.name !== name),
        sections: sections(o).filter((s) => !ids.includes(s.id)),
        rules: rules(o).filter((r) => !ids.includes(r.section)),
      }
    }
    return { ...o, categories: [...categories(o).filter((x) => x.name !== name || x.op === 'add'), { op: 'disable', name }] }
  })
}

export function addSection(c: Config, layer: string, s: Omit<SectionOp, 'op'>): Config {
  return edit(c, layer, (o) => ({ ...o, sections: [...sections(o), { op: 'add', ...s }] }))
}

export function disableSection(c: Config, layer: string, id: string): Config {
  return edit(c, layer, (o) => {
    const own = sections(o).some((s) => s.op === 'add' && s.id === id)
    // Others may be positioned by it, so it has to exist until they are placed.
    const needed = sections(o).some((s) => refersTo(s, [id]))
    const rest = sections(o).filter((s) => s.id !== id || (needed && s.op !== 'disable'))
    return {
      ...o,
      sections: own && !needed ? rest : [...rest, { op: 'disable', id }],
      rules: rules(o).filter((r) => r.section !== id),
    }
  })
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

/** Drops this layer's changes to a section. A section added here stays. */
export function restoreSection(c: Config, layer: string, id: string): Config {
  return edit(c, layer, (o) => ({
    ...o,
    sections: sections(o).filter((s) => s.id !== id || s.op === 'add'),
    rules: rules(o).filter((r) => r.section !== id),
  }))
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

export function removeRule(c: Config, layer: string, section: string, rule: string): Config {
  const key = ruleKey(rule)
  const current = c.layers.find((l) => l.id === layer)?.overlay ?? {}
  const own = ownList(current, section)
  if (own) {
    const rest = (own.rules ?? []).filter((r) => ruleKey(r) !== key)
    return rest.length ? edit(c, layer, (o) => setOwnList(o, section, rest)) : disableSection(c, layer, section)
  }
  return edit(c, layer, (o) => {
    const same = (r: RuleOp) => r.section === section && ruleKey(r.rule) === key
    const rest = rules(o).filter((r) => !same(r))
    if (rules(o).some((r) => same(r) && r.op === 'add')) return { ...o, rules: rest }
    return { ...o, rules: [...rest, { op: 'remove', section, rule: key }] }
  })
}

/** Removes the change behind a non-blocking problem. `exists` tells whether the
 * object is still part of the result; if not, every change to it is obsolete. */
export function dropStale(c: Config, p: Problem, exists: boolean): Config {
  if (!p.layer) return c
  const quoted = (rule: string) => p.message.includes(`“${rule}”`)
  return edit(c, p.layer, (o) => {
    if (!exists) {
      return {
        categories: categories(o).filter((x) => x.name !== p.object),
        sections: sections(o).filter((s) => s.id !== p.object),
        rules: rules(o).filter((r) => r.section !== p.object),
      }
    }
    if (rules(o).some((r) => r.section === p.object && quoted(r.rule))) {
      return { ...o, rules: rules(o).filter((r) => r.section !== p.object || !quoted(r.rule)) }
    }
    const own = sections(o).find((s) => s.op === 'add' && s.id === p.object)
    if (own?.rules?.some(quoted)) return setOwnList(o, p.object, own.rules.filter((r) => !quoted(r)))
    return {
      ...o,
      categories: categories(o).filter((x) => x.name !== p.object || x.op !== 'disable'),
      sections: sections(o)
        .filter((s) => s.id !== p.object || s.op === 'add')
        .map((s) => (s.id === p.object ? { ...s, before: undefined, after: undefined } : s)),
    }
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
