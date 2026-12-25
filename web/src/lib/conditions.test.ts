import { expect, it } from 'vitest'
import { condition, conditionOf, conditionRules, describeRule, nameFor, type Kind } from './conditions'

const rules = (kind: Kind, text: string) => conditionRules(condition(kind, text))

it('turns input into rules', () => {
  expect(rules('site', 'https://www.example.com/a example.com')).toEqual({ rules: ['DOMAIN-SUFFIX,example.com'], bad: [] })
  expect(rules('port', '80 443，8000-9000 x 99999 9-1')).toEqual({ rules: ['DST-PORT,80/443/8000-9000'], bad: ['x', '99999', '9-1'] })
  expect(rules('ip', '192.0.2.1 192.0.2.0/24 300.1.1.1 1.2.3.4/99 2001:db8::/32 zz:')).toEqual({
    rules: ['IP-CIDR,192.0.2.1/32,no-resolve', 'IP-CIDR,192.0.2.0/24,no-resolve', 'IP-CIDR6,2001:db8::/32,no-resolve'], bad: ['300.1.1.1', '1.2.3.4/99', 'zz:'],
  })
  expect(rules('app', 'Google Chrome\nsteam.exe').rules).toEqual(['PROCESS-NAME,Google Chrome', 'PROCESS-NAME,steam.exe'])
  expect(rules('country', 'jp').rules).toEqual(['GEOIP,JP'])
})

it('edits what it wrote', () => {
  for (const rule of ['DOMAIN-SUFFIX,a.example', 'DOMAIN,www.a.example', 'DOMAIN-KEYWORD,abc', 'IP-CIDR,192.0.2.0/24', 'IP-CIDR6,2001:db8::/32,no-resolve', 'DST-PORT,80/443', 'PROCESS-NAME,a b', 'GEOIP,JP']) {
    expect(conditionRules(conditionOf(rule)!)).toEqual({ rules: [rule], bad: [] })
  }
  expect(conditionOf('DOMAIN-REGEX,^a')).toBeUndefined()
})

it('uses plain words', () => {
  expect(describeRule('GEOIP,CN')).toEqual({ text: '中国大陆', note: '国家或地区' })
  expect(nameFor(['DOMAIN-SUFFIX,a.example', 'DOMAIN-SUFFIX,b.example'])).toBe('a.example 等 2 项')
  expect(nameFor(['DST-PORT,80/443'])).toBe('端口 80、443')
})
