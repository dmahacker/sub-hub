export interface Named { id: string; name: string }
export interface Scope { instances: string[]; devices: string[]; days: number; allTraffic: boolean }
export interface AISettings {
  enabled: boolean; mcpEnabled: boolean; baseUrl: string; hasKey: boolean; model: string; scope: Scope
  schedule: boolean; time: string; timezone: string
}
export interface Token extends Named { scope: Scope; write: boolean }
export interface Policy { version: number; global: string; lines: Record<string, string> }
export interface RunStep {
  index: number; kind: string; name?: string; status: string; at?: string; durationMs?: number
  input?: string; output?: string; error?: string
  promptTokens?: number; completionTokens?: number; totalTokens?: number
}
export interface Run {
  id: string; scope?: Scope; kind?: string; previous?: string; proposal?: string; prompt: string; answer: string; status: string; error: string; at: string; source: string
  steps?: RunStep[]; durationMs?: number
}
export interface Change {
  name?: string
  action: string; domain?: string; match?: 'suffix' | 'keyword' | 'regex'; pattern?: string; line?: string
  layer?: string; section?: string; category?: string; before?: string
}
export interface Proposal {
  id: string; title: string; reason: string; risk: string; source: string; status: string; at: string; base: number; manual: boolean
  changes: Change[]; version?: number; feedback?: string; policyVersion: number; scope: Scope; runId?: string; parentId?: string
}
export interface PublishedRule {
  section: string; rule: string; domain: string; match?: Change['match']; pattern?: string; line: string
  name?: string; previous?: string; source?: string; version?: number; at?: string; proposalId?: string
}
export interface Workspace {
  publishedRules?: PublishedRule[]
  settings: AISettings; tokens: Token[]; policy: Policy; suggestions: Policy[]; runs: Run[]; proposals: Proposal[]
  devices: (Named & { ai?: boolean })[]; lines: Named[]; instances: Named[]; layer: boolean; dirty: boolean; version: number; revision?: number
}
export interface Preview {
  stamp: string; manual: boolean; devices: string[] | null; diff: string[] | null; unknownBytes: number; truncated: boolean; coverage: string; warnings: string[] | null
  matchedDomains?: number
  routes: { instance?: string; device: string; domain: string; before: string; after: string; uncertain: boolean; shadowed?: boolean; bytes: number }[] | null
  conflicts?: { kind: string; device: string; rule: string; line: string; detail: string; uncertain?: boolean }[] | null
}
export interface Effect { summary: string; rows: { instance?: string; device: string; domain: string; line: string; before: number; after: number }[] | null }

// Go nil slices arrive as null, including nested scopes and change groups.
type Wire<T> = T extends unknown[] ? Wire<T[number]>[] | null : T extends object ? { [K in keyof T]: Wire<T[K]> } : T
const scope = (s?: Wire<Scope>): Scope => ({ instances: s?.instances ?? [], devices: s?.devices ?? [], days: s?.days || 7, allTraffic: !!s?.allTraffic })
const policy = (p: Policy): Policy => ({ ...p, lines: p.lines ?? {} })

export function editSettings(s: Wire<AISettings>) {
  return {
    enabled: s.enabled, mcpEnabled: s.mcpEnabled, baseUrl: s.baseUrl, hasKey: s.hasKey, apiKey: '', model: s.model, scope: scope(s.scope),
    schedule: s.schedule, time: s.time || '03:00', timezone: s.timezone || Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC',
  }
}

export function settingsBody(form: ReturnType<typeof editSettings>, saved: AISettings) {
  const apiKey = form.apiKey.trim() || undefined
  if (!apiKey && saved.hasKey && form.baseUrl.trim() !== saved.baseUrl) throw new Error('更换模型地址时请重新填写 API Key，避免把旧密钥发给其他服务。')
  return { ...form, baseUrl: form.baseUrl.trim(), model: form.model.trim(), apiKey }
}

/** Credentials never belong in the query cache, even if a server sends them. */
export function workspace(raw: Wire<Workspace>): Workspace {
  const { apiKey: _, ...settings } = editSettings(raw.settings)
  return {
    settings, version: raw.version, revision: raw.revision, layer: raw.layer, dirty: raw.dirty, policy: policy(raw.policy), suggestions: (raw.suggestions ?? []).map(policy),
    publishedRules: raw.publishedRules ?? [],
    instances: raw.instances ?? [], lines: raw.lines ?? [], devices: (raw.devices ?? []).map(({ id, name, ai }) => ({ id, name, ai: typeof ai === 'boolean' ? ai : undefined })),
    runs: (raw.runs ?? []).map((r) => ({ ...r, scope: r.scope && scope(r.scope), steps: r.steps ?? undefined })),
    tokens: (raw.tokens ?? []).map((t) => ({ id: t.id, name: t.name, write: t.write, scope: scope(t.scope) })),
    proposals: (raw.proposals ?? []).map((p) => ({ ...p, scope: scope(p.scope), changes: p.changes ?? [] })),
  }
}

export function selectGroup(selected: number[], index: number, on: boolean) {
  const rest = selected.filter((n) => n !== index)
  return on ? [...rest, index].sort((a, b) => a - b) : rest
}

const isDynamic = (proposal: Proposal) => proposal.changes.some((c) => !!c.match)

export function proposalKind(proposal: Proposal) {
  if (isDynamic(proposal)) return '动态规则'
  if (!proposal.manual) return 'AI 专用层'
  return proposal.changes.some((c) => c.action.startsWith('manual_')) ? '修改手写规则' : '涉及手写规则优先级'
}
// Bind to everything the browser can see. Only the server can validate cached inputs via stamp.
export function previewKey(data: Workspace, proposal: Proposal, revision: number) {
  return {
    id: proposal.id, manual: proposal.manual, dynamic: isDynamic(proposal), count: proposal.changes.length,
    reviewable: proposal.status === 'pending' && data.version > 0 && !data.dirty && revision >= 0 && data.policy.version > 0 && data.policy.version === proposal.policyVersion,
    context: JSON.stringify([proposal, revision, data.revision, data.version, data.dirty, data.policy, data.settings, data.tokens, data.devices, data.lines, data.instances, data.layer]),
  }
}
export interface Review { key: ReturnType<typeof previewKey>; selected: number[]; preview: Preview }

export function canApprove(review: Review, key: Review['key'], selected: number[], dirty: boolean) {
  const { preview } = review
  if (!key.reviewable || dirty || !preview.stamp || !preview.diff?.length || !preview.devices?.length) return false
  if (key.dynamic && (key.count !== 1 || !key.manual || !preview.manual)) return false
  if (key.context !== review.key.context || !selected.length || selected.length !== review.selected.length) return false
  return selected.every((n, i) => Number.isInteger(n) && n >= 0 && n < key.count && n === review.selected[i] && (i === 0 || n > selected[i - 1]))
}

export function approval(review: Review, key: Review['key'], selected: number[], dirty: boolean, manualConfirmed: boolean) {
  const manual = key.manual || review.preview.manual
  if ((manual && !manualConfirmed) || !canApprove(review, key, selected, dirty)) return null
  const body = { id: key.id, selected, stamp: review.preview.stamp }
  return { action: manual ? 'approve-manual' : 'approve', body: key.dynamic ? { ...body, confirmDynamic: true } : body }
}

export const nameOf = (list: Named[], id: string) => list.find((n) => n.id === id)?.name || id || '未知'
export const lineName = (data: Workspace, id: string) => id === 'direct' ? '直连' : nameOf(data.lines, id)
export function scopeText(data: Workspace, s: Scope) {
  const names = (list: Named[], ids: string[]) => ids.map((id) => nameOf(list, id)).join('、') || '未选择'
  return `近 ${s.days} 天 · 实例：${names(data.instances, s.instances)} · 设备：${names(data.devices, s.devices)}${s.allTraffic ? ' · 含整实例流量' : ''}`
}
