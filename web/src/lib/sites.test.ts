import { expect, it } from 'vitest'
import { ipRule, parseSites, siteRule } from './sites'

it('finds the site in what people paste', () => {
  expect(parseSites('https://www.Example.com/a?b=1#c\nuser.example.org:8443/x，*.wild.example、.dot.example example.com. www.example.com')).toEqual({
    hosts: ['www.example.com', 'user.example.org', 'wild.example', 'dot.example', 'example.com'], bad: [],
  })
  expect(parseSites('例子.中国').hosts).toEqual(['xn--fsqu00a.xn--fiqs8s'])
  expect(parseSites('hello https:// 你好 a..b')).toEqual({ hosts: [], bad: ['hello', 'https://', '你好', 'a..b'] })
  expect(parseSites('192.0.2.7 http://[2001:db8::1]/x').hosts).toEqual(['192.0.2.7', '[2001:db8::1]'])
})

it('writes rules', () => {
  expect(siteRule('www.example.com')).toBe('DOMAIN-SUFFIX,example.com')
  expect(siteRule('www.example.com', true)).toBe('DOMAIN,www.example.com')
  expect(siteRule('www.com')).toBe('DOMAIN-SUFFIX,www.com')
  expect(siteRule('192.0.2.7')).toBe('IP-CIDR,192.0.2.7/32,no-resolve')
  expect(siteRule('[2001:db8::1]')).toBe('IP-CIDR6,2001:db8::1/128,no-resolve')
  expect(ipRule(' 192.0.2.0/24 ', true)).toBe('IP-CIDR,192.0.2.0/24')
  expect(ipRule('2001:db8::', false)).toBe('IP-CIDR6,2001:db8::/128,no-resolve')
})
