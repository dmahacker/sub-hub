// Mirrors the JSON of internal/model, internal/service and internal/httpapi.

export type TargetKind = 'line' | 'direct' | 'reject' | 'default'
export interface Target { kind: TargetKind; line?: string }

export interface CategoryOp { op: 'add' | 'set' | 'disable'; name: string; target?: Target }
export interface SectionOp {
  op: 'add' | 'disable' | 'move'
  id: string
  category?: string
  url?: string
  rules?: string[]
  before?: string
  after?: string
}
export interface RuleOp { op: 'add' | 'remove'; section: string; position?: 'start' | 'end'; rule: string }
export interface Overlay { categories?: CategoryOp[]; sections?: SectionOp[]; rules?: RuleOp[] }

export interface Feed { url: string; intervalHours: number; useProxy: boolean }
export type LineMode = 'auto' | 'fallback' | 'manual'
export type LineHealth = Config['test'] & {
  timeout: number
  maxFailedTimes: number
  lazy: boolean
  expectedStatus: string
}
export interface Line {
  id: string
  name: string
  color: string
  sources: string[] | null
  regions: string[] | null
  include: string
  exclude: string
  mode: LineMode
  health?: LineHealth
}
export interface Layer { id: string; name: string; feed?: Feed; overlay: Overlay }
export interface Device { id: string; name: string; layers: string[] | null; format: string }
export interface Config {
  base: Feed
  lines: Line[]
  layers: Layer[]
  devices: Device[]
  defaultLine: string
  knownCategories: string[] | null
  test: { url: string; interval: number; tolerance: number }
}
export interface Draft { revision: number; config: Config }

export interface Snapshot { id: number; at: string; nodes: number; userInfo: string; origin: 'fetch' | 'import' }
export interface NodeInfo { name: string; type: string; region: string; server: string }
export interface ParsedNodes { nodes: NodeInfo[]; skipped: { name: string; reason: string }[] }
export interface Source {
  id: string
  kind?: 'node' // one node of the user, described by `node`
  node?: NodeInfo
  name: string
  prefix: string
  url: string
  userAgent: string
  intervalHours: number
  enabled: boolean
  useProxy: boolean
  exclude: string[]
  nodes: number
  current: number
  pending: Snapshot | null
  userInfo: string
  lastSuccess: string
  lastAttempt: string
  lastError: string
}
export interface SourceDetail {
  nodes: NodeInfo[]
  skipped: { name: string; reason: string }[]
  snapshots: Snapshot[]
}

export interface Problem { layer?: string; object: string; message: string; blocking: boolean; change?: Change }
export interface Change { list: 'categories' | 'sections' | 'rules'; index: number; fix: 'remove' | 'place' | 'rule'; rule?: string }
export interface Category { name: string; target: Target; origin?: string; targetFrom?: string; changedBy?: string[]; isNew?: boolean }
export interface Section { id: string; category: string; url: string; origin: string; changedBy: string[]; count: number }
export interface View {
  categories: Category[]
  sections: Section[]
  final: string
  skipped: Record<string, number>
  problems: Problem[]
}
export interface Rule { type: string; value: string; noResolve?: boolean; origin?: string; section: string; also?: string[]; own: boolean; now?: string }
export interface Fate { category: string; target: Target; count: number }
export interface Match {
  host: string
  rule: string
  section?: string
  category: string
  layer?: string
  target: Target
  ipRule?: string
  ipCategory?: string
}

export interface DeviceStatus {
  id: string
  name: string
  ready: boolean
  error: string
  notes: string[]
  at: string
  fetchedAt: string
}
export interface Status { dirty: boolean; revision: number; version: number; devices: DeviceStatus[] }
export interface DeviceSummary {
  device: string
  name: string
  new: boolean
  targets: { category: string; from: string; to: string }[]
  rulesAdded: number
  rulesRemoved: number
  reordered: boolean
  nodesAdded: number
  nodesRemoved: number
  problems: Problem[]
}
export interface FeedStatus {
  url: string
  kind: 'base' | 'overlay' | 'list'
  name: string
  cached: boolean
  current: number
  at: string
  lastAttempt: string
  lastError: string
  history: { id: number; at: string }[]
}
export interface Settings { proxy: string; geoUseProxy: boolean }
export interface GeoStatus { name: string; type: string; at: string; size: number }
export interface Me { configured: boolean; user: string; insecure: boolean }
export interface Version { version: number; at: string }
export interface NodeGroup { source: string; nodes: string[] }
