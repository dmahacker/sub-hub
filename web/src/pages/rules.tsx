import { Pencil, RefreshCw } from 'lucide-react'
import { useState } from 'react'
import { api, changeDraft, refresh, useAction, useFeeds } from '../lib/data'
import { ago, fullTime, interval, sectionName } from '../lib/format'
import { addLayer } from '../lib/layers'
import { toast } from '../lib/toast'
import type { Config, Feed, FeedStatus, Layer, Overlay } from '../lib/types'
import { Button, Checkbox, Field, FormDialog, IconButton, Loading, Notice, SelectField, TextField } from '../ui'

export const ACL4SSR = 'https://raw.githubusercontent.com/ACL4SSR/ACL4SSR/master/Clash/config/ACL4SSR_Online_Full.ini'
const intervals = [0, 6, 12, 24, 72, 168]

/** The rule library, and the files the user added by link. */
export function Library({ c }: { c: Config }) {
  const feeds = useFeeds()
  const [editing, setEditing] = useState(false)
  if (!feeds.data) return <Loading error={feeds.error} />
  const lists = feeds.data.filter((f) => f.kind === 'list')
  return (
    <>
      <section>
        <h2 style={{ marginBottom: 8 }}>规则库</h2>
        <div className="list"><FeedItem title={sectionName('', c.base.url)} feed={c.base} status={feeds.data.find((f) => f.url === c.base.url)} onEdit={() => setEditing(true)} /></div>
      </section>
      {lists.length > 0 && (
        <section>
          <h2 style={{ marginBottom: 8 }}>你添加的服务和规则文件</h2>
          <div className="list">{lists.map((f) => <FeedItem key={f.url} title={sectionName('', f.url)} status={f} feed={{ ...c.base, url: f.url }} />)}</div>
        </section>
      )}
      {editing && <BaseDialog base={c.base} onClose={() => setEditing(false)} />}
    </>
  )
}

function FeedItem({ title, feed, status, onEdit }: { title: string; feed: Feed; status?: FeedStatus; onEdit?: () => void }) {
  return (
    <div className="item">
      <div className="row wrap">
        <div className="grow"><div className="title">{title}</div><div className="sub truncate" title={feed.url}>{interval(feed.intervalHours)} · {feed.url}</div></div>
        <FeedButtons status={status} url={feed.url} />
        {onEdit && <IconButton label={`编辑 ${title}`} onClick={onEdit}><Pencil size={16} /></IconButton>}
      </div>
      <FeedError status={status} />
    </div>
  )
}

export function FeedButtons({ status, url }: { status?: FeedStatus; url: string }) {
  const [history, setHistory] = useState(false)
  const [update, busy] = useAction(async () => {
    try {
      await api('POST', '/feeds/refresh', { url })
      toast({ text: '规则已更新' })
    } finally {
      refresh()
    }
  })
  return (
    <>
      <span className="muted small" title={fullTime(status?.at)}>{status?.cached ? `${ago(status.at)}更新` : '未下载'}</span>
      {(status?.history.length ?? 0) > 1 && <Button kind="quiet" onClick={() => setHistory(true)}>历史</Button>}
      <Button busy={busy} onClick={() => void update()}>{!busy && <RefreshCw size={14} aria-hidden />}更新</Button>
      {history && status && <HistoryDialog status={status} onClose={() => setHistory(false)} />}
    </>
  )
}

function HistoryDialog({ status, onClose }: { status: FeedStatus; onClose: () => void }) {
  const [chosen, setChosen] = useState(status.current)
  const [use] = useAction(async () => {
    await api('POST', '/feeds/version', { url: status.url, id: chosen })
    refresh()
  })
  return (
    <FormDialog title="换回以前的规则" submit="使用这一份" disabled={chosen === status.current} onClose={onClose} onSubmit={use} description="会立即用于所有设备。下次更新后又会换成最新的。">
      <div className="choices" role="radiogroup" aria-label="以前的规则">
        {status.history.map((v) => <button key={v.id} type="button" role="radio" className="choice" aria-checked={v.id === chosen} onClick={() => setChosen(v.id)}>{ago(v.at)}{v.id === status.current && '（正在使用）'}</button>)}
      </div>
    </FormDialog>
  )
}

export function FeedError({ status }: { status?: FeedStatus }) {
  if (!status?.lastError) return null
  return <div className="notices" style={{ marginBottom: 14 }}><Notice kind="warn">最近一次更新失败（{ago(status.lastAttempt)}）：{status.lastError}。{status.cached ? `正在使用 ${ago(status.at)}的规则。` : '还没有可用的规则。'}</Notice></div>
}

function FeedFields({ f, onChange, hint }: { f: Feed; onChange: (f: Feed) => void; hint: string }) {
  const options = [...new Set([...intervals, f.intervalHours])].sort((a, b) => a - b).map((n) => ({ value: String(n), label: interval(n) }))
  return (
    <>
      <TextField label="链接" type="url" required value={f.url} onChange={(url) => onChange({ ...f, url })} placeholder="https://" hint={hint} />
      <SelectField label="更新方式" value={String(f.intervalHours)} options={options} onChange={(v) => onChange({ ...f, intervalHours: Number(v) })} />
      <Checkbox checked={f.useProxy} onChange={(useProxy) => onChange({ ...f, useProxy })}>更新时使用代理（在“设置 › 高级”里填写地址）</Checkbox>
    </>
  )
}

export function BaseDialog({ base, onClose }: { base: Feed; onClose: () => void }) {
  const [f, setF] = useState(base)
  return (
    <FormDialog title="规则库" onClose={onClose} onSubmit={() => changeDraft((c) => ({ ...c, base: { ...f, url: f.url.trim() } }), '已修改规则库')}
      extra={f.url !== ACL4SSR && <Button kind="quiet" onClick={() => setF({ ...f, url: ACL4SSR })}>填入 ACL4SSR 完整版</Button>}>
      <FeedFields f={f} onChange={setF} hint="ACL4SSR 格式的 .ini 文件。第一次保存时会下载，需要等几秒。" />
    </FormDialog>
  )
}

export function LayerDialog({ layer, onClose, onAdded }: { layer?: Layer; onClose: () => void; onAdded?: (id: string) => void }) {
  const [name, setName] = useState(layer?.name ?? '')
  const [kind, setKind] = useState<'page' | 'file' | 'url'>(layer?.feed ? 'url' : 'page')
  const [text, setText] = useState('')
  const [missing, setMissing] = useState<string[]>([]) // line names in the file that do not exist
  const [feed, setFeed] = useState<Feed>(layer?.feed ?? { url: '', intervalHours: 24, useProxy: false })
  const save = async () => {
    const label = name.trim()
    if (layer) return changeDraft((c) => ({ ...c, layers: c.layers.map((l) => (l.id === layer.id ? { ...l, name: label, ...(l.feed ? { feed } : {}) } : l)) }), `已保存 ${label}`)
    let overlay: Overlay = {}
    if (kind === 'file') {
      try {
        const parsed = await api<{ overlay: Overlay; unknownLines: string[] }>('POST', '/overlay/parse', text)
        overlay = parsed.overlay
        if (parsed.unknownLines.length && parsed.unknownLines.join() !== missing.join()) {
          setMissing(parsed.unknownLines)
          return false
        }
      } catch (e) {
        toast({ text: (e as Error).message, error: true })
        return false
      }
    }
    let id = ''
    const ok = await changeDraft((c) => {
      const made = addLayer(c, { name: label, overlay, ...(kind === 'url' ? { feed } : {}) })
      id = made.id
      return made.config
    }, `已新增 ${label}`)
    if (ok) onAdded?.(id)
    return ok
  }
  const remove = async () => {
    const ok = await changeDraft((c) => ({
      ...c, layers: c.layers.filter((l) => l.id !== layer?.id), devices: c.devices.map((d) => ({ ...d, layers: (d.layers ?? []).filter((id) => id !== layer?.id) })),
    }), `已删除 ${layer?.name}`)
    if (ok) onClose()
  }
  const kinds = [['page', '自己写'], ['file', '导入文件'], ['url', '订阅别人的链接']] as const
  return (
    <FormDialog title={layer ? `编辑 ${layer.name}` : '再加一层规则'} submit={layer ? '保存' : missing.length ? '仍然导入' : '新增'} onClose={onClose} onSubmit={save}
      disabled={!name.trim() || (!layer && kind === 'file' && !text.trim())} extra={layer && <Button kind="danger" onClick={() => void remove()}>删除</Button>}>
      <TextField label="名称" required autoFocus value={name} onChange={setName} placeholder="我的规则" hint={layer ? undefined : kind === 'url' ? '会放在你自己写的规则下面，用于所有设备。' : '会放在最上面，用于所有设备。之后可以调整。'} />
      {!layer && (
        <div className="choices" role="radiogroup" aria-label="内容从哪里来">
          {kinds.map(([k, label]) => <button key={k} type="button" role="radio" className="choice" aria-checked={kind === k} onClick={() => setKind(k)}>{label}</button>)}
        </div>
      )}
      {!layer && kind === 'file' && (
        <>
          <Field label="选择文件">{(id) => <input id={id} type="file" accept=".yaml,.yml" onChange={async (e) => setText((await e.target.files?.[0]?.text()) ?? '')} />}</Field>
          <Field label="或粘贴内容" hint="在“我的规则”里导出得到的文件。导入后可以在页面上继续改。">{(id) => <textarea id={id} className="input" value={text} onChange={(e) => setText(e.target.value)} spellCheck={false} />}</Field>
        </>
      )}
      {kind === 'file' && missing.length > 0 && <Notice kind="warn">文件里用到的线路 {missing.join('、')} 不存在。可以先去建好同名线路再导入；仍然导入的话，对应的分类会跟“其他所有”走同一条线路。</Notice>}
      {kind === 'url' && <FeedFields f={feed} onChange={setFeed} hint="在“我的规则”里导出得到的那种文件。文件里用线路名称指定去向，线路改名后需要一起改。" />}
    </FormDialog>
  )
}
