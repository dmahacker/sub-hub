import { renderToStaticMarkup } from 'react-dom/server'
import { expect, it } from 'vitest'
import * as health from './line-health'

const defaults = { url: 'http://example.org/check', interval: 450, tolerance: 30 }

it.each([
  ['节省资源', 300, 5, 50, true], ['均衡', 120, 3, 50, true],
  ['快速恢复', 60, 2, 50, false], ['高可用', 30, 2, 100, false],
] as const)('applies %s as a full snapshot and recognizes it after saving', (name, interval, maxFailedTimes, tolerance, lazy) => {
  const saved = health.chooseHealth(name, defaults)
  expect(saved).toEqual({ url: 'https://www.gstatic.com/generate_204', interval, maxFailedTimes, tolerance, lazy, timeout: 5000, expectedStatus: '204' })
  expect(health.healthName(JSON.parse(JSON.stringify(saved)))).toBe(name)
  expect(health.healthName({ ...saved!, lazy: !lazy })).toBe('自定义')
})

it('takes a custom snapshot from current global values and drops overrides on inherit', () => {
  const custom = health.chooseHealth('自定义', defaults)
  expect(custom).toEqual({ ...defaults, timeout: 5000, lazy: true, maxFailedTimes: 5, expectedStatus: '*' })
  expect(health.chooseHealth('自定义', defaults, custom)).toEqual(custom)
  expect(health.chooseHealth('跟随全局', defaults, custom)).toBeUndefined()
})

it('shows effective values for automatic routing but no tests for manual selection', () => {
  const props = { defaults, onChange: () => {} }
  expect(renderToStaticMarkup(<health.HealthEditor {...props} mode="manual" />)).toBe('')
  const inherited = renderToStaticMarkup(<health.HealthEditor {...props} mode="auto" />)
  expect(inherited).toContain('450 秒')
  expect(inherited).toContain('快速恢复')
  const fallback = renderToStaticMarkup(<health.HealthEditor {...props} mode="fallback" value={health.chooseHealth('快速恢复', defaults)} />)
  expect(fallback).toContain('60 秒')
  expect(fallback).toContain('2 次')
  expect(fallback).toContain('子组')
})
