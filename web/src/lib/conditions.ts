// What traffic can be told apart by, in the words of the page.
import { ruleParts } from './format'
import { ipRule, parseSites, siteRule } from './sites'

export type Kind = 'site' | 'keyword' | 'ip' | 'port' | 'app' | 'country'
export interface Condition { kind: Kind; text: string; exact: boolean; resolve: boolean }

export const KINDS: Record<Kind, string> = { site: '网站', keyword: '域名关键词', ip: 'IP 地址', port: '端口', app: '程序', country: '国家或地区' }
export const PORTS: [string, string][] = [['80', '网页'], ['443', '加密网页'], ['22', 'SSH'], ['3389', '远程桌面'], ['25', '发邮件'], ['853', '加密 DNS']]
export const COUNTRIES: Record<string, string> = {
  CN: '中国大陆', HK: '中国香港', TW: '中国台湾', MO: '中国澳门', JP: '日本', KR: '韩国', SG: '新加坡', US: '美国', CA: '加拿大', GB: '英国', DE: '德国', FR: '法国',
  NL: '荷兰', CH: '瑞士', IT: '意大利', ES: '西班牙', SE: '瑞典', RU: '俄罗斯', UA: '乌克兰', TR: '土耳其', IN: '印度', ID: '印度尼西亚', MY: '马来西亚', TH: '泰国',
  VN: '越南', PH: '菲律宾', AU: '澳大利亚', NZ: '新西兰', BR: '巴西', AR: '阿根廷', MX: '墨西哥', ZA: '南非', AE: '阿联酋', IL: '以色列',
}

export const condition = (kind: Kind, text = ''): Condition => ({ kind, text, exact: false, resolve: false })

const words = (text: string) => [...new Set(text.split(/[\s,，、;；]+/).filter(Boolean))]

/** The rules for a condition, and the parts that make no sense. */
export function conditionRules(d: Condition): { rules: string[]; bad: string[] } {
  if (d.kind === 'site') {
    const { hosts, bad } = parseSites(d.text)
    return { rules: [...new Set(hosts.map((h) => siteRule(h, d.exact)))], bad }
  }
  if (d.kind === 'app') { // names may contain spaces
    const names = [...new Set(d.text.split(/[\n,，、;；]+/).map((x) => x.trim()).filter(Boolean))]
    return { rules: names.map((x) => `PROCESS-NAME,${x}`), bad: [] }
  }
  const list = words(d.text)
  const valid: Record<Exclude<Kind, 'site' | 'app'>, (s: string) => boolean> = {
    keyword: (s) => !s.includes('/'),
    ip: isRange,
    port: (s) => /^\d+(-\d+)?$/.test(s) && s.split('-').every((x) => Number(x) > 0 && Number(x) <= 65535) && (!s.includes('-') || Number(s.split('-')[0]) <= Number(s.split('-')[1])),
    country: (s) => /^[A-Za-z]{2}$/.test(s),
  }
  const check = valid[d.kind]
  const good = list.filter(check)
  const bad = list.filter((x) => !check(x))
  if (d.kind === 'port') return { rules: good.length ? [`DST-PORT,${good.join('/')}`] : [], bad }
  if (d.kind === 'ip') return { rules: good.map((x) => ipRule(x, d.resolve)), bad }
  return { rules: good.map((x) => (d.kind === 'keyword' ? `DOMAIN-KEYWORD,${x.toLowerCase()}` : `GEOIP,${x.toUpperCase()}`)), bad }
}

function isRange(s: string): boolean {
  const [ip, mask, more] = s.split('/')
  const six = ip.includes(':')
  if (more !== undefined || (mask !== undefined && (!/^\d+$/.test(mask) || Number(mask) > (six ? 128 : 32)))) return false
  if (!six) return /^\d+(\.\d+){3}$/.test(ip) && ip.split('.').every((x) => Number(x) <= 255 && String(Number(x)) === x)
  try {
    return !!new URL(`http://[${ip}]`)
  } catch {
    return false
  }
}

/** The reverse, for editing. Rules the page has no form for give nothing. */
export function conditionOf(rule: string): Condition | undefined {
  const { type, value, noResolve } = ruleParts(rule)
  switch (type) {
    case 'DOMAIN-SUFFIX': return condition('site', value)
    case 'DOMAIN': return { ...condition('site', value), exact: true }
    case 'DOMAIN-KEYWORD': return condition('keyword', value)
    case 'IP-CIDR': case 'IP-CIDR6': return { ...condition('ip', value), resolve: !noResolve }
    case 'DST-PORT': return condition('port', value.replaceAll('/', ' '))
    case 'PROCESS-NAME': return condition('app', value)
    case 'GEOIP': return condition('country', value.toUpperCase())
  }
}

/** A rule as people would say it. */
export function describeRule(rule: string): { text: string; note?: string } {
  const { type, value } = ruleParts(rule)
  switch (type) {
    case 'DOMAIN-SUFFIX': return { text: value }
    case 'DOMAIN': return { text: value, note: '仅这个地址' }
    case 'DOMAIN-KEYWORD': return { text: value, note: '域名里带这个词' }
    case 'DOMAIN-REGEX': return { text: value, note: '正则' }
    case 'IP-CIDR': case 'IP-CIDR6': return { text: value.replace(/\/(32|128)$/, ''), note: 'IP' }
    case 'SRC-IP-CIDR': return { text: value, note: '来自这些设备' }
    case 'IP-ASN': return { text: `AS${value}`, note: '网络运营商' }
    case 'DST-PORT': return { text: value.replaceAll('/', '、'), note: '端口' }
    case 'SRC-PORT': return { text: value.replaceAll('/', '、'), note: '本地端口' }
    case 'PROCESS-NAME': return { text: value, note: '程序' }
    case 'GEOIP': return { text: COUNTRIES[value.toUpperCase()] ?? value, note: '国家或地区' }
    case 'GEOSITE': return { text: value, note: '网站合集' }
  }
  return { text: value, note: type }
}

/** A name for a category that holds just these rules. */
export function nameFor(rules: string[]): string {
  if (!rules.length) return ''
  const { text, note } = describeRule(rules[0])
  const first = ['端口', '程序', 'IP'].includes(note ?? '') ? `${note} ${text}` : text
  return rules.length > 1 ? `${first} 等 ${rules.length} 项` : first
}
