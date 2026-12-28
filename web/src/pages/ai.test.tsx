import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { renderToStaticMarkup } from 'react-dom/server'
import { MemoryRouter } from 'react-router'
import { expect, it, vi } from 'vitest'
import * as aiApi from '../lib/ai-api'
import * as ui from '../ui'
import { workspace, type Run, type Workspace } from '../lib/ai'
import { readiness } from '../lib/ai-readiness'
import { AI_LAYER } from '../lib/layers'
import * as notifications from '../lib/toast'
import type { Config, Draft, Problem, View } from '../lib/types'
import { AIPage } from './ai'
import { AccessPanel } from './ai-access'
import { RetryRunDialog } from './ai-run'
import { Problems } from './traffic'
import { MineTab } from './mine'
import { Order } from './order'
import { Board } from './board'
import { routes } from './overview'
import { makeEditing } from './editing'
import { MatchOrigin } from './match'
import { ManualCopy } from './manual-copy'

// Render the existing form's confirmation surface without the browser-only portal.
vi.mock(import('../ui'), async (original) => ({
  ...await original(),
  FormDialog: ({ title, description, children, submit, disabled }) => <section>
    <h2>{title}</h2><div>{description}</div>{children}<button disabled={disabled}>{submit}</button>
  </section>,
}))

const scope = { instances: ['lan'], devices: ['phone'], days: 7, allTraffic: false }
const data: Workspace = {
  settings: { enabled: false, mcpEnabled: true, model: 'current-model', scope, baseUrl: '', hasKey: true, schedule: false, time: '03:00', timezone: 'UTC' },
  tokens: [], runs: [], proposals: [], suggestions: [], policy: { version: 0, global: '', lines: {} }, lines: [],
  instances: [{ id: 'lan', name: '家庭' }], devices: [{ id: 'phone', name: '手机' }], layer: false, dirty: false, version: 3,
}
const failed: Run = {
  id: 'failed', kind: 'analysis', status: 'failed', prompt: '检查遗漏的下载流量', answer: '', error: 'AI 运行失败',
  at: '2026-12-28T00:00:00Z', source: 'builtin:old-model',
}
const render = (page: React.ReactNode, changes?: Partial<Workspace>, entry = '/ai', draft?: Draft) => {
  const client = new QueryClient()
  client.setQueryData(['ai'], { ...data, ...changes })
  if (draft) client.setQueryData(['draft'], draft)
  return renderToStaticMarkup(<QueryClientProvider client={client}><MemoryRouter initialEntries={[entry]}>{page}</MemoryRouter></QueryClientProvider>)
}

const catalog = workspace({ ...data, dirty: true, layer: true, devices: [{ id: 'phone', name: '手机', ai: true }, { id: 'pc', name: '电脑', ai: false }],
  lines: [{ id: 'bulk', name: '大流量' }],
  publishedRules: [
    { section: 'ai-rule-a', rule: 'DOMAIN-REGEX,^(?:cdn[0-9]+)\\.example\\.org$', domain: 'example.org', match: 'regex', pattern: 'cdn[0-9]+', line: 'direct', previous: 'bulk', version: 2, proposalId: 'p', source: 'MCP' },
    { section: 'ai-rule-b', rule: 'DOMAIN,files.example.net', domain: 'files.example.net', name: '文档下载', line: 'bulk', version: 3, proposalId: 'gone' },
  ], proposals: [{ id: 'p', version: 2, title: '视频缓存', reason: '只针对下载节点', risk: '', source: 'mcp:opaque', status: 'published', at: '', base: 1, manual: true, changes: [], policyVersion: 1, scope }],
})

it('lists published scopes, not proposals or a dirty draft, and keeps details read-only', () => {
  const html = render(<AIPage />, catalog, '/ai?tab=rules')
  for (const text of ['已发布规则', '只读', '手机', '视频缓存', '正则', 'example.org', 'cdn[0-9]+', '大流量 → 直连', '文档下载', 'files.example.net', '只针对下载节点', '/ai?proposal=p', '查看效果']) expect(html).toContain(text)
  expect(html).not.toMatch(/电脑|ai-rule-[ab]\b|mcp:opaque|proposal=gone|删除|编辑|批准|复制为人工覆盖/)
  const stale = render(<AIPage />, { ...catalog, proposals: [] }, '/ai?tab=rules&rule=ai-rule-a')
  expect(stale).toContain('example.org')
  expect(stale).not.toMatch(/视频缓存|查看效果|files.example.net|proposal=p/)
  expect(render(<AIPage />, {}, '/ai?tab=rules')).toContain('还没有已发布的 AI 规则')
})

it('uses a short heading for historical proposal titles and reserves regex syntax for details', () => {
  const title = '视频缓存：仅将指定节点改为直连'
  const html = render(<AIPage />, { ...catalog, proposals: [{ ...catalog.proposals[0], title }] }, '/ai?tab=rules&rule=ai-rule-a')
  expect(html).toContain('>视频缓存</h3>')
  expect(html).toContain('仅将指定节点改为直连')
  expect(html.split('<details')[0]).not.toContain('cdn[0-9]+')
})

it('filters published rules by line and case-insensitive domain, pattern or proposal', () => {
  for (const q of ['EXAMPLE.ORG', 'cdn[0-9]', '视频']) {
    const html = render(<AIPage />, catalog, `/ai?tab=rules&q=${encodeURIComponent(q)}`)
    expect(html).toContain('example.org')
    expect(html).not.toContain('文档下载')
  }
  expect(render(<AIPage />, catalog, '/ai?tab=rules&line=bulk')).not.toContain('example.org')
  expect(render(<AIPage />, catalog, '/ai?tab=rules&rule=removed')).toContain('当前版本没有这条规则')
})

const answerPage = (answer: string) => render(<AIPage />, {
  runs: [{ ...failed, status: 'completed', error: '', prompt: '**原始问题**', answer }],
})

it('renders only the answer as Markdown inside a focusable reading area', () => {
  const html = answerPage('## 分析\n\n- **经济线路** `DIRECT`\n\n| 线路 | 流量 |\n| --- | --- |\n| 下载 | 1 GB |\n\n```\nMATCH,Proxy\n```')
  for (const text of ['**原始问题**', '<h2>分析</h2>', '<ul>', '<strong>经济线路</strong>', '<code>DIRECT</code>', '<table>', '<td>1 GB</td>', '<pre><code>MATCH,Proxy']) expect(html).toContain(text)
  expect(html).toMatch(/<div class="ai-answer"[^>]*tabindex="0"/i)
  expect(html).toContain('aria-label="AI 回复"')
})

it('does not execute model HTML, load remote images or expose dangerous links', () => {
  const html = answerPage('[文档](https://example.org) [脚本](javascript:alert) ![图示](https://tracker.invalid/pixel)\n\n<script>alert(1)</script>')
  expect(html).toContain('href="https://example.org"')
  expect(html).toContain('图示')
  expect(html).not.toMatch(/<script|<img|tracker\.invalid|href="javascript:/i)
})
it('loads a run deep link without showing unrelated records or treating it as missing while fetching', () => {
  const html = render(<AIPage />, { runs: [failed] }, '/ai?run=pending')
  expect(html).toContain('正在载入')
  expect(html).not.toContain(failed.prompt)
  expect(html).not.toContain('没有找到这次分析')
})
it('allows clearing a lone MCP policy suggestion even without an analysis or proposal', () => {
  expect(render(<AIPage />)).not.toContain('清除记录')
  expect(render(<AIPage />, { suggestions: [{ version: 0, global: '下载优先直连', lines: {} }] })).toContain('清除记录')
})

it('offers two in-place access paths without an active source and keeps existing run links readable', () => {
  const html = render(<AIPage />, { runs: [failed] }, '/ai?run=failed')
  for (const text of ['接入内置 AI', '接入 MCP', '原分析', failed.prompt]) expect(html).toContain(text)
  expect(html).not.toContain('内置 AI 尚未启用')
  expect(html).not.toContain('开始分析')
})

it('prioritizes MCP device permissions, proposals and suggestions without suggesting a web chat', () => {
  const html = render(<AIPage />, {
    tokens: [{ id: 'token', name: '家用客户端', scope, write: false }],
    suggestions: [{ version: 0, global: '策略初稿', lines: {} }],
  })
  for (const text of ['MCP · 家用客户端', '流量权限', '提交权限', 'AI 规则', '未知', '只读', '新建令牌', '待审提案', '策略草案']) expect(html).toContain(text)
  expect(html).not.toMatch(/分析条件|开始分析|发送对话|内置 AI 尚未启用|启用手机/)
})

it('names device actions and distinguishes live, pending, and unavailable bindings', () => {
  const state = { revision: 5, devices: [{ ...data.devices[0], ai: false }], tokens: [{ id: 't', name: '客户端', scope, write: true }] }
  const device = { ...data.devices[0], format: 'mihomo', layers: null }
  const draft: Draft = { revision: 5, config: {
    base: { url: '', intervalHours: 24, useProxy: false }, defaultLine: '', knownCategories: null,
    lines: [], layers: [], devices: [device], test: { url: '', interval: 300, tolerance: 50 },
  } }
  expect(render(<AIPage />, state, '/ai', draft)).toContain('启用手机的 AI 规则')
  const staged = { ...draft, config: { ...draft.config, layers: [{ id: AI_LAYER, name: 'AI', overlay: {} }], devices: [{ ...device, layers: [AI_LAYER] }] } }
  const pending = render(<AIPage />, { ...state, dirty: true }, '/ai', staged)
  for (const text of ['未启用', '待启用', '查看改动并发布']) expect(pending).toContain(text)
  expect(pending).not.toContain('启用手机的 AI 规则')
  const legacy = render(<AIPage />, { ...state, devices: data.devices }, '/ai', draft)
  expect(legacy).toContain('未知')
  expect(legacy).not.toContain('启用手机的 AI 规则')
})

it('does not promote built-in analysis without any device or traffic grant', () => {
  const html = render(<AIPage />, { settings: { ...data.settings, enabled: true, scope: { ...scope, devices: [] } } })
  expect(html).toContain('调整授权')
  expect(html).not.toContain('开始分析')
})

it('keeps whole-instance visibility without offering a routing analysis or a failed analysis retry', () => {
  const settings = { ...data.settings, enabled: true, scope: { ...scope, allTraffic: true, devices: [] } }
  const html = render(<AIPage />, { settings, runs: [failed] })
  expect(html).toContain('仅可查整实例流量')
  expect(html).toContain('调整授权')
  expect(html).not.toContain('开始分析')
  expect(html).not.toMatch(/<button(?![^>]*disabled)[^>]*>重新运行/)
  expect(render(<AIPage />, { settings: { ...settings, scope } })).toContain('开始分析')
})

const aiGroup = 'AI-123-src-456'
const aiRule = 'DOMAIN-REGEX,^(?:cdn[0-9]+)\\.example\\.org$'
const config: Config = {
  base: { url: '', intervalHours: 24, useProxy: false }, defaultLine: '', knownCategories: null,
  devices: [], lines: [], test: { url: '', interval: 300, tolerance: 50 },
  layers: [{ id: AI_LAYER, name: 'AI', overlay: {
    categories: [{ op: 'add', name: aiGroup, target: { kind: 'direct' } }],
    sections: [{ op: 'add', id: 'ai-rule-a', category: aiGroup, rules: [aiRule] }],
  } }],
}

it('separates AI management but keeps readable matches and order, including AI-only configs', () => {
  const v: View = { final: 'final', problems: [], skipped: {},
    categories: [aiGroup, 'AI-自建', 'final'].map((name, i) => ({ name, origin: i ? '' : AI_LAYER, target: { kind: 'direct' } })),
    sections: [aiGroup, 'AI-自建'].map((category, i) => ({ category, id: i ? 'other' : 'ai-rule-a', origin: i ? '' : AI_LAYER, changedBy: [], count: 1, url: '' })),
  }
  const e = makeEditing(config, v)
  const onlyAI = routes({ ...v, categories: [v.categories[0], { name: 'final', target: { kind: 'reject' } }] }, config)
  expect(onlyAI.find((r) => r.key === 'direct')?.stations).toEqual([])
  const board = render(<Board v={v} e={e} show={aiGroup} />)
  expect(board).toContain('AI-自建')
  expect(board).not.toContain(aiGroup)
  const mine = render(<MineTab c={config} />, {}, `/traffic?tab=mine&layer=${AI_LAYER}&open=${aiGroup}`)
  expect(mine).toContain('/ai?tab=rules')
  expect(mine).not.toContain(aiGroup)
  const order = render(<Order v={v} e={e} />)
  expect(order).toContain('example.org')
  expect(order.indexOf('example.org')).toBeLessThan(order.indexOf('AI-自建'))
  expect(order).not.toMatch(/AI-123|拖动 example.org/)
  expect(order).toContain('AI · 只读')
  const match = render(<MatchOrigin m={{ host: 'cdn1.example.org', rule: aiRule, category: aiGroup, section: 'ai-rule-a', layer: AI_LAYER, target: { kind: 'direct' } }} />)
  expect(match).toContain('/ai?tab=rules&amp;rule=ai-rule-a')
  expect(match).toContain('example.org')
  expect(match).not.toContain(aiGroup)
})

it('only offers manual copies that leave the AI suffix anchor intact', () => {
  const copy = (rule: string) => render(<ManualCopy c={config} section="ai-rule-a" rule={rule} />)
  expect(copy('DOMAIN,cdn.example.org')).toContain('>复制为人工覆盖</button>')
  expect(copy('DOMAIN-SUFFIX,example.org')).not.toContain('>复制为人工覆盖</button>')
})

it('collapses inactive access forms and shows device grants on active token cards', () => {
  const tokens = [{ id: 'token', name: '客户端', scope, write: false }]
  const closed = render(<AIPage />, { tokens, settings: { ...data.settings, mcpEnabled: false } }, '/ai?tab=access')
  expect(closed).not.toMatch(/API Key|模型服务地址|新建令牌|每天自动分析|客户端名称/)
  const open = render(<AIPage />, { tokens }, '/ai?tab=access')
  for (const text of ['手机', '流量权限', '提交权限', '新建令牌', '撤销']) expect(open).toContain(text)
  expect(open).not.toContain('API Key')
})

it('keeps existing MCP tokens visible and revocable without re-enabling access', () => {
  const tokens = [{ id: 'old-id', name: '旧客户端', scope, write: false }]
  const html = render(<AIPage />, { tokens, settings: { ...data.settings, mcpEnabled: false } }, '/ai?tab=access')
  expect(html).toContain('aria-label="撤销 旧客户端"')
  for (const text of ['old-id', '只读', '流量权限', '提交权限']) expect(html).toContain(text)
  expect(html).not.toMatch(/新建令牌|签发令牌|Streamable HTTP/)
})

it('blocks dismissal and duplicate requests until the one-time token replaces the form', async () => {
  const close = vi.fn()
  const form = vi.spyOn(ui, 'FormDialog')
  const post = vi.spyOn(aiApi, 'aiPost').mockResolvedValue({ token: 'one-time' })
  try {
    render(<AccessPanel data={data} target="token" close={close} />)
    const { onSubmit, onClose } = form.mock.lastCall![0]
    const pending = onSubmit()
    onClose()
    expect(close).not.toHaveBeenCalled()
    await expect(onSubmit()).resolves.toBe(false)
    await expect(pending).resolves.toBe(false)
    expect(post).toHaveBeenCalledOnce()
    onClose()
    expect(close).not.toHaveBeenCalled()
  } finally {
    vi.restoreAllMocks()
  }
})

it('allows closing the issuance dialog again after a failed request', async () => {
  const close = vi.fn()
  const form = vi.spyOn(ui, 'FormDialog')
  vi.spyOn(aiApi, 'aiPost').mockRejectedValue(new Error('签发失败'))
  vi.spyOn(notifications, 'toast').mockImplementation(() => {})
  try {
    render(<AccessPanel data={data} target="token" close={close} />)
    const { onSubmit, onClose } = form.mock.lastCall![0]
    await expect(onSubmit()).resolves.toBe(false)
    onClose()
    expect(close).toHaveBeenCalledOnce()
  } finally {
    vi.restoreAllMocks()
  }
})

it.each(['grant', 'token'] as const)('focuses the first uncovered enabled device, not an earlier unchecked device (%s)', (target) => {
  const current = { ...data, layer: true, settings: { ...data.settings, enabled: true },
    tokens: [{ id: 't', name: '客户端', scope, write: true }], devices: [
      { id: 'off', name: '未启用', ai: false }, { id: 'phone', name: '手机', ai: true },
      { id: 'tablet', name: '平板', ai: true }, { id: 'pc', name: '电脑', ai: true },
    ] }
  const { uncovered } = readiness(current, target === 'grant' ? 'builtin' : 't')
  vi.spyOn(ui, 'Dialog').mockImplementation(({ children }) => <section>{children}</section>)
  try {
    const html = render(<AccessPanel data={current} target={target} focusDevice={uncovered[0].id} close={() => {}} />)
    expect(html.match(/autofocus=""/gi)).toHaveLength(1)
    const focused = html.split('</label>').find((label) => /<input[^>]*autofocus=""/i.test(label))
    expect(focused).toContain('平板')
    expect(focused).not.toContain('checked=""')
  } finally {
    vi.restoreAllMocks()
  }
})

it('shows missing policy fields before completed ones and compares suggestions per item', () => {
  const html = render(<AIPage />, {
    lines: [{ id: 'l1', name: '主力' }, { id: 'l2', name: '备用' }],
    policy: { version: 1, global: '原策略', lines: { l1: '视频' } },
    suggestions: [{ version: 1, global: '新策略', lines: { l1: '下载', l2: '会议' } }],
  }, '/ai?tab=policy')
  for (const text of ['2/3', '补全缺项', '备用 · l2', '主力 · l1', '会议', '载入并编辑']) expect(html).toContain(text)
  expect(html.indexOf('备用 · l2')).toBeLessThan(html.indexOf('主力 · l1'))
  expect(html.indexOf('会议')).toBeLessThan(html.indexOf('主力 · l1'))
  expect(html).not.toContain('让内置 AI 推断')
})

it('keeps old failed runs readable and offers to rerun only failed runs', () => {
  const settings = { ...data.settings, enabled: true }
  const html = render(<AIPage />, { settings, runs: [failed] })
  for (const text of [failed.prompt, failed.error, '未记录运行步骤', '重新运行']) expect(html).toContain(text)
  expect(html).not.toContain('Token')
  expect(html).not.toContain('确认重新运行')
  for (const status of ['completed', 'cancelled', 'interrupted', 'running']) {
    const other = render(<AIPage />, { settings, runs: [{ ...failed, status }] })
    expect(other).not.toContain('重新运行')
  }
  const disabled = render(<AIPage />, { runs: [failed] })
  expect(disabled).toMatch(/<button[^>]*disabled=""[^>]*>重新运行<\/button>/)
  const busy = render(<AIPage />, { settings, runs: [failed, { ...failed, id: 'running', status: 'running' }] })
  expect(busy).toMatch(/<button[^>]*disabled=""[^>]*>重新运行<\/button>/)
})


it('summarizes and orders traced model and tool attempts, including partial usage', () => {
  const run: Run = { ...failed, durationMs: 727, steps: [
    { index: 3, kind: 'model', name: 'model', status: 'failed', error: '模型服务请求过多（HTTP 429）', durationMs: 16, promptTokens: 2 },
    { index: 1, kind: 'model', name: 'model', status: 'completed', at: failed.at, durationMs: 71, input: '消息 2 条', promptTokens: 0, completionTokens: 8, totalTokens: 8 },
    { index: 2, kind: 'tool', name: 'query_traffic', status: 'recoverable', input: 'groupBy=line', output: '返回 2 行', error: '请缩小查询范围' },
  ] }
  const html = render(<AIPage />, { runs: [run] }, '/ai?run=failed')
  for (const text of ['模型 2 次', '工具 1 次', '耗时 727 ms', '运行步骤', '查询流量', '可纠正', '模型服务请求过多（HTTP 429）', '耗时 71 ms', '输入摘要', '消息 2 条', '输出摘要', '返回 2 行', '请缩小查询范围', '输入 2', '输出 8（部分）', '合计 8（部分）', '由模型服务报告']) expect(html).toContain(text)
  expect(html).toContain('<details')
  expect(html.toLowerCase()).toContain(`datetime="${failed.at.toLowerCase()}"`)
  expect(html.indexOf('消息 2 条')).toBeLessThan(html.indexOf('查询流量', html.indexOf('<details')))
  expect(html.indexOf('查询流量')).toBeLessThan(html.indexOf('模型服务请求过多（HTTP 429）', html.indexOf('<details')))
  expect(html).not.toContain('undefined')
  expect(html).not.toContain('Invalid Date')
})

it('updates the running stage without inventing timing or usage and recognizes terminal step states', () => {
  const run: Run = { ...failed, error: '', status: 'running', steps: [
    { index: 1, kind: 'model', status: 'completed' },
    { index: 2, kind: 'tool', name: 'list_versions', status: 'running', durationMs: 0 },
  ] }
  const html = render(<AIPage />, { runs: [run] })
  expect(html).toContain('正在执行：查看发布版本')
  expect(html).toContain('暂无已报告的 Token 用量')
  expect(html).not.toContain('耗时')
  expect(html).not.toContain('输入 0')
  const polling = render(<AIPage />, { runs: [{ ...run, steps: undefined }] })
  expect(polling).toContain('正在运行，等待步骤记录')
  const stopped = render(<AIPage />, { runs: [{ ...run, status: 'cancelled', steps: [
    { index: 1, kind: 'model', status: 'interrupted' },
    { index: 2, kind: 'tool', name: 'list_versions', status: 'cancelled' },
  ] }] })
  expect(stopped).toContain('已中断')
  expect(stopped).toContain('已取消')
  expect(stopped).not.toContain('正在执行：')
  expect(stopped).not.toContain('重新运行')
  const partial = render(<AIPage />, { runs: [{ ...run, status: 'failed' }] })
  expect(partial).toContain('状态未知')
  expect(partial.slice(partial.indexOf('<details'))).not.toContain('运行中')
})

it('accepts null step lists and does not expose unrecognized diagnostic names or statuses', () => {
  const legacy = workspace({ ...data, runs: [{ ...failed, steps: null }] })
  expect(render(<AIPage />, legacy)).toContain('未记录运行步骤')
  const unknown = render(<AIPage />, { runs: [{ ...failed, steps: [{
    index: 1, kind: 'tool', name: 'private-tool-name', status: 'private-state', input: 'private-input', error: 'private-error',
  }] }] })
  expect(unknown).toContain('工具调用')
  expect(unknown).toContain('状态未知')
  expect(unknown).not.toContain('private-')
})

it('shows the exact original prompt and context, then posts only the existing run inputs on confirmation', async () => {
  const run = { ...failed, kind: 'chat', prompt: '  保留原始提示词\n  ', previous: 'earlier', proposal: 'origin', scope: { ...scope, days: 35 } }
  const current = { ...data, settings: { ...data.settings, enabled: true }, runs: [run] }
  const load = vi.fn().mockResolvedValue(current)
  const onStarted = vi.fn()
  const post = vi.spyOn(aiApi, 'aiPost').mockResolvedValue({ id: 'new-run' })
  const form = vi.spyOn(ui, 'FormDialog')
  try {
    const html = render(<RetryRunDialog data={current} run={run} load={load} close={() => {}} onStarted={onStarted} />)
    for (const text of ['确认重新运行', '保留原始提示词', '上一轮', '/ai?run=earlier', '原提案', '/ai?proposal=origin', 'current-model', '近 7 天', '家庭', '手机', '可能产生费用', '新任务']) expect(html).toContain(text)
    expect(html).not.toContain('old-model')
    expect(html).not.toContain('近 35 天')
    expect(load).not.toHaveBeenCalled()
    expect(post).not.toHaveBeenCalled()
    const { onSubmit, disabled } = form.mock.calls[0][0]
    expect(disabled).toBeFalsy()
    await expect(onSubmit()).resolves.toBe(true)
    expect(load).toHaveBeenCalledOnce()
    expect(onStarted).toHaveBeenCalledExactlyOnceWith('new-run')
    expect(post).toHaveBeenCalledExactlyOnceWith('run', {
      kind: 'chat', prompt: run.prompt, previous: 'earlier', proposal: 'origin',
    })
  } finally {
    vi.restoreAllMocks()
  }
})

it('does not post if the run disappeared, stopped being eligible, or current authorization/model changed before confirmation', async () => {
  const current = { ...data, settings: { ...data.settings, enabled: true }, runs: [failed] }
  const post = vi.spyOn(aiApi, 'aiPost')
  const form = vi.spyOn(ui, 'FormDialog')
  const toast = vi.spyOn(notifications, 'toast').mockImplementation(() => {})
  try {
    for (const fresh of [
      { ...current, runs: [] },
      { ...current, runs: [{ ...failed, status: 'cancelled' }] },
      { ...current, runs: [failed, { ...failed, id: 'other', status: 'running' }] },
      { ...current, runs: [{ ...failed, prompt: '已变更' }] },
      { ...current, settings: { ...current.settings, enabled: false } },
      { ...current, settings: { ...current.settings, model: 'different-model' } },
      { ...current, settings: { ...current.settings, scope: { ...scope, days: 1 } } },
    ]) {
      render(<RetryRunDialog data={current} run={failed} load={async () => fresh} close={() => {}} onStarted={() => {}} />)
      await expect(form.mock.lastCall![0].onSubmit()).resolves.toBe(false)
    }
    expect(post).not.toHaveBeenCalled()
    expect(toast).toHaveBeenCalledWith({ text: expect.stringContaining('请核对最新内容'), error: true })
  } finally {
    vi.restoreAllMocks()
  }
})

it('warns about stale AI references without offering to clean them up', () => {
  const stale: Problem = { layer: AI_LAYER, object: 'ai-rule', message: '参照段已不存在', blocking: false, change: { list: 'sections', index: 0, fix: 'place' } }
  const problems = (...problems: Problem[]) => render(<Problems v={{ problems } as View} />)
  const ai = problems(stale)
  expect(ai).toContain('参照段已不存在')
  expect(ai).toContain('只读')
  expect(ai).toContain('/ai?tab=access')
  expect(ai).toContain('清空专用层')
  expect(ai).toContain('人工发布')
  expect(ai).not.toContain('>清理<')
  const both = problems(stale, { ...stale, layer: 'mine', message: '人工规则失效' })
  expect(both).toContain('参照段已不存在')
  expect(both).toContain('人工规则失效')
  expect(both).toContain('1 处改动')
  expect(both).toContain('>清理<')
})
