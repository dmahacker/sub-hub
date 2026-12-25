import { useSyncExternalStore } from 'react'

export interface Toast { text: string; error?: boolean; action?: { label: string; run: () => void } }

let current: (Toast & { id: number }) | null = null
let timer = 0
let id = 0
const listeners = new Set<() => void>()

function set(next: typeof current) {
  current = next
  for (const l of listeners) l()
}

/** Shows one message at a time, so an undo always belongs to the last edit. */
export function toast(t: Toast) {
  clearTimeout(timer)
  set({ ...t, id: ++id })
  timer = window.setTimeout(() => set(null), t.error ? 9000 : 6000)
}

/** For messages that should outlive the dialog that is about to close. */
export const toastAfterDialog = (t: Toast) => void setTimeout(() => toast(t), 50)

export function dismissToast() {
  clearTimeout(timer)
  set(null)
}

export function useToast() {
  return useSyncExternalStore((l) => {
    listeners.add(l)
    return () => listeners.delete(l)
  }, () => current)
}
