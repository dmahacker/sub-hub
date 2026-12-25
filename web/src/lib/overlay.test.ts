import { describe, expect, it } from 'vitest'
import type { Config, Overlay } from './types'
import {
  addCategory, addRule, addSection, changeCount, disableCategory, disableSection, dropStale, enableCategory, enableSection, moveSection, moveSections,
  addRules, removeRule, resetCategory, dropAllStale, setFinal, replaceLine, replaceRule, restoreCategory, restoreSection, setTargets,
} from './overlay'

const config = (mine: Overlay = {}): Config => ({
  base: { url: 'https://x.example.com/base.ini', intervalHours: 24, useProxy: false },
  lines: [{ id: 'l1', name: '高质量', color: '', sources: [], regions: [], include: '', exclude: '', mode: 'auto' }],
  layers: [
    { id: 'low', name: 'low', overlay: { categories: [{ op: 'set', name: 'AI', target: { kind: 'reject' } }] } },
    { id: 'mine', name: '我的规则', overlay: mine },
  ],
  devices: [], defaultLine: 'l1', knownCategories: null,
  test: { url: 'http://t.example.com', interval: 300, tolerance: 50 },
})
const mine = (c: Config) => c.layers[1].overlay

describe('targets', () => {
  it('changes several categories in the chosen layer only', () => {
    const before = config()
    const after = setTargets(before, 'mine', ['AI', 'Video'], { kind: 'line', line: 'l1' })
    expect(mine(after).categories).toEqual([
      { op: 'set', name: 'AI', target: { kind: 'line', line: 'l1' } },
      { op: 'set', name: 'Video', target: { kind: 'line', line: 'l1' } },
    ])
    expect(after.layers[0]).toEqual(before.layers[0])
    expect(mine(before)).toEqual({}) // undo keeps the previous draft
  })
  it('replaces an earlier choice instead of stacking changes', () => {
    let c = setTargets(config(), 'mine', ['AI'], { kind: 'direct' })
    c = setTargets(c, 'mine', ['AI'], { kind: 'reject' })
    expect(mine(c).categories).toEqual([{ op: 'set', name: 'AI', target: { kind: 'reject' } }])
  })
  it('updates a category this layer added', () => {
    let c = addCategory(config(), 'mine', 'Crypto', { kind: 'default' })
    c = setTargets(c, 'mine', ['Crypto'], { kind: 'direct' })
    expect(mine(c).categories).toEqual([{ op: 'add', name: 'Crypto', target: { kind: 'direct' } }])
  })
  it('restores what the lower layers say', () => {
    const c = setTargets(config(), 'mine', ['AI', 'Video'], { kind: 'direct' })
    expect(mine(restoreCategory(c, 'mine', 'AI')).categories).toEqual([{ op: 'set', name: 'Video', target: { kind: 'direct' } }])
  })
})

describe('disabling', () => {
  it('hides a category from below and can bring it back', () => {
    const c = disableCategory(config(), 'mine', 'Ads')
    expect(mine(c).categories).toEqual([{ op: 'disable', name: 'Ads' }])
    expect(mine(enableCategory(c, 'mine', 'Ads')).categories).toEqual([])
  })
  it('keeps the changes to what is disabled', () => {
    let c = addRule(config(), 'mine', 'a', 'DOMAIN,x.example', 'end')
    c = moveSection(c, 'mine', 'a', { before: 'b' })
    expect(enableSection(disableSection(c, 'mine', 'a'), 'mine', 'a')).toEqual(c)
  })
  it('removes an own category together with its last section', () => {
    let c = addCategory(config(), 'mine', 'Crypto', { kind: 'direct' })
    c = addSection(c, 'mine', { id: 'own:1', category: 'Crypto', rules: ['DOMAIN,a.example'] })
    expect(mine(removeRule(c, 'mine', 'own:1', 'DOMAIN,a.example'))).toEqual({ categories: [], sections: [], rules: [] })
  })
  it('removes an own category with everything in it', () => {
    let c = addCategory(config(), 'mine', 'Crypto', { kind: 'direct' })
    c = addSection(c, 'mine', { id: 'own:1', category: 'Crypto', rules: ['DOMAIN,a.example'] })
    c = addRule(c, 'mine', 'own:1', 'DOMAIN,b.example', 'end')
    c = moveSection(c, 'mine', 'own:1', { before: 'base#1' })
    expect(mine(disableCategory(c, 'mine', 'Crypto'))).toEqual({ categories: [], sections: [], rules: [] })
  })
  it('removes an own section but only disables one from below', () => {
    let c = addSection(config(), 'mine', { id: 'own:1', category: 'AI', rules: ['DOMAIN,a.example'] })
    c = disableSection(disableSection(c, 'mine', 'own:1'), 'mine', 'base#1')
    expect(mine(c).sections).toEqual([{ op: 'disable', id: 'base#1' }])
  })
})

describe('moving', () => {
  it('keeps one move per section', () => {
    let c = moveSection(config(), 'mine', 'a', { before: 'b' })
    c = moveSection(c, 'mine', 'a', { after: 'c' })
    expect(mine(c).sections).toEqual([{ op: 'move', id: 'a', after: 'c' }])
  })
  it('keeps an earlier move that a later change was positioned by', () => {
    let c = moveSection(config(), 'mine', 'a', { before: 'b' })
    c = moveSection(c, 'mine', 'x', { after: 'a' })
    c = moveSection(c, 'mine', 'a', { after: 'z' })
    expect(mine(c).sections).toEqual([
      { op: 'move', id: 'a', before: 'b' }, { op: 'move', id: 'x', after: 'a' }, { op: 'move', id: 'a', after: 'z' },
    ])
  })
  it('moves a run of sections together, again and again', () => {
    let c = moveSections(config(), 'mine', ['a', 'b'], { before: 'z' })
    c = moveSections(c, 'mine', ['a', 'b'], { after: 'y' })
    expect(mine(c).sections).toEqual([{ op: 'move', id: 'a', after: 'y' }, { op: 'move', id: 'b', after: 'a' }])
  })
  it('restores position and rules, but keeps an own section', () => {
    let c = moveSection(config(), 'mine', 'a', { before: 'b' })
    c = addRule(c, 'mine', 'a', 'DOMAIN,x.example', 'start')
    c = addSection(c, 'mine', { id: 'own:1', category: 'AI', rules: ['DOMAIN,a.example'] })
    expect(mine(restoreSection(c, 'mine', 'a'))).toEqual({
      sections: [{ op: 'add', id: 'own:1', category: 'AI', rules: ['DOMAIN,a.example'] }], rules: [],
    })
  })
})

describe('rules', () => {
  it('cancels an own rule instead of recording a removal', () => {
    let c = addRule(config(), 'mine', 'a', 'IP-CIDR,192.0.2.0/24,no-resolve', 'end')
    c = removeRule(c, 'mine', 'a', 'IP-CIDR,192.0.2.0/24')
    expect(mine(c).rules).toEqual([])
  })
  it('records the removal of a rule from below, and adding it again cancels that', () => {
    let c = removeRule(config(), 'mine', 'a', 'DOMAIN,x.example')
    expect(mine(c).rules).toEqual([{ op: 'remove', section: 'a', rule: 'DOMAIN,x.example' }])
    c = addRule(c, 'mine', 'a', 'DOMAIN,x.example', 'end')
    expect(mine(c).rules).toEqual([])
  })
  it('edits the list of an own section directly', () => {
    let c = addSection(config(), 'mine', { id: 'own:1', category: 'AI', rules: ['DOMAIN,a.example', 'DOMAIN,b.example'] })
    c = removeRule(c, 'mine', 'own:1', 'DOMAIN,a.example')
    c = addRule(c, 'mine', 'own:1', 'DOMAIN,c.example', 'start')
    expect(mine(c).sections).toEqual([{ op: 'add', id: 'own:1', category: 'AI', rules: ['DOMAIN,c.example', 'DOMAIN,b.example'] }])
  })
})

describe('editing a rule', () => {
  it('keeps its place in an own list and drops a duplicate', () => {
    let c = addSection(config(), 'mine', { id: 'x', category: 'AI', rules: ['DOMAIN,a.example', 'DOMAIN,b.example', 'DOMAIN,c.example'] })
    c = replaceRule(c, 'mine', 'x', 'DOMAIN,a.example', 'DOMAIN-SUFFIX,a.example')
    c = replaceRule(c, 'mine', 'x', 'DOMAIN,b.example', 'DOMAIN,c.example')
    expect(mine(c).sections![0].rules).toEqual(['DOMAIN-SUFFIX,a.example', 'DOMAIN,c.example'])
  })
  it('keeps an own section while other changes still add rules to it', () => {
    const c = config({ sections: [{ op: 'add', id: 'x', category: 'AI', rules: ['DOMAIN,a.example'] }], rules: [{ op: 'add', section: 'x', rule: 'DOMAIN,b.example' }] })
    expect(mine(removeRule(c, 'mine', 'x', 'DOMAIN,a.example'))).toEqual({ sections: [{ op: 'add', id: 'x', category: 'AI', rules: ['DOMAIN,b.example'] }], rules: [] })
  })
  it('changes an added rule where it is', () => {
    let c = addRule(config(), 'mine', 'a', 'DOMAIN,x.example', 'start')
    c = addRule(c, 'mine', 'a', 'DOMAIN,y.example', 'end')
    expect(mine(replaceRule(c, 'mine', 'a', 'DOMAIN,x.example', 'DOMAIN,z.example')).rules).toEqual([
      { op: 'add', section: 'a', position: 'start', rule: 'DOMAIN,z.example' }, { op: 'add', section: 'a', position: 'end', rule: 'DOMAIN,y.example' },
    ])
  })
  it('replaces a rule from below', () => {
    const c = replaceRule(config(), 'mine', 'a', 'DOMAIN,x.example', 'DOMAIN,z.example')
    expect(mine(c).rules).toEqual([
      { op: 'remove', section: 'a', rule: 'DOMAIN,x.example' }, { op: 'add', section: 'a', position: 'start', rule: 'DOMAIN,z.example' },
    ])
  })
  it('changes only the options of a rule from below, which can then be deleted', () => {
    const c = replaceRule(config(), 'mine', 'a', 'IP-CIDR,192.0.2.0/24', 'IP-CIDR,192.0.2.0/24,no-resolve')
    expect(mine(c).rules!.map((r) => r.op)).toEqual(['remove', 'add'])
    expect(mine(removeRule(c, 'mine', 'a', 'IP-CIDR,192.0.2.0/24')).rules).toEqual([{ op: 'remove', section: 'a', rule: 'IP-CIDR,192.0.2.0/24' }])
  })
})

it('leaves an obsolete change alone when the layer changed meanwhile', () => {
  const c = setTargets(config(), 'mine', ['AI'], { kind: 'direct' })
  const p = { layer: 'mine', object: 'Gone', message: '', blocking: false, change: { list: 'categories', index: 0, fix: 'remove' } } as const
  expect(dropStale(c, 'mine', p)).toEqual(c)
})

it('counts changes between two configurations', () => {
  const a = config()
  expect(changeCount(a, config())).toBe(0)
  let b = setTargets(a, 'mine', ['AI', 'Video'], { kind: 'direct' })
  b = { ...b, defaultLine: '', lines: [{ ...b.lines[0], name: '新名字' }] }
  expect(changeCount(a, b)).toBe(4)
})

it('drops several stale changes at once', () => {
  const c = config({ categories: [{ op: 'disable', name: 'A' }, { op: 'disable', name: 'B' }, { op: 'disable', name: 'C' }] })
  const stale = (object: string, index: number) => ({ layer: 'mine', object, message: '', blocking: false, change: { list: 'categories' as const, index, fix: 'remove' as const } })
  expect(mine(dropAllStale(c, [stale('A', 0), stale('C', 2)])).categories).toEqual([{ op: 'disable', name: 'B' }])
})

it('empties a line before it is deleted', () => {
  let c = setTargets(config(), 'mine', ['AI'], { kind: 'line', line: 'l1' })
  c = { ...c, lines: [...c.lines, { ...c.lines[0], id: 'l2', name: '大流量' }] }
  const moved = replaceLine(c, 'l1', { kind: 'line', line: 'l2' }, 'mine', ['Rest'])
  expect(moved.lines.map((l) => l.id)).toEqual(['l2'])
  expect(moved.defaultLine).toBe('l2')
  expect(mine(moved).categories).toEqual([{ op: 'set', name: 'AI', target: { kind: 'line', line: 'l2' } }])
  const direct = replaceLine(c, 'l1', { kind: 'direct' }, 'mine', ['Rest'])
  expect(mine(direct).categories).toEqual([{ op: 'set', name: 'AI', target: { kind: 'direct' } }, { op: 'set', name: 'Rest', target: { kind: 'direct' } }])
})

it('puts countries last and everything else first', () => {
  const c = addRules(config(), 'mine', 'own:1', 'Work', ['GEOIP,JP', 'DST-PORT,22'], ['a'])
  expect(mine(c).sections).toEqual([
    { op: 'add', id: 'own:1', category: 'Work', rules: ['DST-PORT,22'], before: 'a' },
    { op: 'add', id: 'own:1-geo', category: 'Work', rules: ['GEOIP,JP'] },
  ])
})

it('moves the final category without taking others along', () => {
  const start = { ...config(), lines: [...config().lines, { ...config().lines[0], id: 'l2', name: '大流量' }] }
  const c = setFinal(start, 'mine', 'Rest', { kind: 'line', line: 'l2' }, ['Rest', 'AI'])
  expect(c.defaultLine).toBe('l2')
  expect(mine(c).categories).toEqual([{ op: 'set', name: 'Rest', target: { kind: 'line', line: 'l2' } }, { op: 'set', name: 'AI', target: { kind: 'line', line: 'l1' } }])
  expect(setFinal(start, 'mine', 'Rest', { kind: 'direct' }, ['Rest', 'AI']).defaultLine).toBe('l1')
})

describe('undoing everything about one category', () => {
  it('drops targets, rules, files and places, and nothing else', () => {
    const c = config({
      categories: [{ op: 'set', name: 'AI', target: { kind: 'direct' } }, { op: 'disable', name: 'AI' }, { op: 'set', name: 'Video', target: { kind: 'direct' } }],
      sections: [{ op: 'add', id: 'own:1', category: 'AI', rules: ['DOMAIN,a.example'] }, { op: 'move', id: 'ai#1', before: 'video#1' }, { op: 'disable', id: 'ai#2' }, { op: 'disable', id: 'video#1' }],
      rules: [{ op: 'remove', section: 'ai#1', rule: 'DOMAIN,b.example' }, { op: 'add', section: 'video#1', rule: 'DOMAIN,c.example' }],
    })
    expect(mine(resetCategory(c, 'mine', 'AI', ['own:1', 'ai#1', 'ai#2'], ['own:1', 'ai#1', 'video#1']))).toEqual({
      categories: [{ op: 'set', name: 'Video', target: { kind: 'direct' } }],
      sections: [{ op: 'disable', id: 'video#1' }],
      rules: [{ op: 'add', section: 'video#1', rule: 'DOMAIN,c.example' }],
    })
  })
  it('deletes a category that was added here', () => {
    const c = config({ categories: [{ op: 'add', name: 'New', target: { kind: 'direct' } }], sections: [{ op: 'add', id: 'own:1', category: 'New', rules: ['DOMAIN,a.example'] }] })
    expect(mine(resetCategory(c, 'mine', 'New', ['own:1'], ['own:1']))).toEqual({ categories: [], sections: [], rules: [] })
  })
})
