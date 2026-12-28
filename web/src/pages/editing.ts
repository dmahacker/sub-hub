import { changeDraft, queries, refresh, useDraft, useView } from '../lib/data'
import { addLayer, AI_LAYER, editableLayer } from '../lib/layers'
import type { Category, Config, Target, View } from '../lib/types'
import type { Editing } from './sections'

/** Edits go to the topmost layer kept on the page, which the first one creates. */
export function makeEditing(c: Config, v: View, layers?: string[], target = ''): Editing {
  const pages = c.layers.filter(editableLayer)
  const layer = pages.some((l) => l.id === target) ? target : (pages.at(-1)?.id ?? '')
  const above = layer ? c.layers.slice(c.layers.findIndex((l) => l.id === layer) + 1).map((l) => l.id) : []
  return {
    c, layers, layer, readOnly: target === AI_LAYER, above, order: v.sections.filter((s) => s.origin !== AI_LAYER && !above.includes(s.origin)).map((s) => s.id),
    edit: async (change, message, show) => {
      if (target === AI_LAYER) return false
      if (show) queries.setQueryData<View>(['view', layers ?? 'all'], (old) => old && show(old))
      const ok = await changeDraft((x) => {
        if (x.layers.some((l) => l.id === layer)) return change(x, layer)
        const made = addLayer(x, { name: '我的规则', overlay: {} })
        return change(made.config, made.id)
      }, message)
      if (!ok) refresh('view')
      return ok
    },
  }
}

/** The final result with all layers, and how to edit it. */
export function useTraffic() {
  const draft = useDraft()
  const view = useView()
  const c = draft.data?.config
  return { c, v: view.data, e: c && view.data ? makeEditing(c, view.data) : undefined, error: draft.error ?? view.error, retry: () => void view.refetch() }
}

/** The layers that say something about a category. */
export function changedIn(x: Category, v: View): string[] {
  const sections = v.sections.filter((s) => s.category === x.name)
  return [...new Set([x.origin, ...(x.changedBy ?? []), ...sections.flatMap((s) => [s.origin, ...s.changedBy])])].filter((id): id is string => !!id)
}

export const followers = (v: View) => v.categories.filter((x) => x.target.kind === 'default').map((x) => x.name)

export const encode = (t: Target) => (t.kind === 'line' ? `line:${t.line}` : t.kind)
export const decode = (v: string): Target => (v.startsWith('line:') ? { kind: 'line', line: v.slice(5) } : { kind: v as Target['kind'] })

/** Everywhere traffic can go. */
export const destinations = (c: Config) => [
  ...c.lines.map((l) => ({ value: `line:${l.id}`, label: l.name, color: l.color })),
  { value: 'direct', label: '直连', color: 'direct' }, { value: 'reject', label: '拦截', color: 'reject' },
]
