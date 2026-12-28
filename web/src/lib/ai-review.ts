import type { Preview, Review } from './ai'

export interface PreviewState {
  request?: Omit<Review, 'preview'>
  review?: Review
  error?: string
}

// Each attempt owns a new object, even if the user returns to the same selection.
export function finishPreview(state: PreviewState, request: NonNullable<PreviewState['request']>, result: { preview: Preview } | { error: string }): PreviewState {
  if (state.request !== request) return state
  return 'error' in result ? result : { review: { ...request, preview: result.preview } }
}

function groups<T>(rows: T[], key: (row: T) => string) {
  const buckets = new Map<string, T[]>()
  for (const row of rows) {
    const id = key(row)
    const bucket = buckets.get(id)
    if (bucket) bucket.push(row)
    else buckets.set(id, [row])
  }
  return [...buckets.values()]
}

type Route = NonNullable<Preview['routes']>[number]

export function routeImpact(row: Route, dynamic: boolean) {
  if (row.shadowed) return '已遮挡'
  if (row.uncertain) return '不确定'
  if (row.before === row.after) return '不变'
  return row.bytes > 0 || dynamic ? '预计改道' : '仅静态模拟'
}

export function reviewImpact(preview: Preview, dynamic: boolean) {
  const routes = preview.routes ?? []
  // Legacy route bytes measure attributed reroutes, not all observed hosts.
  const attributed = new Set<string>()
  const devices = new Map<string, Route[]>()
  for (const id of preview.devices ?? []) devices.set(id, [])
  for (const row of routes) {
    if (row.domain && row.bytes > 0 && !row.uncertain && !row.shadowed && row.before !== row.after) attributed.add(row.domain)
    if (!devices.has(row.device)) devices.set(row.device, [])
    devices.get(row.device)!.push(row)
  }
  const impacts = [...devices].map(([device, rows]) => ({
    device, paths: groups(rows, (r) => JSON.stringify([r.before, r.after, routeImpact(r, dynamic), !!r.uncertain])),
  }))
  const conflicts = groups(preview.conflicts ?? [], (c) => JSON.stringify([c.kind, c.device, c.rule, c.line]))
  const details = new Set(preview.conflicts?.map((c) => c.detail))
  const observations: string[] = []
  const warnings: string[] = []
  for (const text of preview.warnings ?? []) {
    if (details.has(text)) continue
    // Legacy previews put individual traffic records in warnings alongside risks.
    if (text.startsWith('实际观测 ') && text.endsWith(' 字节')) observations.push(text)
    else warnings.push(text)
  }
  return { impacts, attributedDomains: attributed.size, conflicts, observations, warnings }
}
