import { Pencil } from 'lucide-react'
import { useEffect, useState } from 'react'
import { api, changeDraft, refresh, useAction, useDraft } from '../lib/data'
import { REGIONS } from '../lib/format'
import type { Line, NodeInfo, ParsedNodes, Source } from '../lib/types'
import { Checkbox, Button, Dot, Field, FormDialog, IconButton, Loading, TextField } from '../ui'

/** Calls the server and reloads afterwards, also on failure: the server records why. */
export async function call<T = Source>(method: string, path: string, body?: unknown) {
  try {
    return await api<T>(method, path, body)
  } finally {
    refresh()
  }
}

const same = (a: string[], b: string[]) => a.length === b.length && a.every((x) => b.includes(x))

/** Puts sources into exactly the chosen lines. */
export async function putInLines(ids: string[], lines: string[], before: string[] = []) {
  if (same(lines, before)) return
  await changeDraft((c) => ({
    ...c,
    lines: c.lines.map((l) => {
      const rest = (l.sources ?? []).filter((id) => !ids.includes(id))
      if (!lines.includes(l.id)) return rest.length === (l.sources ?? []).length ? l : { ...l, sources: rest }
      return ids.every((id) => l.sources?.includes(id)) ? l : { ...l, sources: [...rest, ...ids] }
    }),
  }))
}

export function LinePicker({ value, onChange }: { value: string[]; onChange: (v: string[]) => void }) {
  const all = useDraft().data?.config.lines ?? []
  if (!all.length) return null
  return (
    <div className="field">
      <span className="label">加进哪些线路</span>
      <div className="choices">
        {all.map((l) => <button key={l.id} type="button" className="choice" aria-pressed={value.includes(l.id)} onClick={() => onChange(value.includes(l.id) ? value.filter((x) => x !== l.id) : [...value, l.id])}><Dot color={l.color} />{l.name}</button>)}
      </div>
      <p className="hint">可以多选，之后也能在线路页改。</p>
    </div>
  )
}

const TYPES: Record<string, string> = { ss: 'Shadowsocks', ssr: 'ShadowsocksR', vmess: 'VMess', vless: 'VLESS', trojan: 'Trojan', hysteria: 'Hysteria', hysteria2: 'Hysteria2', tuic: 'TUIC', wireguard: 'WireGuard', socks5: 'SOCKS5', http: 'HTTP', anytls: 'AnyTLS', snell: 'Snell', ssh: 'SSH' }
const about = (n: NodeInfo) => [TYPES[n.type] ?? n.type, n.server].filter(Boolean).join(' · ')

export function UsedBy({ lines }: { lines?: Line[] }) {
  return (
    <div className="used small">
      {lines?.map((l) => <span key={l.id}><Dot color={l.color} />{l.name}</span>)}
      {lines?.length === 0 && <span className="muted">还没加进线路</span>}
    </div>
  )
}

export function NodeRow({ s }: { s: Source }) {
  const [editing, setEditing] = useState(false)
  const lines = useDraft().data?.config.lines.filter((l) => l.sources?.includes(s.id))
  return (
    <div className="item">
      <div className="row node">
        <div>
          <div className="title">{s.name}{!s.enabled && <span className="tag">已停用</span>}</div>
          <div className="sub break">{s.node && about(s.node)}</div>
        </div>
        <UsedBy lines={lines} />
        <div>{s.node && s.node.region !== 'OTHER' && <span className="tag">{REGIONS[s.node.region]}</span>}</div>
        <IconButton label={`编辑 ${s.name}`} onClick={() => setEditing(true)}><Pencil size={16} /></IconButton>
      </div>
      {editing && <NodeDialog s={s} used={lines ?? []} onClose={() => setEditing(false)} />}
    </div>
  )
}

const example = `ss://…  vless://…  trojan://…

或者：
name: 家里
type: socks5
server: 192.0.2.1
port: 1080`

export function AddNodesDialog({ onClose }: { onClose: () => void }) {
  const [text, setText] = useState('')
  const [names, setNames] = useState<Record<number, string>>({})
  const [lines, setLines] = useState<string[]>([])
  const [found, setFound] = useState<ParsedNodes | Error>()
  useEffect(() => {
    if (!text.trim()) return
    let stale = false
    const timer = setTimeout(() => {
      api<ParsedNodes>('POST', '/nodes/parse', { text }).then((x) => !stale && setFound(x), (e: Error) => !stale && setFound(e))
    }, 250)
    return () => {
      stale = true
      clearTimeout(timer)
    }
  }, [text])
  const type = (value: string) => {
    setText(value)
    setNames({})
    setFound(undefined)
  }
  const nodes = found && !(found instanceof Error) ? found.nodes : []
  const skipped = found && !(found instanceof Error) ? found.skipped : []
  const [submit] = useAction(async () => {
    const { ids } = await call<{ ids: string[] }>('POST', '/nodes', { text, names: nodes.map((n, i) => names[i] ?? n.name) })
    await putInLines(ids, lines)
  })
  return (
    <FormDialog title="添加节点" submit={nodes.length > 1 ? `添加 ${nodes.length} 个` : '添加'} disabled={!nodes.length} onClose={onClose} onSubmit={submit}>
      <Field label="节点" hint="粘贴分享链接，一行一个；或 Clash 配置里的节点。">
        {(id) => <textarea id={id} className="input code-input" value={text} placeholder={example} onChange={(e) => type(e.target.value)} spellCheck={false} autoFocus />}
      </Field>
      {found instanceof Error && <p className="error-text" role="alert">{found.message}</p>}
      {nodes.length > 0 && (
        <div className="found">
          {nodes.map((n, i) => <TextField key={i} label={nodes.length > 1 ? `名称 ${i + 1}` : '名称'} value={names[i] ?? n.name} required onChange={(v) => setNames({ ...names, [i]: v })} hint={about(n)} />)}
        </div>
      )}
      {skipped.length > 0 && <div role="alert"><p className="warn-text small">{nodes.length ? '这些不会添加：' : '没有可以添加的节点：'}</p><ul className="pairs">{skipped.map((x, i) => <li key={i}><span>{x.name}</span><span className="muted small break">{x.reason}</span></li>)}</ul></div>}
      <LinePicker value={lines} onChange={setLines} />
    </FormDialog>
  )
}

function NodeDialog({ s, used, onClose }: { s: Source; used: Line[]; onClose: () => void }) {
  const before = used.map((l) => l.id)
  const [name, setName] = useState(s.name)
  const [enabled, setEnabled] = useState(s.enabled)
  const [lines, setLines] = useState(before)
  const [text, setText] = useState<string>()
  const [error, setError] = useState<Error>()
  const [removing, setRemoving] = useState(false)
  // Not through the query cache: it would keep the credentials around.
  useEffect(() => {
    api<{ text: string }>('GET', `/nodes/${s.id}`).then((x) => setText(x.text), setError)
  }, [s.id])
  const [submit] = useAction(async () => {
    await call('PUT', `/nodes/${s.id}`, { name, text, enabled })
    await putInLines([s.id], lines, before)
  })
  const [remove] = useAction(() => call('DELETE', `/sources/${s.id}`))
  if (removing) {
    return <FormDialog danger title={`删除 ${s.name}？`} submit="删除" onClose={onClose} onSubmit={remove} description={`删除后不能恢复。${used.length ? `正在使用它的线路：${used.map((l) => l.name).join('、')}。` : ''}`} />
  }
  return (
    <FormDialog title={`编辑 ${s.name}`} disabled={!text?.trim()} onClose={onClose} onSubmit={submit} extra={<Button kind="danger" onClick={() => setRemoving(true)}>删除</Button>}>
      <TextField label="名称" value={name} required onChange={setName} />
      {text === undefined ? <Loading error={error} /> : (
        <Field label="参数" hint="也可以换成新的分享链接。">
          {(id) => <textarea id={id} className="input code-input" rows={9} value={text} onChange={(e) => setText(e.target.value)} spellCheck={false} />}
        </Field>
      )}
      <LinePicker value={lines} onChange={setLines} />
      <Checkbox checked={enabled} onChange={setEnabled}>启用这个节点</Checkbox>
    </FormDialog>
  )
}
