import { describe, expect, it } from 'vitest'
import type { Config, Overlay } from './types'
import {
  addCategory, addRule, addSection, changeCount, disableCategory, disableSection, dropStale, moveSection, moveSections,
  removeRule, restoreCategory, restoreSection, setTargets,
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
    expect(mine(restoreCategory(c, 'mine', 'Ads')).categories).toEqual([])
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

describe('obsolete changes', () => {
  const problem = (object: string, message: string) => ({ layer: 'mine', object, message, blocking: false })
  it('removes everything about an object that is gone', () => {
    let c = setTargets(config(), 'mine', ['Gone', 'AI'], { kind: 'direct' })
    c = addRule(c, 'mine', 'gone#1', 'DOMAIN,a.example', 'end')
    c = dropStale(c, problem('Gone', '分类已不存在，改去向没有生效'), false)
    c = dropStale(c, problem('gone#1', '规则段已不存在，规则“DOMAIN,a.example”的改动没有生效'), false)
    expect(mine(c)).toEqual({ categories: [{ op: 'set', name: 'AI', target: { kind: 'direct' } }], sections: [], rules: [] })
  })
  it('removes only the rule that is mentioned', () => {
    let c = removeRule(config(), 'mine', 'a', 'DOMAIN,x.example')
    c = removeRule(c, 'mine', 'a', 'DOMAIN,y.example')
    c = dropStale(c, problem('a', '规则“DOMAIN,x.example”已不存在，不需要再删除'), true)
    expect(mine(c).rules).toEqual([{ op: 'remove', section: 'a', rule: 'DOMAIN,y.example' }])
  })
  it('forgets a lost position but keeps an own section', () => {
    let c = addSection(config(), 'mine', { id: 'own:1', category: 'AI', rules: ['DOMAIN,a.example'], before: 'gone' })
    c = dropStale(c, problem('own:1', '原来的参照位置已不存在，已放到兜底规则之前'), true)
    expect(mine(c).sections).toEqual([{ op: 'add', id: 'own:1', category: 'AI', rules: ['DOMAIN,a.example'] }])
  })
})

it('counts changes between two configurations', () => {
  const a = config()
  expect(changeCount(a, config())).toBe(0)
  let b = setTargets(a, 'mine', ['AI', 'Video'], { kind: 'direct' })
  b = { ...b, defaultLine: '', lines: [{ ...b.lines[0], name: '新名字' }] }
  expect(changeCount(a, b)).toBe(4)
})
