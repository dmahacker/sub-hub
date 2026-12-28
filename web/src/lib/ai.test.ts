import { describe, expect, it, vi } from 'vitest'
import { approval, editSettings, previewKey, selectGroup, settingsBody, workspace, type Preview, type Proposal, type Workspace } from './ai'
import { AI_LAYER, copyAIRule, editableLayer } from './layers'
import { editBinding, policyProgress, readiness, replacesEdits } from './ai-readiness'
import { stageBindings } from './ai-api'
import { finishPreview } from './ai-review'
import { queries } from './data'
import { dropAllStale, replaceLine, setTargets } from './overlay'
import type { Config, Layer } from './types'

const scope = { instances: ['home'], devices: ['phone'], allTraffic: false, days: 7 }
const settings = { enabled: true, mcpEnabled: false, baseUrl: 'https://model.example/v1', hasKey: true, model: 'small', scope, schedule: false, time: '03:00', timezone: 'UTC' }
const proposal: Proposal = {
  id: 'p', status: 'pending', source: 'small', title: '分流', at: '', manual: false, base: 3, policyVersion: 2, reason: '', risk: '', scope,
  changes: ['a', 'b', 'c'].map((s) => ({ action: 'set', domain: `${s}.example`, line: 'direct' })),
}
const data: Workspace = {
  settings, version: 3, dirty: false, layer: true, devices: [], lines: [], instances: [], runs: [], proposals: [proposal], tokens: [], suggestions: [],
  policy: { version: 2, global: 'test', lines: {} },
}
const preview: Preview = { stamp: 'stamp', manual: false, routes: [], devices: ['phone'], warnings: [], diff: ['+ DOMAIN,a.example'], coverage: '', unknownBytes: 0, truncated: false }

describe('proposal approval', () => {
  const key = previewKey(data, proposal, 12)
  const review = { key, selected: [0, 2], preview }
  it('sends only the selected original indexes, in order, with the server stamp', () => {
    const selected = selectGroup(selectGroup([0, 1], 1, false), 2, true)
    expect(selectGroup([2], 0, true)).toEqual([0, 2])
    expect(approval(review, key, selected, false, false)).toEqual({ action: 'approve', body: { id: 'p', stamp: 'stamp', selected: [0, 2] } })
  })
  it('requires a separate dynamic confirmation and never adds it to a handwritten approval', () => {
    const selected = [0]
    for (const match of ['suffix', 'keyword', 'regex'] as const) {
      const change = { action: 'set', domain: 'example.com', match, pattern: match === 'suffix' ? undefined : 'cdn', line: 'direct' }
      const dynamic = previewKey(data, { ...proposal, manual: true, changes: [change] }, 12)
      const result = { key: dynamic, selected, preview: { ...preview, manual: true } }
      expect(approval(result, dynamic, selected, false, false)).toBeNull()
      expect(approval(result, dynamic, selected, false, true)).toStrictEqual({ action: 'approve-manual', body: { id: 'p', selected, stamp: 'stamp', confirmDynamic: true } })
      const mixed = previewKey(data, { ...proposal, manual: true, changes: [change, proposal.changes[0]] }, 12)
      expect(approval({ ...result, key: mixed }, mixed, selected, false, true)).toBeNull()
    }
    const manual = previewKey(data, { ...proposal, manual: true, changes: [{ action: 'manual_move' }] }, 12)
    expect(approval({ key: manual, selected, preview }, manual, selected, false, true)).toStrictEqual({ action: 'approve-manual', body: { id: 'p', selected, stamp: 'stamp' } })
  })
  it('discards late replies even after switching away and back to the same selection and context', () => {
    const first = { key, selected: [0] }
    const latest = { key, selected: [0] }
    const pending = { request: latest }
    expect(finishPreview(pending, first, { preview })).toBe(pending)
    const done = finishPreview(pending, latest, { preview })
    expect(done.review && approval(done.review, key, [0], false, false)).toStrictEqual({ action: 'approve', body: { id: 'p', selected: [0], stamp: 'stamp' } })
    expect(finishPreview(done, first, { error: 'late failure' })).toBe(done)
    expect(finishPreview({}, latest, { preview }).review).toBeUndefined()
  })
  it('never downgrades a manual proposal or a manual preview and requires a second confirmation', () => {
    for (const manual of [{ ...review, preview: { ...preview, manual: true } }, { ...review, key: previewKey(data, { ...proposal, manual: true }, 12) }]) {
      expect(approval(manual, manual.key, review.selected, false, false)).toBeNull()
      expect(approval(manual, manual.key, review.selected, false, true)?.action).toBe('approve-manual')
    }
  })
  it('refuses empty, invalid, stale or dirty reviews, including late previews', () => {
    expect(approval(review, key, review.selected, true, true)).toBeNull()
    expect(approval(review, key, [0], false, true)).toBeNull()
    for (const selected of [[], [3], [-1], [0, 0]]) expect(approval({ ...review, selected }, key, selected, false, true)).toBeNull()
    for (const changed of [
      previewKey(data, proposal, 13), previewKey({ ...data, version: 4 }, proposal, 12),
      previewKey({ ...data, policy: { ...data.policy, version: 3 } }, proposal, 12),
      previewKey({ ...data, settings: { ...settings, scope: { ...scope, days: 1 } } }, proposal, 12),
      previewKey(data, { ...proposal, status: 'expired' }, 12), previewKey(data, { ...proposal, id: 'other' }, 12),
    ]) expect(approval(review, changed, review.selected, false, true)).toBeNull()
    for (const invalid of [{ stamp: '' }, { devices: null }, { diff: [] }]) {
      expect(approval({ ...review, preview: { ...preview, ...invalid } }, key, review.selected, false, true)).toBeNull()
    }
  })
  it('rejects a preview computed when the proposal was no longer reviewable', () => {
    for (const state of [{ ...data, dirty: true }, { ...data, policy: { ...data.policy, version: 3 } }, { ...data, version: 0 }]) {
      const key = previewKey(state, proposal, 12)
      expect(approval({ ...review, key }, key, review.selected, false, false)).toBeNull()
    }
  })
})

describe('AI access settings', () => {
  it('never hydrates model keys or issued token secrets and accepts null lists', () => {
    const empty = { ...scope, instances: null, devices: null }
    const response = { ...data, settings: { ...settings, apiKey: 'server-secret', scope: empty }, tokens: [{ id: '1', name: 'bot', write: false, token: 'server-secret', scope: empty }], runs: null, suggestions: null, lines: null, proposals: [{ ...proposal, changes: null }] }
    const state = workspace(response)
    expect(JSON.stringify(state)).not.toContain('server-secret')
    expect(state.settings.scope.instances).toEqual([])
    expect(state.tokens[0].scope.devices).toEqual([])
    expect([state.runs, state.suggestions, state.lines, state.proposals[0].changes]).toEqual([[], [], [], []])
    expect(editSettings(response.settings).apiKey).toBe('')
    expect(workspace({ ...data, settings: { ...settings, time: '', timezone: '', scope: { ...empty, days: 0 } } }).settings).toMatchObject({ time: '03:00', scope: { days: 7, devices: [], instances: [] } })
  })
  it('only posts a freshly entered key and prevents reuse against a new endpoint', () => {
    const form = editSettings(settings)
    expect(settingsBody(form, settings).apiKey).toBeUndefined()
    const redirected = { ...form, baseUrl: 'https://other.example/v1' }
    expect(() => settingsBody(redirected, settings)).toThrow(/Key/)
    expect(settingsBody({ ...redirected, apiKey: 'new' }, settings).apiKey).toBe('new')
  })
})

describe('AI layer in the ordinary editor', () => {
  const layer: Layer = { id: AI_LAYER, name: '规则', overlay: {
    categories: [{ op: 'add', name: 'group', target: { kind: 'line', line: 'l' } }],
    sections: [{ op: 'add', id: 'own:ai', before: 'broad', category: 'group', rules: ['DOMAIN,a.example'] }],
  } }
  const config = { layers: [layer], devices: [{ id: 'on', layers: [AI_LAYER] }, { id: 'off', layers: null }], lines: [{ id: 'l' }] } as Config
  it('locks by stable ID, including stale cleanups and indirect line replacement', () => {
    expect(AI_LAYER).toBe('subhub-ai-v1')
    expect(editableLayer({ ...layer, id: 'mine' })).toBe(true)
    expect(editableLayer(layer)).toBe(false)
    expect(dropAllStale(config, [{ object: 'group', layer: AI_LAYER, message: '', blocking: false, change: { list: 'categories', index: 0, fix: 'remove' } }])).toEqual(config)
    expect(setTargets(config, AI_LAYER, ['group'], { kind: 'direct' })).toEqual(config)
    expect(replaceLine(config, 'l', { kind: 'direct' }, 'mine', [])).toEqual(config)
  })
  it('does not insert a suffix override that would replace its own AI anchor', () => {
    const rule = 'DOMAIN-SUFFIX,a.example'
    const overlay = { ...layer.overlay, sections: layer.overlay.sections?.map((s) => ({ ...s, rules: [rule] })) }
    const suffix = { ...config, layers: [{ ...layer, overlay }] }
    expect(copyAIRule(suffix, 'own:ai', rule, '下载', { kind: 'direct' })).toBe(suffix)
  })
  it('takes over an exact rule as a separately editable human override only for opted-in devices', () => {
    const copied = copyAIRule(config, 'own:ai', 'DOMAIN,a.example', '下载', { kind: 'direct' })
    const [manual, ai] = copied.layers
    expect(ai).toBe(layer)
    expect(editableLayer(manual)).toBe(true)
    expect(manual.overlay.sections?.[0]).toMatchObject({ before: 'broad', rules: ['DOMAIN,a.example'], category: '下载' })
    expect(copied.devices.map((d) => d.layers)).toEqual([[manual.id, AI_LAYER], null])
  })
  it('does not create an AI dependency when the original rule precedes FINAL', () => {
    const overlay = { ...layer.overlay, sections: layer.overlay.sections?.map((s) => ({ ...s, before: undefined })) }
    const copied = copyAIRule({ ...config, layers: [{ ...layer, overlay }] }, 'own:ai', 'DOMAIN,a.example', '下载', { kind: 'direct' })
    const manual = copied.layers.find(editableLayer)!
    expect(manual.overlay.sections?.[0].before).toBeUndefined()
    expect(manual.overlay.sections?.[0].after).toBeUndefined()
  })
})

describe('workspace readiness', () => {
  const devices = [{ id: 'phone', name: '手机', ai: true }, { id: 'pad', name: '平板', ai: false }]
  const read = { id: 'r', name: '读', scope, write: false }
  const write = { id: 'w', name: '写', scope: { ...scope, instances: [], devices: ['pad'] }, write: true }
  const mcp = { ...data, settings: { ...settings, enabled: false, mcpEnabled: true }, tokens: [read, write], devices, instances: [{ id: 'home', name: '家' }], revision: 6 }
  const draft = { revision: 6, config: { layers: [{ id: AI_LAYER }], devices: [
    { id: 'phone', layers: ['one', AI_LAYER, 'two'] }, { id: 'pad', layers: ['two', 'one'] },
  ] } as Config }
  it('uses one active source at a time, without merging tokens, built-in grants or disabled sources', () => {
    expect(readiness({ ...mcp, settings: { ...mcp.settings, mcpEnabled: false } }, '', draft).sources).toEqual([])
    const first = readiness(mcp, '', draft)
    expect(first.sources.map((s) => s.id)).toEqual(['r', 'w'])
    expect(first.source?.id).toBe('r')
    expect(first.canDiagnose).toBe(true)
    expect(first.canPropose).toBe(false)
    expect(first.rows[0]).toMatchObject({ traffic: true, submit: false, ai: true })
    const second = readiness(mcp, 'w', draft)
    expect(second.rows.map((r) => [r.traffic, r.submit])).toEqual([[false, false], [false, true]])
    expect(second.uncovered.map((d) => d.id)).toEqual(['phone'])
    expect(second.canPropose).toBe(false)
    expect(second.canSubmit).toBe(true) // manual rule scope is checked per proposal
    const builtin = readiness({ ...mcp, settings: { ...settings, mcpEnabled: true } }, 'builtin', draft)
    expect(builtin.canPropose).toBe(true)
    expect(builtin.rows[1].submit).toBe(false)
  })
  it('grants whole-instance traffic only on current instances, never device or shared-layer rights', () => {
    const token = { ...write, scope: { ...scope, allTraffic: true, devices: [] } }
    const state = readiness({ ...mcp, tokens: [token] }, '', draft)
    expect(state.rows.every((row) => row.traffic && !row.submit)).toBe(true)
    expect(state.canDiagnose).toBe(false)
    expect(state.uncovered).toHaveLength(1)
    expect(state.canPropose).toBe(false)
    expect(readiness({ ...mcp, tokens: [token], instances: [] }, '', draft).rows[0].traffic).toBe(false)
  })
  it('compares against published membership and only stages one binding, preserving layer order', () => {
    const next = editBinding(mcp, draft, 'pad')
    expect(next.layers).toBe(draft.config.layers)
    expect(next.devices[0]).toBe(draft.config.devices[0])
    expect(next.devices[1].layers).toEqual(['two', 'one', AI_LAYER])
    const off = editBinding(mcp, draft, 'phone')
    expect(off.devices[0].layers).toEqual(['one', 'two'])
    const dirty = { ...mcp, dirty: true }
    expect(readiness(dirty, 'r', { ...draft, config: next }).rows[1]).toMatchObject({ ai: false, pending: '待启用' })
    expect(readiness(dirty, 'r', { ...draft, config: off }).rows[0]).toMatchObject({ ai: true, pending: '待停用' })
    expect(readiness(dirty, 'r', draft).canEdit).toBe(false)
    expect(() => editBinding(dirty, draft, 'phone')).toThrow()
    expect(() => editBinding(mcp, { ...draft, revision: 7 }, 'phone')).toThrow()
    expect(() => editBinding(mcp, draft, 'removed')).toThrow()
  })
  it('fails closed on unknown binding, missing or stale draft and unpublished configuration', () => {
    const unknown = { ...mcp, devices: [devices[0], { id: 'pad', name: '平板' }] }
    expect(readiness(unknown, '', draft).rows[1].ai).toBeUndefined()
    for (const state of [unknown, { ...mcp, version: 0 }, { ...mcp, revision: 7 }]) {
      expect(readiness(state, '', draft).canEdit).toBe(false)
      expect(() => editBinding(state, draft, 'pad')).toThrow()
    }
    expect(readiness(mcp, '', undefined).canEdit).toBe(false)
    expect(readiness({ ...unknown, settings }, '', draft).canPropose).toBe(false)
  })
  it('rejects concurrent changes before writing and uses only the revision-bound draft endpoints', async () => {
    const status = { dirty: false, revision: 6, version: 3 }
    const fetch = vi.fn()
    vi.stubGlobal('fetch', fetch)
    try {
      for (const changed of [{ dirty: true }, { revision: 7 }, { version: 4 }]) {
        fetch.mockResolvedValueOnce(Response.json({ ...status, ...changed }))
        await expect(stageBindings(mcp, draft, ['phone'])).rejects.toThrow('已变化')
      }
      queries.setQueryData(['draft'], { ...draft, revision: 7 })
      fetch.mockResolvedValueOnce(Response.json(status))
      await expect(stageBindings(mcp, draft, ['phone'])).rejects.toThrow('已变化')
      expect(fetch.mock.calls.map(([url]) => url)).toEqual(Array(4).fill('/api/status'))
      queries.setQueryData(['draft'], draft)
      fetch.mockResolvedValueOnce(Response.json(status)).mockResolvedValueOnce(Response.json({ revision: 7 }))
      await expect(stageBindings(mcp, draft, ['phone'])).resolves.toBe(true)
      expect(fetch).toHaveBeenLastCalledWith('/api/draft', { method: 'PUT', body: JSON.stringify({ revision: 6, config: editBinding(mcp, draft, 'phone') }) })
      const before = { ...mcp, layer: false, devices: [devices[1]] }
      const initial = { revision: 6, config: { ...draft.config, layers: [], devices: [draft.config.devices[1]] } }
      fetch.mockResolvedValueOnce(Response.json(status)).mockResolvedValueOnce(Response.json({}))
      await expect(stageBindings(before, initial, ['pad'])).resolves.toBe(true)
      expect(fetch).toHaveBeenLastCalledWith('/api/ai/layer', { method: 'POST', body: JSON.stringify({ devices: ['pad'], revision: 6 }) })
      expect(fetch).toHaveBeenCalledTimes(8)
    } finally {
      queries.clear()
      vi.unstubAllGlobals()
    }
  })
})

describe('policy progress', () => {
  const lines = [{ id: 'a', name: '主力' }, { id: 'b', name: '备用' }]
  const policy = { version: 3, global: '下载', lines: { a: '视频', b: '网页' } }
  it('puts missing items first and rejects stale lines and unconfirmed copies', () => {
    const missing = policyProgress(lines, { ...policy, lines: { a: '视频', b: '  ' } })
    expect(missing.items.map((item) => item.label)).toEqual(['备用 · b', '全局策略', '主力 · a'])
    expect(missing).toMatchObject({ done: 2, ready: false })
    expect(policyProgress(lines, { ...policy, global: ' ' }).ready).toBe(false)
    expect(policyProgress(lines, { ...policy, version: 0 }).ready).toBe(false)
    expect(policyProgress(lines, { ...policy, lines: { ...policy.lines, old: '旧' } })).toMatchObject({ ready: false, stale: ['old'] })
    expect(policyProgress(lines, policy).ready).toBe(true)
  })
  it('confirms before a suggestion overwrites unsaved text, not for identical content', () => {
    const edited = { ...policy, lines: { ...policy.lines, b: '新用途' } }
    const suggestion = { ...policy, version: 0, global: '先走备用' }
    expect(replacesEdits(policy, policy, suggestion)).toBe(false)
    expect(replacesEdits(policy, edited, suggestion)).toBe(true)
    expect(replacesEdits(policy, edited, { ...edited, version: 0 })).toBe(false)
    expect(replacesEdits(policy, { ...policy, global: '新' }, suggestion)).toBe(true)
  })
})
