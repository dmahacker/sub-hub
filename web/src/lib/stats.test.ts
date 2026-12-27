import { describe, expect, it } from 'vitest'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { CollectorStatus } from '../pages/collectors'
import { StatsResults } from '../pages/stats'
import {
  collectorBodies, controllerAddress, customRange, explore, initialView, observation, queryBody, timeRange, trendPath, type Bucket, type Instance, type Result,
} from './stats'

const now = new Date(2026, 2, 9, 0, 4, 59)

describe('local calendar ranges', () => {
  it('sends minute boundaries with the offset at each end, not a fixed 24 hours', () => {
    const yesterday = timeRange('yesterday', now)
    expect(yesterday.from).toMatch(/^2026-03-08T00:00:00[+-]\d\d:\d\d$/)
    expect(yesterday.to).toMatch(/^2026-03-09T00:00:00[+-]\d\d:\d\d$/)
    expect(Date.parse(yesterday.from)).toBe(new Date(2026, 2, 8).getTime())
    expect(Date.parse(yesterday.to)).toBe(new Date(2026, 2, 9).getTime())
    expect(yesterday.timezone).toBe(Intl.DateTimeFormat().resolvedOptions().timeZone)
    expect(yesterday.current).toBe(false)
  })

  it('includes today in the week, ends at the next minute and rolls month/year', () => {
    expect(timeRange('week', now).from).toMatch(/^2026-03-03T00:00:00/)
    expect(timeRange('month', now).from).toMatch(/^2026-03-01T00:00:00/)
    expect(timeRange('today', now).to).toMatch(/^2026-03-09T00:05:00/)
    const yearEnd = timeRange('today', new Date(2026, 11, 31, 23, 59, 1))
    expect(yearEnd.to).toMatch(/^2027-01-01T00:00:00/)
    expect(yearEnd.current).toBe(true)
  })

  it('validates custom minutes before querying and uses an exclusive end', () => {
    expect(customRange('', '2026-03-09T00:05')).toBeNull()
    expect(customRange('2026-03-09T00:05', '2026-03-09T00:05')).toBeNull()
    expect(customRange('2026-01-01T00:00', '2026-03-09T00:05')).toBeNull()
    const range = customRange('2026-03-09T00:01', '2026-03-09T00:05')!
    expect(timeRange(range, now).current).toBe(true)
    expect(timeRange(range, new Date(2026, 2, 9, 0, 5)).current).toBe(false)
  })
})

describe('exploring observed bytes', () => {
  const start = { ...initialView(''), period: customRange('2026-03-08T03:05', '2026-03-09T00:04')!, offset: 50 }
  const airport = { dimension: 'provider', key: 'v:a', label: '机场 A' } as const
  const line = { dimension: 'line', key: 'v:premium', label: '高质量' } as const

  it('preserves the time, uses opaque keys and resets paging on each change', () => {
    const first = explore(start, { add: [airport] })
    expect(first.offset).toBe(0)
    const second = explore({ ...first, offset: 50 }, { groupBy: 'line' })
    expect(second.offset).toBe(0)
    const view = explore(second, { add: [line, { ...line, key: 'missing' }, airport] })
    const request = queryBody(view, now)
    expect(request).toEqual({ ...queryBody(start, now), groupBy: 'line', offset: 0, filters: { provider: ['v:a'], line: ['v:premium', 'missing'] } })
    expect(request).not.toHaveProperty('current')
    const undo = explore({ ...view, offset: 50 }, { remove: airport })
    expect(undo.offset).toBe(0)
    expect(queryBody(undo, now).filters).toEqual({ line: ['v:premium', 'missing'] })
    expect(explore(undo, { clear: true }).filters).toEqual([])
    expect(explore(start, { period: 'today' }).offset).toBe(0)
  })

  it('keeps pending choices across pages without filtering until applied, then resets them', () => {
    const other = { ...airport, key: 'v:b', label: '机场 B' }
    const first = explore(initialView('home'), { pending: [airport] })
    const next = explore(first, { offset: 50 })
    expect(next.pending).toEqual([airport])
    expect(queryBody(next, now)).toEqual(queryBody({ ...initialView('home'), offset: 50 }, now))
    const both = explore(next, { pending: [...next.pending, other] })
    expect(both.offset).toBe(50)
    const back = explore(both, { offset: 0 })
    expect(back.pending).toEqual([airport, other])
    const zero = { upload: 0, download: 0 }
    const result: Result = {
      from: now.toISOString(), to: new Date(+now + 60000).toISOString(), granularity: 'minute',
      rows: [{ ...airport, ...zero, upload: 1 }], totalRows: 51, conflicts: 0, sessions: [], series: [],
      coverage: { coveredSeconds: 60, expectedSeconds: 60, unknown: zero, instances: [] },
      summary: { total: { ...zero, upload: 51 }, proxy: { ...zero, upload: 51 }, direct: zero, unknown: zero },
    }
    const html = renderToStaticMarkup(createElement(StatsResults, { result, view: back, instances: [offline], change: () => {} }))
    expect(html).toContain('筛选所选 2 项')
    expect(html).toMatch(/<input[^>]*checked=""/)
    expect(explore(both, { pending: [] })).toEqual({ ...initialView('home'), offset: 50 })
    const applied = explore(both, { add: both.pending })
    expect(queryBody(applied, now)).toMatchObject({ filters: { provider: ['v:a', 'v:b'] }, offset: 0 })
    expect(applied.pending).toEqual([])
    expect(explore(both, { groupBy: 'domain' }).pending).toEqual([])
    expect(explore(both, { period: 'week' }).pending).toEqual([])
    expect(explore(both, { instance: '' }).pending).toEqual([])
    expect(explore(both, { clear: true }).pending).toEqual([])
  })

  it('keeps configuration, attribution and observation separate, even for equal IDs', () => {
    const view = explore(start, { add: [
      { dimension: 'config', key: 'A', label: '配置 A' },
      { dimension: 'originSession', key: 'A', label: '来自 A' },
      { dimension: 'observedSession', key: 'B', label: '运行 B' },
    ] })
    expect(queryBody(view, now).filters).toEqual({ config: ['A'], originSession: ['A'], observedSession: ['B'] })
    expect(queryBody(view, now).instances).toEqual([])
    const one = explore(start, { instance: 'home' })
    expect(queryBody(one, now)).toMatchObject({ instances: ['home'], filters: {}, offset: 0 })
  })

  it('distinguishes no coverage from zero traffic and no match', () => {
    expect(observation(0, 0, false)).toBe('missing')
    expect(observation(20, 0, false)).toBe('zero')
    expect(observation(20, 0, true)).toBe('unmatched')
    expect(observation(20, 50, true)).toBe('observed')
  })

  it('leaves gaps between covered buckets, including real zeroes and partial coverage', () => {
    const zero: Bucket = { from: '', to: '', upload: 0, download: 0, coveredSeconds: 60, expectedSeconds: 60 }
    const gap = { ...zero, coveredSeconds: 0 }
    const part = { ...zero, coveredSeconds: 3, download: 10 }
    expect(trendPath([gap], 'download', 10)).toBe('')
    expect(trendPath([zero, gap, part], 'download', 10)).toBe('M0 100H1M2 0H3')
    expect(trendPath([zero, part], 'upload', 10)).toBe('M0 100H1V100H2')
  })
})

it('omits blank secrets and tests stored controllers only by ID, never a replacement address', () => {
  const form = { address: 'ws://router:9090', name: 'home', enabled: true, secret: '' }
  expect(collectorBodies(form, 'one')).toEqual({ test: { id: 'one' }, save: { name: 'home', enabled: true } })
  expect(collectorBodies({ ...form, secret: 'new' }, 'one').test).toEqual({ id: 'one', secret: 'new' })
  expect(collectorBodies({ ...form, secret: 'new' })).toEqual({ test: { address: form.address, secret: 'new' }, save: { ...form, secret: 'new' } })
})

it('only accepts an explicit ws(s) host and port, with no path or credentials', () => {
  for (const address of ['ws://router:9090', 'wss://router.example:443', 'ws://[::1]:80']) expect(controllerAddress(address)).toBe(true)
  for (const address of ['ws://router', 'https://router:9090', 'ws://user@router:9090', 'ws://router:9090/path',
    'ws://router:9090?token=1', 'ws://router:70000', 'wss://router:0', 'ws://router:9090#abc']) expect(controllerAddress(address)).toBe(false)
})

const offline: Instance = {
  id: 'home', name: '家庭路由器', address: 'ws://router:9090', status: 'offline', enabled: true, hasSecret: true,
  lastSample: now.toISOString(), lastCommit: now.toISOString(),
  identity: { state: 'old', config: 'A', device: '客厅', generatedAt: null, latestAt: null, checkedAt: now.toISOString() },
}

it('labels offline identity as a past check, not the current subscription', () => {
  const html = renderToStaticMarkup(createElement(CollectorStatus, { instance: offline }))
  expect(html).toContain('离线')
  expect(html).toContain('上次识别')
  expect(html).toContain('客厅')
  expect(html).toContain('旧版')
  expect(html).not.toContain('运行中订阅')
})

it('distinguishes oversized identity responses from an unmarked subscription while collecting', () => {
  const instance: Instance = {
    ...offline, status: 'collecting',
    identity: { ...offline.identity, state: 'unknown', config: '', device: '', responseTooLarge: true },
  }
  const render = () => renderToStaticMarkup(createElement(CollectorStatus, { instance }))
  expect(render()).toContain('采集中')
  expect(render()).toContain('订阅识别响应超过 32 MiB 上限')
  delete instance.identity.responseTooLarge
  expect(render()).not.toContain('32 MiB')
})

it('renders historical coverage, distinct empty states, sessions and pre-pagination shares', () => {
  const zero = { upload: 0, download: 0 }
  const from = now.toISOString(), to = new Date(+now + 60000).toISOString()
  const result: Result = {
    from, to, granularity: 'minute', rows: [], totalRows: 0, conflicts: 0, sessions: [], series: [],
    coverage: { coveredSeconds: 0, expectedSeconds: 60, unknown: zero, instances: [] },
    summary: { total: zero, proxy: zero, direct: zero, unknown: zero },
  }
  const view = initialView(offline.id)
  const render = () => renderToStaticMarkup(createElement(StatsResults, { result, view, instances: [offline], change: () => {} }))
  expect(render()).toContain('没有采集数据')
  expect(render()).not.toContain('观测总量')
  result.coverage.expectedSeconds = 0
  expect(render()).toContain('整体覆盖 暂无数据')
  result.coverage.expectedSeconds = 60000
  result.coverage.coveredSeconds = 1
  expect(render()).toContain('整体覆盖 &lt;0.1%')
  result.coverage.coveredSeconds = 59999
  expect(render()).toContain('整体覆盖 &gt;99.9%')
  result.coverage.expectedSeconds = 60
  result.coverage.coveredSeconds = 45
  expect(render()).toContain('观测流量为零')
  view.filters.push({ dimension: 'config', key: 'A', label: 'A' })
  expect(render()).toContain('没有匹配')
  result.summary.total = { upload: 10, download: 90 }
  result.rows = [{ key: 'opaque', label: '机场 A', upload: 5, download: 20 }]
  result.totalRows = 51
  result.sessions = [{ ...offline.identity, id: 'one', instanceId: 'home', from, to }]
  const html = render()
  for (const label of ['运行段', '归属段', '客厅', '旧版', '匹配量', '75%', '机场 A', '25%', '下一页']) expect(html).toContain(label)
})

it('distinguishes special traffic rows from identically named providers by key', () => {
  const zero = { upload: 0, download: 0 }
  const rows = [
    { key: ':direct', label: '直连' }, { key: ':own', label: '自建节点' },
    { key: ':missing', label: '未识别' }, { key: 'v:直连', label: '直连' },
  ].map(row => ({ ...row, upload: 1, download: 0 }))
  const result: Result = {
    from: now.toISOString(), to: new Date(+now + 60000).toISOString(), granularity: 'minute',
    rows, totalRows: 4, conflicts: 0, sessions: [], series: [],
    coverage: { coveredSeconds: 60, expectedSeconds: 60, unknown: zero, instances: [] },
    summary: { total: { ...zero, upload: 4 }, proxy: { ...zero, upload: 3 }, direct: rows[0], unknown: zero },
  }
  const view = initialView(offline.id)
  const html = renderToStaticMarkup(createElement(StatsResults, { result, view, instances: [offline], change: () => {} }))
  const body = html.split('<tbody>')[1].split('</tbody>')[0]
  expect(body.match(/data-color="[^"]+"/g)).toEqual(['data-color="sage"', 'data-color="blue"', 'data-color="slate"'])
  expect(body).toContain('aria-label="选择直连"')
  expect(body).toContain('aria-label="选择直连（机场）"')
  expect(body).toContain('>直连（机场）</button>')
  const add = rows.slice(0, 2).map(row => ({ ...row, dimension: 'provider' as const }))
  expect(queryBody(explore(view, { add }), now).filters).toEqual({ provider: [':direct', ':own'] })
})

it('shows boundary bytes even without covered time, but leaves the trend blank', () => {
  const from = '2026-03-09T00:04:00+08:00', to = '2026-03-09T00:05:00+08:00'
  const amount = { upload: 3, download: 17 }, zero = { upload: 0, download: 0 }
  const coverage = { coveredSeconds: 0, expectedSeconds: 60 }
  const result: Result = {
    from, to, granularity: 'minute', rows: [], totalRows: 0, conflicts: 0, sessions: [],
    series: [{ ...coverage, ...amount, from, to }], coverage: { ...coverage, unknown: amount, instances: [] },
    summary: { total: amount, proxy: zero, direct: zero, unknown: amount },
  }
  const view = initialView(offline.id)
  const render = () => renderToStaticMarkup(createElement(StatsResults, { result, view, instances: [offline], change: () => {} }))
  expect(observation(0, 20, false)).toBe('observed')
  const html = render()
  expect(html).toContain('观测总量</h3><strong>20 B')
  expect(html).toContain('整体覆盖 0%')
  expect(html).toContain('未归因 20 B')
  expect(html).toContain('分钟边界')
  expect(html).not.toContain('没有采集数据')
  expect(trendPath(result.series, 'download', 17)).toBe('')
  view.filters.push({ dimension: 'domain', key: 'missing', label: '无域名' })
  expect(render()).toContain('匹配量</h3><strong>20 B')
  result.summary = { ...result.summary, total: zero, unknown: zero }
  result.series = [{ ...result.series[0], ...zero }]
  expect(render()).toContain('未归因 20 B')
  expect(render()).toContain('没有匹配')
})
