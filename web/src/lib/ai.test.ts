import { describe, expect, it } from 'vitest'
import { approval, editSettings, previewKey, selectGroup, settingsBody, workspace, type Preview, type Proposal, type Workspace } from './ai'
import { AI_LAYER, copyAIRule, editableLayer } from './layers'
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
