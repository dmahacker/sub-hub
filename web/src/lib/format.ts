import type { Config, Layer, Target } from './types'

export const REGIONS: Record<string, string> = {
  HK: '香港', TW: '台湾', JP: '日本', SG: '新加坡', US: '美国', KR: '韩国', OTHER: '其他',
}
export const MODES = { auto: '自动选最快', fallback: '按顺序备用', manual: '手动选' } as const
export const COLORS = ['sage', 'clay', 'blue', 'ochre', 'mauve', 'teal', 'rose', 'slate']

/** Hides emoji for display only; names sent to devices keep them. */
export function plain(name: string): string {
  const text = name.replace(/[\p{Extended_Pictographic}\p{Regional_Indicator}\u{FE0F}\u{200D}\u{20E3}]/gu, '').trim()
  return text || name
}

/** Go writes missing times as year 1. */
export function hasTime(iso: string | undefined): iso is string {
  return !!iso && !iso.startsWith('0001-')
}

export function ago(iso: string | undefined, now = new Date()): string {
  if (!hasTime(iso)) return '从未'
  const t = new Date(iso)
  const seconds = (now.getTime() - t.getTime()) / 1000
  if (seconds < 60) return '刚刚'
  if (seconds < 3600) return `${Math.floor(seconds / 60)} 分钟前`
  const midnight = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()
  const days = Math.round((midnight(now) - midnight(t)) / 86400000)
  const clock = `${String(t.getHours()).padStart(2, '0')}:${String(t.getMinutes()).padStart(2, '0')}`
  if (days === 0) return `今天 ${clock}`
  if (days === 1) return `昨天 ${clock}`
  return days < 60 ? `${days} 天前` : date(t)
}

export function date(t: Date): string {
  return `${t.getFullYear()}-${String(t.getMonth() + 1).padStart(2, '0')}-${String(t.getDate()).padStart(2, '0')}`
}

export function fullTime(iso: string | undefined): string {
  return hasTime(iso) ? new Date(iso).toLocaleString('zh-CN') : ''
}

export function bytes(n: number): string {
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024
    i++
  }
  return `${n >= 100 || i === 0 ? Math.round(n) : n.toFixed(1)} ${units[i]}`
}

/** Reads a subscription-userinfo header. */
export function traffic(info: string): { left?: string; share?: number; expires?: string } {
  const get = (key: string) => {
    const m = new RegExp(`(?:^|[;\\s])${key}=(\\d+)`, 'i').exec(info)
    return m ? Number(m[1]) : undefined
  }
  const total = get('total')
  const used = (get('upload') ?? 0) + (get('download') ?? 0)
  const expire = get('expire')
  return {
    left: total ? bytes(Math.max(0, total - used)) : undefined,
    share: total ? Math.min(1, used / total) : undefined,
    expires: expire ? date(new Date(expire * 1000)) : undefined,
  }
}

export function interval(hours: number): string {
  if (!hours) return '仅手动'
  if (hours === 24) return '每天'
  return hours % 24 === 0 ? `每 ${hours / 24} 天` : `每 ${hours} 小时`
}

/** Makes targets comparable: following the default line is the same as choosing it. */
export const routeId = (t: Target, defaultLine: string) => (t.kind === 'line' ? t.line : t.kind === 'default' ? defaultLine : t.kind)

export function targetLabel(t: Target, c: Config): { text: string; color?: string } {
  if (t.kind === 'direct') return { text: '直连' }
  if (t.kind === 'reject') return { text: '拦截' }
  const line = c.lines.find((l) => l.id === (t.kind === 'default' ? c.defaultLine : t.line))
  if (!line) return { text: t.kind === 'default' ? '还没有线路' : '线路不存在' }
  return { text: line.name, color: line.color }
}

export function sectionName(id: string, url?: string): string {
  if (id.startsWith('inline:')) return id.slice(7).replace(/#\d+$/, '')
  const link = url || (id.includes('://') ? id.replace(/#\d+$/, '') : '')
  if (!link) return id.startsWith('own:') ? '自己写的规则' : id
  const last = link.split('/').pop() || link
  try {
    return decodeURIComponent(last)
  } catch {
    return last
  }
}

/** Sections written in a layer have an identifier instead of a file name. */
export function sectionTitle(s: { id: string; url?: string }): string {
  return s.url || s.id.startsWith('inline:') || s.id.includes('://') ? sectionName(s.id, s.url) : '自己写的规则'
}

export interface RuleParts { type: string; value: string; noResolve?: boolean }

export const ruleText = (r: RuleParts) => `${r.type},${r.value}${r.noResolve ? ',no-resolve' : ''}`

export function ruleParts(text: string): RuleParts {
  const [first, ...rest] = text.split(',')
  const type = first.trim().toUpperCase()
  if (type === 'DOMAIN-REGEX') return { type, value: rest.join(',') }
  return { type, value: rest[0]?.trim() ?? '', noResolve: rest.slice(1).some((x) => x.trim() === 'no-resolve') }
}

export function layerName(id: string | undefined, layers: Layer[]): string {
  return id ? (layers.find((l) => l.id === id)?.name ?? '已删除的层') : '规则库'
}

/** crypto.randomUUID is missing on plain HTTP pages. */
export function newId(prefix = ''): string {
  const b = crypto.getRandomValues(new Uint8Array(6))
  return prefix + Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('')
}

/** The clipboard API is missing on plain HTTP pages as well. */
export async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    const el = document.createElement('textarea')
    el.value = text
    el.style.position = 'fixed'
    el.style.opacity = '0'
    document.body.append(el)
    el.select()
    const ok = document.execCommand('copy')
    el.remove()
    return ok
  }
}
