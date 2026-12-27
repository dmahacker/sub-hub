import { date } from './format'

export const statusNames = {
  disabled: '未启用', connecting: '连接中', collecting: '采集中', unauthorized: '鉴权失败', offline: '离线',
  incompatible: '格式不兼容', invalid_page: '分钟数据非法', storage_error: '存储失败',
}
export const identityNames = { latest: '最新', old: '旧版', modified: '存在覆写', unknown: '未识别', switching: '切换期间', path: '路径已核验' }
export const modeNames = { native: '原生分钟', snapshot: '连接快照' }
export const nativeClearHint = '清空后首次成功同步前已封账的分钟不补采'
export type CollectorMode = keyof typeof modeNames
interface Identity { state: keyof typeof identityNames; device: string; config: string }
export interface Instance {
  id: string; name: string; address: string; enabled: boolean; hasSecret: boolean
  mode?: CollectorMode; lastSealedAt?: string | null; lastGap?: string; lastGapAt?: string | null
  status: keyof typeof statusNames; lastSample: string | null; lastCommit: string | null
  identity: Identity & { generatedAt: string | null; latestAt: string | null; checkedAt: string | null; responseTooLarge?: boolean }
}
export interface Collectors { instances: Instance[]; sizeBytes: number; retentionDays: number }

export function gapReason(gap: string) {
  switch (gap) {
    case 'restart': return '内核重启'
    case 'expired': return '超出补采窗口'
    case 'clock': return '时钟跳变'
    case 'boundary': return nativeClearHint
    default: return '原因未知'
  }
}

export function controllerAddress(address: string) {
  const match = /^wss?:\/\/[^\s/@?#\\]+:(\d+)$/i.exec(address.trim())
  return !!match && Number(match[1]) > 0 && URL.canParse(address.trim())
}

interface CollectorInput { name: string; address: string; enabled: boolean; secret: string; mode: CollectorMode }

export function collectorMode(instance?: Instance): CollectorMode {
  return instance ? instance.mode ?? 'snapshot' : 'native'
}

export function collectorRequirements({ mode, enabled, secret }: CollectorInput, instance?: Instance) {
  const validSecret = mode === 'snapshot' || (secret ? !!secret.trim() : !!instance?.hasSecret)
  const mustTest = (!!instance && mode !== collectorMode(instance)) || (enabled && (!instance?.enabled || !!secret))
  return { validSecret, mustTest }
}

export function collectorBodies(form: CollectorInput, id?: string) {
  const endpoint = id ? {} : { address: form.address.trim() }
  const secret = form.secret ? { secret: form.secret } : {}
  return {
    test: { mode: form.mode, ...(id ? { id } : endpoint), ...secret },
    save: { name: form.name.trim(), enabled: form.enabled, mode: form.mode, ...endpoint, ...secret },
  }
}

export const dimensions = {
  provider: '机场', line: '线路', category: '分类', domain: '域名', sourceIP: '设备 IP', node: '节点', rule: '规则',
  outbound: '出站', chain: '策略链', instance: '实例', config: '配置', originSession: '归属段', observedSession: '运行段',
}
export type Dimension = keyof typeof dimensions
export interface Amount { upload: number; download: number }
export interface Coverage { coveredSeconds: number; expectedSeconds: number }
export interface Bucket extends Amount, Coverage { from: string; to: string }
export interface Row extends Amount { key: string; label: string }
export interface Session extends Identity { id: string; instanceId: string; from: string; to: string | null }
export interface Result {
  summary: Record<'total' | 'proxy' | 'direct' | 'unknown', Amount>
  series: Bucket[]; rows: Row[]; totalRows: number
  coverage: Coverage & { unknown: Amount; instances: (Coverage & { id: string })[] }
  conflicts: number; sessions: Session[]; granularity: 'minute' | 'hour' | 'day'; from: string; to: string
}

export const presets = { today: '今天', yesterday: '昨天', week: '最近 7 天', month: '本月' }
type Custom = { from: Date; to: Date }
export type Period = keyof typeof presets | Custom
const pad = (n: number) => String(n).padStart(2, '0')
const localMinute = (t: Date) => `${date(t)}T${pad(t.getHours())}:${pad(t.getMinutes())}`

function timestamp(t: Date) {
  const offset = -t.getTimezoneOffset()
  const minutes = Math.abs(offset)
  return `${localMinute(t)}:00${offset < 0 ? '-' : '+'}${pad(Math.floor(minutes / 60))}:${pad(minutes % 60)}`
}

export function customRange(start: string, end: string): Custom | null {
  const from = new Date(start), to = new Date(end)
  if (localMinute(from) !== start || localMinute(to) !== end || to <= from || +to - +from > 35 * 86400000) return null
  return { from, to }
}

export function timeRange(period: Period, now: Date) {
  const midnight = (day: number) => new Date(now.getFullYear(), now.getMonth(), day)
  const start = period === 'month' ? 1 : now.getDate() - (period === 'week' ? 6 : period === 'yesterday' ? 1 : 0)
  // Advance in absolute minutes so the repeated hour at a DST boundary stays intact.
  const next = new Date((Math.floor(+now / 60000) + 1) * 60000)
  const { from, to } = typeof period === 'object' ? period : {
    from: midnight(start), to: period === 'yesterday' ? midnight(now.getDate()) : next,
  }
  return { from: timestamp(from), to: timestamp(to), timezone: Intl.DateTimeFormat().resolvedOptions().timeZone, current: from <= now && now < to }
}

export interface Filter { dimension: Exclude<Dimension, 'instance'>; key: string; label: string }
export interface View { period: Period; instance: string; groupBy: Dimension; filters: Filter[]; offset: number; pending: Filter[] }
export type Change = { pending: Filter[] } | { offset: number } | {
  period?: Period; instance?: string; groupBy?: Dimension; add?: Filter[]; remove?: Filter; clear?: boolean
}
export const initialView = (instance: string): View => ({ period: 'today', instance, groupBy: 'provider', filters: [], offset: 0, pending: [] })

export function explore(view: View, patch: Change): View {
  if ('pending' in patch || 'offset' in patch) return { ...view, ...patch }
  const { add, remove, clear, ...change } = patch
  const filters = clear ? [] : view.filters.filter(f => f.dimension !== remove?.dimension || f.key !== remove.key)
  for (const item of add ?? []) {
    if (!filters.some(f => f.dimension === item.dimension && f.key === item.key)) filters.push(item)
  }
  return { ...view, ...change, offset: 0, pending: [], filters }
}

export const pageSize = 50
export function queryBody(view: View, now: Date) {
  const { from, to, timezone } = timeRange(view.period, now)
  const filters: Partial<Record<Dimension, string[]>> = {}
  for (const { dimension, key } of view.filters) (filters[dimension] ??= []).push(key)
  return { from, to, timezone, instances: view.instance ? [view.instance] : [], groupBy: view.groupBy, filters, offset: view.offset, limit: pageSize }
}

export const total = (a: Amount) => a.upload + a.download
export function observation(covered: number, amount: number, filtered: boolean, overallUnknown = 0) {
  if (amount) return 'observed'
  if (!covered && !overallUnknown) return 'missing'
  return filtered ? 'unmatched' : 'zero'
}

/** One horizontal step per covered bucket; gaps start a new subpath. */
export function trendPath(series: Bucket[], direction: keyof Amount, peak: number) {
  let path = ''
  series.forEach((bucket, i) => {
    if (!bucket.coveredSeconds) return
    const y = 100 - 100 * bucket[direction] / peak
    path += `${series[i - 1]?.coveredSeconds ? 'V' : `M${i} `}${y}H${i + 1}`
  })
  return path
}
