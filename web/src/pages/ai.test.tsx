import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { renderToStaticMarkup } from 'react-dom/server'
import { MemoryRouter } from 'react-router'
import { expect, it } from 'vitest'
import type { Policy } from '../lib/ai'
import { AI_LAYER } from '../lib/layers'
import type { Problem, View } from '../lib/types'
import { AIPage } from './ai'
import { Problems } from './traffic'

function render(page: React.ReactNode, suggestions: Policy[] = []) {
  const client = new QueryClient()
  client.setQueryData(['ai'], {
    settings: { enabled: false, mcpEnabled: true }, tokens: [], runs: [], proposals: [], suggestions,
    policy: { version: 0, global: '', lines: {} }, lines: [],
  })
  return renderToStaticMarkup(<QueryClientProvider client={client}><MemoryRouter>{page}</MemoryRouter></QueryClientProvider>)
}

it('allows clearing a lone MCP policy suggestion even without an analysis or proposal', () => {
  expect(render(<AIPage />)).not.toContain('清除记录')
  expect(render(<AIPage />, [{ version: 0, global: '下载优先直连', lines: {} }])).toContain('清除记录')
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
