import { renderToStaticMarkup } from 'react-dom/server'
import { expect, it, vi } from 'vitest'
import { publishDraft } from '../lib/data'
import { HistoryDiff, comparison, historyAction } from './history'
import { toast } from '../lib/toast'

vi.mock('../lib/toast', () => ({ toast: vi.fn() }))

it('compares retained versions in the selected direction and can swap them', () => {
  const versions = [30, 29, 28]
  expect(comparison(versions)).toEqual({ from: 29, to: 30 })
  expect(comparison(versions, 30, 28)).toEqual({ from: 30, to: 28 })
  expect(comparison(versions, 28, 30)).toEqual({ from: 28, to: 30 })
  expect(comparison(versions, 27, 30)).toEqual({ from: 29, to: 30 })
  expect(historyAction(versions, 28, 27)).toEqual({ undo: false, rollback: true })
  expect(historyAction(versions, 30, 29)).toEqual({ undo: true, rollback: false })
})

it('shows old and new values in order, repeated rules and moves', () => {
  const row = { kind: 'remove', path: '规则', before: 'DOMAIN,x.example', after: '' }
  const text = renderToStaticMarkup(<HistoryDiff diff={[row, row, { kind: 'move', path: '规则段', before: '3', after: '1' }]} />)
  expect(text.match(/DOMAIN,x.example/g)).toHaveLength(2)
  expect(text).toContain('移动')
  expect(text.indexOf('3')).toBeLessThan(text.lastIndexOf('1'))
  expect(text).toContain('data-sign="-"')
  expect(text).toContain('data-sign="+"')
  expect(renderToStaticMarkup(<HistoryDiff diff={null} />)).toContain('没有变化')
})

it('sends the displayed manual review instead of fetching a newer draft for confirmation', async () => {
  const request = vi.fn().mockResolvedValue(Response.json({ devices: [] }))
  vi.stubGlobal('fetch', request)
  try {
    await publishDraft({ revision: 17, stamp: 'shown', devices: [] })
    expect(request).toHaveBeenCalledExactlyOnceWith('/api/publish', {
      method: 'POST', body: JSON.stringify({ revision: 17, stamp: 'shown' }),
    })
  } finally {
    vi.unstubAllGlobals()
  }
})

it('shows the original publication receipt without attributing newer failures to it', async () => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(Response.json({
    publishedVersion: 2, version: 3, devices: [{ name: 'newer', error: 'failed' }],
  })))
  try {
    await publishDraft({ revision: 17, stamp: 'shown', devices: [] })
    expect(toast).toHaveBeenLastCalledWith({ text: '已发布第 2 版，当前为第 3 版' })
  } finally {
    vi.unstubAllGlobals()
  }
})
