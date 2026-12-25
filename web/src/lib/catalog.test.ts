import { expect, it } from 'vitest'
import { addFile, addServices, categoryOf, searchServices, SERVICES } from './catalog'
import type { Config, Section, View } from './types'

const s = (id: string, category: string, url = '', origin = ''): Section => ({ id, category, url, origin, changedBy: [], count: 1 })
const view = (sections: Section[]): View => ({
  sections, categories: [...new Set(sections.map((x) => x.category))].map((name) => ({ name, target: { kind: 'direct' } })), final: 'Rest', skipped: {}, problems: [],
})
const config: Config = {
  base: { url: 'https://x.example/base.ini', intervalHours: 24, useProxy: false }, lines: [], devices: [], defaultLine: '', knownCategories: null,
  layers: [{ id: 'm', name: 'm', overlay: {} }], test: { url: 'http://t.example', interval: 300, tolerance: 50 },
}
const service = (id: string) => SERVICES.find((x) => x.id === id)!
const base = [s('a', '📹 油管视频', 'https://x.example/YouTube.list'), s('b', '🎮 游戏平台', 'https://x.example/Epic.list'), s('c', '🎮 游戏平台', 'https://x.example/Steam.list')]
/** Applies the positions the way the server does. */
const order = (c: Config, start: string[]) => {
  const added = c.layers[0].overlay.sections ?? []
  const ids = added.reduce((all, x) => all.toSpliced(x.before ? all.indexOf(x.before) : all.length, 0, x.id), start)
  return ids.map((id) => added.find((x) => x.id === id)?.category ?? id)
}

it('has no duplicates', () => {
  expect(new Set(SERVICES.map((x) => x.id)).size).toBe(SERVICES.length)
  expect(new Set(SERVICES.map((x) => x.name)).size).toBe(SERVICES.length)
  expect(SERVICES.every((x) => !x.name.includes(','))).toBe(true)
})

it('finds services by other names', () => {
  expect(searchServices(' 油管 ').map((x) => x.id)).toEqual(['YouTube', 'YouTubeMusic'])
  expect(searchServices('gpt').map((x) => x.id)).toEqual(['OpenAI'])
})

it('moves the category a service already has', () => {
  expect(categoryOf(service('YouTube'), view(base))?.name).toBe('📹 油管视频')
  expect(categoryOf(service('Steam'), view(base))).toBeUndefined() // shares its category
  const c = addServices(config, 'm', [service('YouTube')], { kind: 'reject' }, view(base), ['a', 'b', 'c'])
  expect(c.layers[0].overlay).toEqual({ categories: [{ op: 'set', name: '📹 油管视频', target: { kind: 'reject' } }] })
})

it('keeps wide lists below the services they contain', () => {
  const start = ['a', 'b', 'c']
  const one = addServices(config, 'm', ['Google', 'Gemini', 'Facebook', 'Instagram'].map(service), { kind: 'direct' }, view(base), start)
  expect(order(one, start)).toEqual(['Instagram', 'Gemini', 'Facebook', 'Google', 'a', 'b', 'c'])
  const sites = [s('own:1', 'Mine', '', 'm'), ...base]
  const two = addServices(config, 'm', [service('Spotify')], { kind: 'direct' }, view(sites), ['own:1', ...start])
  expect(two.layers[0].overlay.sections?.[0].before).toBe('a') // single sites stay first
})

it('puts a rule file above the library but below single sites', () => {
  const v = view([s('mine', 'x', '', 'm'), ...base])
  const next = addFile(config, 'm', 'Work', 'https://x.example/work.list', { kind: 'direct' }, v, v.sections.map((x) => x.id))
  const o = next.layers.find((l) => l.id === 'm')!.overlay
  expect(o.sections?.at(-1)).toMatchObject({ op: 'add', category: 'Work', url: 'https://x.example/work.list', before: 'a' })
  expect(o.categories?.at(-1)).toEqual({ op: 'add', name: 'Work', target: { kind: 'direct' } })
})
