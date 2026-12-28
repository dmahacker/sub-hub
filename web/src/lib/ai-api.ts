import { useQuery } from '@tanstack/react-query'
import { workspace, type Workspace } from './ai'
import { editBinding, readiness } from './ai-readiness'
import { api, changeDraft, queries, refresh } from './data'
import type { Draft, Status } from './types'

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

export async function stageBindings(data: Workspace, draft: Draft | undefined, devices: string[]) {
  const changed = new Error('配置或草稿已变化，请核对最新内容')
  try {
    if (!draft || !readiness(data, '', draft).canEdit || !devices.length || devices.some((id) => !data.devices.some((d) => d.id === id))) throw changed
    const current = await api<Status>('GET', '/status')
    if (current.dirty || current.version !== data.version || current.revision !== draft.revision) throw changed
    if (!data.layer) {
      await aiPost('layer', { devices, revision: draft.revision })
      return true
    }
    if (devices.length !== 1) throw changed
    return await changeDraft((config) => {
      // A queued local edit may have replaced the draft since the click.
      if (queries.getQueryData<Draft>(['draft'])?.revision !== draft.revision) throw changed
      return editBinding(data, { config, revision: draft.revision }, devices[0])
    })
  } finally {
    refresh('ai', 'draft', 'status')
  }
}

export const proposalLink = (id: string) => `/ai?proposal=${encodeURIComponent(id)}`
export const runLink = (id: string) => `/ai?run=${encodeURIComponent(id)}`
