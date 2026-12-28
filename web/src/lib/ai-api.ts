import { useQuery } from '@tanstack/react-query'
import { workspace, type Workspace } from './ai'
import { api, queries, refresh } from './data'

export const running = (data: Workspace) => data.runs.some((r) => r.status === 'running')

export function useWorkspace() {
  return useQuery({
    queryKey: ['ai'],
    queryFn: async () => workspace(await api('GET', '/ai')),
    staleTime: 0,
    gcTime: 0,
    refetchInterval: ({ state }) => state.data && running(state.data) ? 2000 : 30000,
  })
}

/** Never cache POST bodies, especially keys, bearer tokens and preview stamps. */
export async function aiPost<T = void>(action: string, body: unknown = {}): Promise<T> {
  try {
    return await api<T>('POST', `/ai/${action}`, body)
  } finally {
    if (['layer', 'reset-layer', 'approve', 'approve-manual'].includes(action)) {
      refresh('draft')
      refresh()
    }
    if (!['models', 'test', 'effect', 'preview'].includes(action)) await queries.invalidateQueries({ queryKey: ['ai'] })
  }
}

export const proposalLink = (id: string) => `/ai?proposal=${encodeURIComponent(id)}`
export const runLink = (id: string) => `/ai?run=${encodeURIComponent(id)}`
