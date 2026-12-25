import { expect, it } from 'vitest'
import { changeTotal, flatten, layerChanges, summary } from './changes'
import type { Overlay, View } from './types'

const below: View = {
  categories: [{ name: 'AI', target: { kind: 'default' } }, { name: 'Video', target: { kind: 'direct' } }],
  sections: [
    { id: 'ai#1', category: 'AI', url: 'https://x.example/ai.list', origin: '', changedBy: [], count: 2 },
    { id: 'video#1', category: 'Video', url: '', origin: '', changedBy: [], count: 1 },
  ],
  final: 'Video', skipped: {}, problems: [],
}
const overlay: Overlay = {
  categories: [{ op: 'set', name: 'Video', target: { kind: 'reject' } }, { op: 'add', name: 'Crypto', target: { kind: 'direct' } }],
  sections: [{ op: 'add', id: 'crypto', category: 'Crypto', rules: ['DOMAIN,a.example'] }, { op: 'move', id: 'ai#1', before: 'video#1' }, { op: 'disable', id: 'video#1' }],
  rules: [
    { op: 'add', section: 'crypto', rule: 'DOMAIN,b.example' }, { op: 'remove', section: 'ai#1', rule: 'DOMAIN,c.example' },
    { op: 'add', section: 'gone', rule: 'DOMAIN,d.example' },
  ],
}

it('groups all changes of a layer by category, own ones first', () => {
  const groups = layerChanges(overlay, below, 'l1')
  expect(groups.map((g) => g.name)).toEqual(['Crypto', 'AI', 'Video', ''])
  const [crypto, ai, video, gone] = groups
  expect(crypto).toMatchObject({ added: true, target: { kind: 'direct' } })
  expect(crypto.sections[0]).toMatchObject({ id: 'crypto', own: true, rules: ['DOMAIN,a.example', 'DOMAIN,b.example'], removed: [] })
  expect(ai.sections[0]).toMatchObject({ moved: true, own: false, rules: [], removed: ['DOMAIN,c.example'], url: 'https://x.example/ai.list' })
  expect(video).toMatchObject({ added: false, target: { kind: 'reject' } })
  expect(video.sections[0].disabled).toBe(true)
  expect(gone.sections[0].rules).toEqual(['DOMAIN,d.example'])
})

it('searches rules and names', () => {
  expect(layerChanges(overlay, below, 'l1', 'B.EXAMPLE').flatMap((g) => g.sections.flatMap((s) => s.rules))).toEqual(['DOMAIN,b.example'])
  expect(layerChanges(overlay, below, 'l1', 'crypto')[0].sections[0].rules).toHaveLength(2)
  expect(layerChanges(overlay, below, 'l1', 'nothing')).toEqual([])
})

it('says in words what changed', () => {
  const [crypto, ai, video] = layerChanges(overlay, below, 'l1')
  expect(summary(crypto)).toBe('新建的分类，加入 2 项')
  expect(summary(ai)).toBe('去掉 1 项，调整过先后')
  expect(summary(video)).toBe('换了线路，不用 1 个规则文件')
  expect(flatten(crypto).added).toEqual([{ section: 'crypto', rule: 'DOMAIN,a.example' }, { section: 'crypto', rule: 'DOMAIN,b.example' }])
  expect(flatten(ai).removed).toEqual([{ section: 'ai#1', rule: 'DOMAIN,c.example' }])
  expect(summary({ name: 'X', added: false, disabled: true, sections: [] })).toBe('已删除')
})

it('counts what the list shows', () => {
  expect(changeTotal(overlay, below, 'l1')).toBe(8)
  expect(changeTotal({}, below, 'l1')).toBe(0)
  expect(changeTotal({ sections: [{ op: 'add', id: 'f', category: 'AI', url: 'https://x.example/f.list' }] }, below, 'l1')).toBe(1)
})

it('shows what was added last first', () => {
  const o: Overlay = { sections: [{ op: 'add', id: 'f', category: 'AI', url: 'https://x.example/f.list', rules: ['DOMAIN,old.example'] }, { op: 'add', id: 'one', category: 'AI', rules: ['DOMAIN,one.example'] }, { op: 'add', id: 'two', category: 'AI', rules: ['DOMAIN,two.example'] }] }
  expect(flatten(layerChanges(o, below, 'l1')[0]).added.map((r) => r.section)).toEqual(['two', 'one', 'f'])
})

it('does not call it a change when the line stays the same', () => {
  const set = (name: string, line: string): Overlay => ({ categories: [{ op: 'set', name, target: { kind: 'line', line } }] })
  // AI follows the default line, l1
  expect(layerChanges(set('AI', 'l1'), below, 'l1')).toEqual([])
  expect(changeTotal(set('AI', 'l1'), below, 'l1')).toBe(0)
  expect(summary(layerChanges(set('AI', 'l2'), below, 'l1')[0])).toBe('换了线路')
  expect(changeTotal(set('AI', 'l2'), below, 'l1')).toBe(1)
  expect(layerChanges(set('AI', 'l1'), below, 'l2')).toHaveLength(1)
  expect(layerChanges({ categories: [{ op: 'set', name: 'Video', target: { kind: 'direct' } }] }, below, 'l1')).toEqual([])
  // other changes to the category stay in the list, without a line to go back to
  const [ai] = layerChanges({ ...set('AI', 'l1'), rules: [{ op: 'remove', section: 'ai#1', rule: 'DOMAIN,c.example' }] }, below, 'l1')
  expect(ai.target).toBeUndefined()
  expect(summary(ai)).toBe('去掉 1 项')
  // new categories always have a line, whatever it is
  expect(layerChanges({ categories: [{ op: 'add', name: 'New', target: { kind: 'line', line: 'l1' } }] }, below, 'l1')[0].target).toBeDefined()
  // a category that no longer exists below cannot be compared
  expect(layerChanges(set('Gone', 'l1'), below, 'l1')).toHaveLength(1)
})
