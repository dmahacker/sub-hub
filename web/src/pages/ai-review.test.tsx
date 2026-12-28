import { renderToStaticMarkup } from 'react-dom/server'
import { expect, it } from 'vitest'
import type { Preview, Workspace } from '../lib/ai'
import { PreviewDetails } from './ai-review'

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
  const html = renderToStaticMarkup(<PreviewDetails data={data} preview={preview} manual />)
  for (const text of ['手写规则', '手机', '电视', '家庭', '上游', '高速', '直连', '观测到的线路', '不确定', '1.0 KB', '已截断']) expect(html).toContain(text)
  expect(html).toContain('- DOMAIN,a.example')
  expect(html).toContain('+ DOMAIN,b.example')
  expect(html).not.toContain('预计改道</span>')
  expect(html.indexOf('+ DOMAIN,b.example')).toBeLessThan(html.indexOf('模拟去向'))
  expect(html).not.toContain('<img')
  expect(html).not.toContain(preview.stamp)
})

it('allows inspection without inventing observations for null slices', () => {
  const html = renderToStaticMarkup(<PreviewDetails data={data} preview={{ ...preview, devices: null, warnings: null, routes: null, diff: null }} manual={false} />)
  expect(html).toContain('没有可展示的路径样本')
  expect(html).not.toContain('家庭')
})
