import type { Named, Policy, Token, Workspace } from './ai'
import { AI_LAYER } from './layers'
import type { Config, Draft } from './types'

export function policyText(policy: Policy, id: string) {
  if (!id) return policy.global
  return Object.hasOwn(policy.lines, id) ? policy.lines[id] : ''
}

export function policyProgress(lines: Named[], policy: Policy) {
  const items = [{ id: '', label: '全局策略' }, ...lines.map(({ id, name }) => ({ id, label: `${name} · ${id}` }))]
    .map((item) => ({ ...item, missing: !policyText(policy, item.id).trim() }))
    .sort((a, b) => Number(b.missing) - Number(a.missing))
  const stale = Object.keys(policy.lines).filter((id) => !lines.some((line) => line.id === id))
  const done = items.filter((item) => !item.missing).length
  return { items, done, stale, ready: policy.version > 0 && done === items.length && !stale.length }
}

export function samePolicy(a: Policy, b: Policy) {
  return a.global === b.global && Object.keys(a.lines).length === Object.keys(b.lines).length &&
    Object.entries(a.lines).every(([id, text]) => b.lines[id] === text)
}

export function replacesEdits(saved: Policy, edited: Policy, incoming: Policy) {
  return !samePolicy(edited, saved) && !samePolicy(edited, incoming)
}

export function permissions(data: Workspace, source: Token, device: string) {
  const { scope, write } = source
  const instance = data.instances.some(({ id }) => scope.instances.includes(id))
  const granted = scope.devices.includes(device)
  return { granted, traffic: instance && (granted || scope.allTraffic), submit: granted && write }
}

export function hasRoutingAccess(data: Workspace, scope = data.settings.scope) {
  return data.version > 0 && data.devices.some(({ id }) => scope.devices.includes(id))
}

export function readiness(data: Workspace, sourceId: string, draft?: Draft) {
  const { settings, version, dirty } = data
  const sources: Token[] = []
  if (settings.enabled) sources.push({ id: 'builtin', name: `内置 AI · ${settings.model}`, scope: settings.scope, write: true })
  if (settings.mcpEnabled) {
    for (const token of data.tokens) sources.push({ ...token, name: `MCP · ${token.name}` })
  }
  const source = sources.find((s) => s.id === sourceId) ?? sources.at(0)
  const policy = policyProgress(data.lines, data.policy)
  const config = draft && draft.revision === data.revision && draft.revision > 0 ? draft.config : undefined
  const rows = data.devices.map((device) => {
    const entry = config?.devices.find((d) => d.id === device.id)
    const staged = entry && !!entry.layers?.includes(AI_LAYER)
    const pending = dirty && staged !== undefined && device.ai !== undefined && device.ai !== staged
      ? staged ? '待启用' : '待停用' : undefined
    const access = source ? permissions(data, source, device.id) : { granted: false, traffic: false, submit: false }
    return { ...device, ...access, staged, pending }
  })
  const known = rows.every((d) => typeof d.ai === 'boolean')
  const canEdit = version > 0 && dirty === false && known && !!config && config.layers.some((l) => l.id === AI_LAYER) === data.layer &&
    rows.every((d) => d.ai === d.staged) && rows.length === config.devices.length
  const enabled = data.layer && rows.some((row) => row.ai)
  const uncovered = rows.filter((row) => row.ai && !row.granted)
  const canDiagnose = !!source && hasRoutingAccess(data, source.scope)
  // Manual changes have their own scope checks. Only AI-layer changes affect every opted-in device.
  const canSubmit = version > 0 && policy.ready && rows.some((row) => row.submit)
  const canPropose = canSubmit && known && enabled && !uncovered.length
  return { sources, source, policy, rows, known, enabled, uncovered, canDiagnose, canSubmit, canPropose, canEdit }
}

export function editBinding(data: Workspace, draft: Draft, id: string): Config {
  const { canEdit, rows } = readiness(data, '', draft)
  const row = rows.find((d) => d.id === id)
  if (!canEdit || !data.layer || !row) throw new Error('设备或草稿已变化，请刷新后重试')
  const { config } = draft
  return { ...config, devices: config.devices.map((d) => {
    if (d.id !== id) return d
    const layers = d.layers ?? []
    return { ...d, layers: row.ai ? layers.filter((layer) => layer !== AI_LAYER) : [...layers, AI_LAYER] }
  }) }
}
