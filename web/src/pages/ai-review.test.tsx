import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { renderToStaticMarkup } from 'react-dom/server'
import { MemoryRouter } from 'react-router'
import { expect, it } from 'vitest'
import type { Preview, Proposal, Workspace } from '../lib/ai'
import { PreviewDetails, Proposals } from './ai-review'

const data = {
  devices: [{ id: 'phone', name: '手机' }, { id: 'tv', name: '电视' }],
  instances: [{ id: 'lan', name: '家庭' }, { id: 'wan', name: '上游' }],
  lines: [{ id: 'line-1', name: '高速' }],
} as Workspace
const route = { device: 'phone', domain: 'a.example', before: 'line-1', after: 'direct', uncertain: true, bytes: 1024 }
const preview: Preview = {
  stamp: 'private-stamp', manual: true, devices: ['phone', 'tv'], diff: ['- DOMAIN,a.example', '+ DOMAIN,b.example'],
  warnings: ['观测到的线路：高速', '<img src="https://example.invalid">'], coverage: '近 7 天', truncated: true, unknownBytes: 1024,
  routes: [{ ...route, instance: 'lan' }, { ...route, instance: 'wan' }],
}

it('separates the server diff and observed warnings from simulation and preserves instance attribution', () => {
  const html = renderToStaticMarkup(<PreviewDetails data={data} preview={preview} instances={['lan', 'wan']} kind="修改手写规则" />)
  for (const text of ['手写规则', '手机', '电视', '家庭', '上游', '高速', '直连', '观测到的线路', '不确定', '1.0 KB', '已截断']) expect(html).toContain(text)
  expect(html).toContain('- DOMAIN,a.example')
  expect(html).toContain('+ DOMAIN,b.example')
  expect(html).not.toContain('已归因改道</span>')
  expect(html).toMatch(/<details><summary>[^<]*规则与位置[^<]*<\/summary>.*\+ DOMAIN,b.example/)
  expect(html).not.toContain('<img')
  expect(html).not.toContain(preview.stamp)
})

it('allows inspection without inventing observations for null slices', () => {
  const html = renderToStaticMarkup(<PreviewDetails data={data} preview={{ ...preview, devices: null, warnings: null, routes: null, diff: null }} instances={[]} />)
  expect(html).toContain('没有可展示的路径样本')
  expect(html).not.toContain('家庭')
})

it('uses proposal scope, not returned routes or workspace choices, to decide whether unknown bytes can be totaled', () => {
  const result = { ...preview, routes: [{ ...route, instance: 'lan', uncertain: false }], warnings: ['wan 未知 2048 字节'], unknownBytes: 0 }
  const multi = renderToStaticMarkup(<PreviewDetails data={data} preview={result} instances={['lan', 'wan']} kind="修改手写规则" />)
  expect(multi).not.toContain('无法判断')
  expect(multi).toContain('wan 未知 2048 字节')
  expect(multi).toContain('已归因改道')
  const single = renderToStaticMarkup(<PreviewDetails data={data} preview={{ ...result, unknownBytes: 2048 }} instances={['wan']} kind="修改手写规则" />)
  expect(single).toContain('无法判断 2.0 KB')
})

it('shows a static destination change without attributing zero traffic to it', () => {
  const result = { ...preview, routes: [{ ...route, instance: '', uncertain: false, bytes: 0 }], unknownBytes: 0, coverage: '仅静态模拟，无可用统计' }
  const html = renderToStaticMarkup(<PreviewDetails data={data} preview={result} instances={['lan']} kind="修改手写规则" />)
  expect(html).toContain('直连')
  expect(html).toContain('仅静态模拟')
  expect(html).not.toContain('0 B')
  expect(html).not.toContain('已归因改道</span>')
})

const dynamic: Proposal = {
  id: 'download', title: '下载', manual: true, at: '2026-12-28T00:00:00Z', reason: '慢', risk: '注意范围', source: 'client',
  status: 'pending', base: 1, policyVersion: 1, scope: { days: 7, allTraffic: false, devices: ['phone'], instances: ['lan'] },
  changes: [{ action: 'set', match: 'regex', domain: 'example.com', pattern: 'cdn[0-9]+', line: 'direct' }],
}
const renderProposal = (p: Proposal, settings = { ...data.settings, enabled: false }) => {
  const client = new QueryClient()
  client.setQueryData(['status'], { version: 1, revision: 2, dirty: false })
  const state = { ...data, version: 1, revision: 2, policy: { ...data.policy, version: 1 }, proposals: [p], settings, runs: [] }
  return renderToStaticMarkup(<QueryClientProvider client={client}><MemoryRouter><Proposals data={state} id={p.id} /></MemoryRouter></QueryClientProvider>)
}
const visible = (html: string) => html.replace(/<\/summary>.*?<\/details>/gs, '').replace(/<[^>]+>/g, '')

it('counts only attributed reroutes, not historical matches, for legacy previews with mixed observations', () => {
  const changed = { ...route, uncertain: false, instance: 'lan' }
  const unchanged = { ...route, domain: 'b.example', after: route.before, uncertain: false, bytes: 0 }
  const warnings = ['实际观测 lan / phone / a.example → line-1：1024 字节', '实际观测 lan / phone / b.example → line-1：512 字节']
  const result = { ...preview, warnings, routes: [changed, unchanged, { ...changed, instance: 'wan' }] }
  const html = renderToStaticMarkup(<PreviewDetails data={data} preview={result} instances={['lan', 'wan']} />)
  for (const text of warnings) expect(html).toContain(text)
  expect(visible(html)).not.toContain('历史匹配域名')
  expect(visible(html)).toContain('已归因改道域名 · 1')
})

it('shows a single dynamic scope and target without selection, fictional origin or handwritten wording, including history', () => {
  for (const status of ['pending', 'published']) {
    const html = renderProposal({ ...dynamic, status })
    expect(html).not.toMatch(/全选|checkbox|手写规则|高速|预览所选/)
    for (const text of ['动态规则', 'example.com', '正则', '含未来匹配主机', '直连', '注意范围']) expect(visible(html)).toContain(text)
    expect(html).toContain('cdn[0-9]+')
  }
  const manual = renderProposal({ ...dynamic, changes: [{ action: 'manual_move', section: 'old' }] })
  expect(manual).toContain('修改手写规则')
  expect(manual).not.toContain('动态规则')
})

it('starts multiple changes unselected with explicit preview', () => {
  const html = renderProposal({ ...dynamic, manual: false, changes: ['a', 'b'].map((domain) => ({ action: 'remove', domain })) })
  expect(html.match(/type="checkbox"/g)).toHaveLength(2)
  expect(html).not.toMatch(/checked=""|取消全选/)
  expect(html).toContain('全选')
  expect(html).toMatch(/<button[^>]*disabled=""[^>]*>.*预览所选改动/)
})

it('does not display a dynamic origin with no historical samples, even when truncated', () => {
  const result = { ...preview, warnings: null, matchedDomains: 0, routes: null, unknownBytes: 0 }
  const html = renderToStaticMarkup(<PreviewDetails data={data} preview={result} instances={['lan']} kind="动态规则" />)
  expect(visible(html)).toContain('样本已截断')
  expect(visible(html)).toContain('无历史匹配样本')
  expect(html).not.toMatch(/高速|已归因改道|手写规则|→/)
})

it('does not offer to rerun a proposal analysis with only a whole-instance traffic grant', () => {
  const settings = { ...data.settings, enabled: true, scope: { ...dynamic.scope, devices: [], allTraffic: true } }
  expect(renderProposal(dynamic, settings)).not.toContain('要求重新分析')
  expect(renderProposal(dynamic, { ...settings, scope: dynamic.scope })).toContain('要求重新分析')
})

it('groups by device and both destinations, separates shadowed paths, counts observed domains once and keeps uncertainty visible', () => {
  const row = { ...route, uncertain: false }
  const result = { ...preview, matchedDomains: 3, warnings: null, routes: [
    { ...row, instance: 'lan' }, { ...row, instance: 'wan' }, { ...row, device: 'tv' },
    { ...route, before: 'slow', domain: 'b.example', bytes: 0 },
    { ...row, after: 'line-1', domain: 'c.example', shadowed: true, bytes: 0 },
  ] }
  const html = renderToStaticMarkup(<PreviewDetails data={data} preview={result} instances={['lan', 'wan']} kind="动态规则" />)
  expect(html.match(/class="ai-path"/g)).toHaveLength(4)
  expect(html.match(/class="ai-impact/g)).toHaveLength(2)
  for (const text of ['历史匹配域名 · 3', '样本已截断', '不确定', '已遮挡', '高速 → 直连', 'slow → 直连']) expect(visible(html)).toContain(text)
  for (const text of ['a.example', 'b.example', 'c.example', '家庭', '上游']) expect(html).toContain(text)
})

it('keeps old or unverified dynamic matches separate from attributed reroutes on the same path', () => {
  const changed = { ...route, uncertain: false, instance: 'lan' }
  const result = { ...preview, matchedDomains: 2, routes: [changed, { ...changed, domain: 'old.example', bytes: 0 }] }
  const html = renderToStaticMarkup(<PreviewDetails data={data} preview={result} instances={['lan']} kind="动态规则" />)
  expect(html.match(/class="ai-path"/g)).toHaveLength(2)
  for (const text of ['历史匹配域名 · 2', '已归因改道', '仅静态模拟']) expect(visible(html)).toContain(text)
  expect(html).toMatch(/仅静态模拟.*old.example/)
})

it('groups conflicts by kind, device, original rule and line, preserving details and unrelated legacy warnings', () => {
  const conflict = { kind: 'priority', device: 'phone', rule: 'DOMAIN-SUFFIX,example.com', line: 'line-1', detail: '冲突一' }
  const conflicts = [conflict, { ...conflict, uncertain: true, detail: '冲突二' }, { ...conflict, device: 'tv', detail: '电视冲突' }, { ...conflict, line: 'direct', detail: '直连冲突' },
    { ...conflict, kind: 'other', detail: '其他冲突' }, { ...conflict, rule: 'DOMAIN,other.example', detail: '其他规则' }]
  const result = { ...preview, conflicts, warnings: ['冲突一', '旧版警告'] }
  const html = renderToStaticMarkup(<PreviewDetails data={data} preview={result} instances={['lan']} kind="动态规则" />)
  expect(html.match(/<summary>优先级冲突/g)).toHaveLength(5)
  expect(html).toMatch(/优先级冲突 · 2.*冲突一.*冲突二/)
  for (const row of conflicts) expect(html.split(row.detail)).toHaveLength(2)
  expect(visible(html)).toContain('旧版警告')
  expect(visible(html)).toContain('可能命中')
})

it('keeps numerous observation lines inspectable without burying risks, or inventing priority conflicts for manual edits', () => {
  const warnings = ['实际观测 lan / phone / a.example → direct：20 字节', '实际观测 lan / tv / a.example → fast：10 字节', '未知来源，需核对']
  const conflicts = [{ kind: 'manual_move', device: 'phone', line: 'direct', rule: 'DOMAIN,a.example', detail: '原规则：段顺序 2 → 1' }]
  const html = renderToStaticMarkup(<PreviewDetails data={data} preview={{ ...preview, conflicts, warnings }} instances={['lan']} kind="修改手写规则" />)
  for (const text of warnings) expect(html).toContain(text)
  expect(visible(html)).not.toContain('实际观测 lan')
  expect(visible(html)).toContain('未知来源，需核对')
  expect(visible(html)).not.toMatch(/历史匹配域名|已归因改道域名/)
  expect(html).not.toContain('优先级冲突')
  expect(html).toContain('原规则：段顺序 2 → 1')
})

it('keeps rule positions in disclosure, and distinguishes an exact priority change from editing handwritten content', () => {
  const moving = renderProposal({ ...dynamic, changes: [{ action: 'manual_move', section: 'old-position', before: 'new-position' }] })
  expect(visible(moving)).not.toContain('old-position')
  expect(moving).toContain('old-position')
  const exact = renderProposal({ ...dynamic, changes: [{ action: 'set', domain: 'cdn.example', line: 'direct' }] })
  expect(exact).toContain('涉及手写规则优先级')
  expect(exact).not.toContain('修改手写规则')
  const details = renderToStaticMarkup(<PreviewDetails data={data} preview={preview} instances={['lan']} kind="涉及手写规则优先级" />)
  expect(details).toContain('涉及手写规则优先级 · 规则与位置')
})
