import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { renderToStaticMarkup } from 'react-dom/server'
import { MemoryRouter } from 'react-router'
import { expect, it, vi } from 'vitest'
import * as aiApi from '../lib/ai-api'
import * as ui from '../ui'
import { workspace, type Run, type Workspace } from '../lib/ai'
import { AI_LAYER } from '../lib/layers'
import * as notifications from '../lib/toast'
import type { Problem, View } from '../lib/types'
import { AIPage } from './ai'
import { RetryRunDialog } from './ai-run'
import { Problems } from './traffic'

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
const render = (page: React.ReactNode, changes?: Partial<Workspace>, entry = '/ai') => {
  const client = new QueryClient()
  client.setQueryData(['ai'], { ...data, ...changes })
  return renderToStaticMarkup(<QueryClientProvider client={client}><MemoryRouter initialEntries={[entry]}>{page}</MemoryRouter></QueryClientProvider>)
}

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
