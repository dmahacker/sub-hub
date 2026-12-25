import { ruleParts, ruleText } from './format'
import { describe, expect, it } from 'vitest'
import { ago, interval, plain, sectionName, traffic } from './format'

it('hides emoji but never the whole name', () => {
  expect(plain('Ⓜ️ 微软Bing')).toBe('微软Bing')
  expect(plain('🇭🇰 香港 01')).toBe('香港 01')
  expect(plain('🎯')).toBe('🎯')
})

describe('ago', () => {
  const now = new Date(2026, 11, 25, 13, 0)
  const at = (...a: [number, number, number, number, number]) => ago(new Date(...a).toISOString(), now)
  it('uses calendar days', () => {
    expect(at(2026, 11, 25, 12, 48)).toBe('12 分钟前')
    expect(at(2026, 11, 25, 9, 5)).toBe('今天 09:05')
    expect(at(2026, 11, 24, 23, 0)).toBe('昨天 23:00')
    expect(at(2026, 11, 13, 23, 0)).toBe('12 天前')
  })
  it('knows the empty time of Go', () => expect(ago('0001-01-01T00:00:00Z', now)).toBe('从未'))
})

it('reads traffic information', () => {
  const gb = 1024 ** 3
  expect(traffic(`upload=${gb}; download=${gb}; total=${10 * gb}; expire=0`)).toEqual({ left: '8.0 GB', share: 0.2, expires: undefined })
  expect(traffic('')).toEqual({ left: undefined, share: undefined, expires: undefined })
})

it('names intervals and sections', () => {
  expect([0, 12, 24, 72].map(interval)).toEqual(['仅手动', '每 12 小时', '每天', '每 3 天'])
  expect(sectionName('https://x.example.com/a/OpenAi.list#2')).toBe('OpenAi.list')
  expect(sectionName('inline:GEOIP,CN#1')).toBe('GEOIP,CN')
  expect(sectionName('https://x.example.com/100%.list#1')).toBe('100%.list')
  expect(sectionName('own:abc')).toBe('自己写的规则')
})

it('takes rules apart and puts them together', () => {
  for (const text of ['DOMAIN,a.example', 'IP-CIDR,192.0.2.0/24,no-resolve', 'DOMAIN-REGEX,^a{1,2}$']) expect(ruleText(ruleParts(text))).toBe(text)
})
