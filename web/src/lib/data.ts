import { QueryClient, useQuery } from '@tanstack/react-query'
import { useCallback, useState } from 'react'
import { toast } from './toast'
import type {
  Config, Draft, DeviceSummary, FeedStatus, GeoStatus, Line, Me, NodeGroup, Settings, Source, SourceDetail, Status, Version, View,
} from './types'

export class ApiError extends Error {
  status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

export const queries = new QueryClient({
  defaultOptions: { queries: { retry: (n, e) => n < 2 && e instanceof ApiError && (e.status === 0 || e.status >= 500), staleTime: 5000 } },
})

/** Strings are sent as they are, everything else as JSON. */
export async function api<T>(method: string, path: string, body?: unknown): Promise<T> {
  let res: Response
  try {
    res = await fetch(`/api${path}`, { method, body: body === undefined || typeof body === 'string' ? body : JSON.stringify(body) })
  } catch {
    throw new ApiError(0, '连不上服务，请检查网络后重试')
  }
  if (res.status === 204) return undefined as T
  const data = await res.json().catch(() => null)
  if (res.ok) return data as T
  if (res.status === 401 && path !== '/login') void queries.invalidateQueries({ queryKey: ['me'] })
  throw new ApiError(res.status, data?.error ?? `请求失败（${res.status}）`)
}

const get = <T>(key: unknown[], path: string, more: { enabled?: boolean; refetchInterval?: number } = {}) =>
  useQuery({ queryKey: key, queryFn: () => api<T>('GET', path), ...more })

export const useMe = () => get<Me>(['me'], '/me')
export const useStatus = () => get<Status>(['status'], '/status', { refetchInterval: 30000 })
export const useSources = () => get<Source[]>(['sources'], '/sources', { refetchInterval: 60000 })
export const useSourceDetail = (id: string) => get<SourceDetail>(['source', id], `/sources/${id}`)
export const useDraft = () => get<Draft>(['draft'], '/draft')
export const usePublished = () => get<Draft>(['published'], '/published')
export const useFeeds = () => get<FeedStatus[]>(['feeds'], '/feeds')
export const useHistory = () => get<Version[]>(['history'], '/history')
export const useSettings = () => get<Settings>(['settings'], '/settings')
export const useGeo = () => get<GeoStatus[]>(['geo'], '/geo')
interface DraftReview { revision: number; stamp: string; devices: DeviceSummary[] }
export const useSummary = (enabled: boolean) => get<DraftReview>(['summary'], '/draft/review', { enabled })
/** Without layers the result of all layers is returned. */
export const useView = (layers?: string[]) =>
  get<View>(['view', layers ?? 'all'], layers ? `/view?layers=${encodeURIComponent(layers.join(','))}` : '/view')
export const useDeviceLink = (id: string) => get<{ path: string }>(['link', id], `/devices/${id}/link`)
export const usePreview = (line: Line) =>
  useQuery({
    queryKey: ['preview', line.sources, line.regions, line.include, line.exclude],
    queryFn: () => api<NodeGroup[]>('POST', '/lines/preview', line),
    placeholderData: (previous) => previous,
    retry: false,
  })

/** Marks everything derived from sources, rules or the draft as outdated. */
export function refresh(...keys: string[]) {
  for (const key of keys.length ? keys : ['sources', 'source', 'status', 'preview', 'summary', 'view', 'rules', 'feeds', 'published', 'history']) {
    void queries.invalidateQueries({ queryKey: [key] })
  }
}

let queue: Promise<unknown> = Promise.resolve()

/** Undoing restores a whole configuration, so it must not take later edits along. */
function undo(revision: number, config: Config) {
  void queue.then(() => {
    if (queries.getQueryData<Draft>(['draft'])?.revision === revision) return void changeDraft(() => config)
    toast({ text: '之后又有新的改动，没有撤销，以免把它们一起撤掉', error: true })
  })
}

/** Saves an edit of the draft. Edits run one after another, each on top of the
 * latest state, and offer to undo when a message is given. */
export function changeDraft(change: (c: Config) => Config, message?: string): Promise<boolean> {
  const run = async () => {
    await queries.cancelQueries({ queryKey: ['draft'] }) // a late answer must not undo the edit
    const before = queries.getQueryData<Draft>(['draft']) ?? (await api<Draft>('GET', '/draft'))
    const config = change(before.config)
    queries.setQueryData(['draft'], { ...before, config })
    try {
      const saved = await api<Draft>('PUT', '/draft', { revision: before.revision, config })
      queries.setQueryData(['draft'], saved)
      refresh('view', 'rules', 'status', 'summary', 'feeds', 'preview')
      if (message) toast({ text: message, action: { label: '撤销', run: () => undo(saved.revision, before.config) } })
      return true
    } catch (e) {
      queries.setQueryData(['draft'], before)
      if (e instanceof ApiError && e.status === 409) {
        await queries.invalidateQueries({ queryKey: ['draft'] })
        refresh()
        toast({ text: '配置已在别处修改，已载入最新内容，请重新操作一次', error: true })
      } else {
        toast({ text: (e as Error).message, error: true })
      }
      return false
    }
  }
  const result = queue.then(run)
  queue = result.catch(() => undefined)
  return result
}

/** Publishes the draft after all pending edits are saved. */
export function publishDraft({ revision, stamp }: DraftReview): Promise<void> {
  const result = queue.then(async () => {
    try {
      const status = await api<Status & { publishedVersion: number }>('POST', '/publish', { revision, stamp })
      if (status.publishedVersion !== status.version) {
        toast({ text: `已发布第 ${status.publishedVersion} 版，当前为第 ${status.version} 版` })
        return
      }
      const failed = status.devices.filter((d) => d.error).map((d) => d.name)
      toast(failed.length ? { text: `已发布，但 ${failed.join('、')} 没有更新，原因见页面顶部`, error: true } : { text: '已发布' })
    } finally {
      await queries.invalidateQueries({ queryKey: ['draft'] })
      refresh()
    }
  })
  queue = result.catch(() => undefined)
  return result
}

/** Runs an action with a busy flag and shows its error. Resolves to success. */
export function useAction<A extends unknown[]>(action: (...args: A) => Promise<unknown>): [(...args: A) => Promise<boolean>, boolean] {
  const [busy, setBusy] = useState(false)
  const run = useCallback(
    async (...args: A) => {
      setBusy(true)
      try {
        await action(...args)
        return true
      } catch (e) {
        toast({ text: (e as Error).message, error: true })
        return false
      } finally {
        setBusy(false)
      }
    },
    [action],
  )
  return [run, busy]
}
