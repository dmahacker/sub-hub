import { useEffect, useState } from 'react'
import { api, changeDraft, useAction } from '../lib/data'
import type { Layer, Overlay } from '../lib/types'
import { Button, Loading, Notice } from '../ui'

/** Unsaved text by layer, so that looking elsewhere does not lose it. */
const unsaved = new Map<string, { saved: { text: string; overlay: string }; text: string }>()

/** One layer as text, in the format of overlay files. */
export function TextEditor({ l }: { l: Layer }) {
  const now = JSON.stringify(l.overlay)
  const [saved, setSaved] = useState(unsaved.get(l.id)?.saved)
  const [text, setText] = useState(unsaved.get(l.id)?.text ?? '')
  const [error, setError] = useState('')
  const dirty = !!saved && text !== saved.text
  const [load] = useAction(async () => {
    const res = await fetch(`/api/layers/${l.id}/export`)
    const body = await res.text()
    if (!res.ok) throw new Error((JSON.parse(body) as { error: string }).error)
    setSaved({ text: body, overlay: now })
    setText(body)
    setError('')
  })
  useEffect(() => {
    if (!dirty && saved?.overlay !== now) void load()
  }, [now, dirty])
  useEffect(() => {
    if (dirty) unsaved.set(l.id, { saved, text })
    else unsaved.delete(l.id)
  }, [dirty, saved, text])
  useEffect(() => {
    if (!dirty) return
    const warn = (e: BeforeUnloadEvent) => e.preventDefault()
    addEventListener('beforeunload', warn)
    return () => removeEventListener('beforeunload', warn)
  }, [dirty])
  const [save, busy] = useAction(async () => {
    setError('')
    let parsed: { overlay: Overlay; unknownLines: string[] }
    try {
      parsed = await api('POST', `/overlay/parse?layer=${l.id}`, text)
    } catch (e) {
      return setError((e as Error).message)
    }
    if (parsed.unknownLines.length) return setError(`没有叫“${parsed.unknownLines.join('”“')}”的线路，请检查名称。`)
    const done = await changeDraft((c) => ({ ...c, layers: c.layers.map((x) => (x.id === l.id ? { ...x, overlay: parsed.overlay } : x)) }), `已保存 ${l.name}`)
    if (done) setSaved({ text, overlay: '' }) // loads the text again in its usual form
  })
  if (!saved) return <Loading />
  const changed = dirty && saved.overlay !== now
  return (
    <div className="stack">
      <textarea className="input code" aria-label={`${l.name} 的文本`} value={text} spellCheck={false} onChange={(e) => setText(e.target.value)} />
      {changed && <Notice kind="warn" action={<Button onClick={() => void load()}>放弃并重新载入</Button>}>这些规则刚刚在别处改过。请先复制你的修改，重新载入后再改，以免覆盖。</Notice>}
      {error && <div role="alert"><Notice kind="error">没有保存：{error}</Notice></div>}
      <div className="inline">
        <Button kind="primary" busy={busy} disabled={!dirty || changed} onClick={() => void save()}>保存</Button>
        <Button disabled={!dirty} onClick={() => { setText(saved.text); setError('') }}>放弃修改</Button>
        <span className="hint">保存前会检查格式。自己写的注释（# 开头）不会保留。</span>
      </div>
    </div>
  )
}
