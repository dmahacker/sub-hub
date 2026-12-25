import { ArrowDown, ArrowUp, Download, Pencil, Plus, RefreshCw, Settings2 } from 'lucide-react'
import { useState } from 'react'
import { Link } from 'react-router'
import { api, changeDraft, refresh, useAction, useDraft, useFeeds } from '../lib/data'
import { ago, fullTime, interval, sectionName } from '../lib/format'
import { addLayer } from '../lib/layers'
import { toast } from '../lib/toast'
import type { Config, Feed, FeedStatus, Layer, Overlay } from '../lib/types'
import { Button, Checkbox, Empty, Field, FormDialog, IconButton, Loading, Notice, SelectField, TextField } from '../ui'

export const ACL4SSR = 'https://raw.githubusercontent.com/ACL4SSR/ACL4SSR/master/Clash/config/ACL4SSR_Online_Full.ini'
const intervals = [0, 6, 12, 24, 72, 168]

/** Where the rules come from: the base, the layers on top and their caches. */
export function RulesTab() {
  const draft = useDraft()
  const feeds = useFeeds()
  const [dialog, setDialog] = useState<'base' | 'new' | Layer | null>(null)
  if (!draft.data || !feeds.data) return <Loading error={draft.error ?? feeds.error} />
  const c = draft.data.config
  const feed = (url: string) => feeds.data.find((f) => f.url === url)
  const lists = feeds.data.filter((f) => f.kind === 'list')
  return (
    <div className="stack" style={{ gap: 32 }}>
      <section>
        <h2 style={{ marginBottom: 8 }}>规则库</h2>
        {c.base.url ? (
          <div className="list"><FeedItem title={sectionName('', c.base.url)} feed={c.base} status={feed(c.base.url)} onEdit={() => setDialog('base')} /></div>
        ) : (
          <Empty title="还没有选规则库" action={
            <span className="inline" style={{ justifyContent: 'center' }}>
              <Button kind="primary" onClick={() => void changeDraft((x) => ({ ...x, base: { ...x.base, url: ACL4SSR } }), '已选择 ACL4SSR')}>使用 ACL4SSR 完整版</Button>
              <Button onClick={() => setDialog('base')}>填其他链接</Button>
            </span>
          }>它会按服务分好类。更新时，你自己的改动会保留。</Empty>
        )}
      </section>
      <section>
        <div className="page-header" style={{ marginBottom: 8, alignItems: 'center' }}>
          <div className="grow"><h2>自己的规则层</h2><p className="small">叠加在规则库上，只记录不同的地方。上面的优先。</p></div>
          <Button onClick={() => setDialog('new')}><Plus size={16} aria-hidden />新增一层</Button>
        </div>
        {c.layers.length ? (
          <div className="list">{c.layers.map((l, i) => <LayerItem key={l.id} l={l} i={i} c={c} status={l.feed && feed(l.feed.url)} onEdit={() => setDialog(l)} />).reverse()}</div>
        ) : <p className="muted">还没有。在流量页做第一次修改时会自动新建。</p>}
      </section>
      {lists.length > 0 && (
        <section>
          <h2 style={{ marginBottom: 8 }}>自己添加的规则文件</h2>
          <div className="list">{lists.map((f) => <FeedItem key={f.url} title={sectionName('', f.url)} status={f} feed={{ ...c.base, url: f.url }} />)}</div>
        </section>
      )}
      {dialog === 'base' && <BaseDialog base={c.base} onClose={() => setDialog(null)} />}
      {dialog && dialog !== 'base' && <LayerDialog layer={dialog === 'new' ? undefined : dialog} onClose={() => setDialog(null)} />}
    </div>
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

function FeedButtons({ status, url }: { status?: FeedStatus; url: string }) {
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

function FeedError({ status }: { status?: FeedStatus }) {
  if (!status?.lastError) return null
  return <div className="notices" style={{ marginBottom: 14 }}><Notice kind="warn">最近一次更新失败（{ago(status.lastAttempt)}）：{status.lastError}。{status.cached ? `正在使用 ${ago(status.at)}的规则。` : '还没有可用的规则。'}</Notice></div>
}

function LayerItem({ l, i, c, status, onEdit }: { l: Layer; i: number; c: Config; status?: FeedStatus; onEdit: () => void }) {
  const o = l.overlay
  const changes = (o.categories?.length ?? 0) + (o.sections?.length ?? 0) + (o.rules?.length ?? 0)
  const users = c.devices.filter((d) => d.layers?.includes(l.id)).map((d) => d.name)
  const swap = (by: number) => void changeDraft((x) => {
    const layers = [...x.layers]
    ;[layers[i], layers[i + by]] = [layers[i + by], layers[i]]
    return { ...x, layers }
  }, '已调整规则层的顺序')
  return (
    <div className="item">
      <div className="row wrap">
        <div className="grow">
          <div className="title">{l.feed ? l.name : <Link to={`/settings/advanced/layers/${l.id}`}>{l.name}</Link>}</div>
          <div className="sub truncate">{l.feed ? `${interval(l.feed.intervalHours)} · ${l.feed.url}` : `${changes} 处改动`} · {users.length ? `用于 ${users.join('、')}` : '没有设备使用'}</div>
        </div>
        {l.feed ? <FeedButtons status={status} url={l.feed.url} /> : <a className="icon-button" href={`/api/layers/${l.id}/export`} download aria-label={`导出 ${l.name}`} title="导出为文件"><Download size={16} /></a>}
        {c.layers.length > 1 && (
          <>
            <IconButton label={`${l.name} 上移`} disabled={i === c.layers.length - 1} onClick={() => swap(1)}><ArrowUp size={15} /></IconButton>
            <IconButton label={`${l.name} 下移`} disabled={i === 0} onClick={() => swap(-1)}><ArrowDown size={15} /></IconButton>
          </>
        )}
        {l.feed ? <IconButton label={`编辑 ${l.name}`} onClick={onEdit}><Pencil size={16} /></IconButton> : (
          <>
            <IconButton label={`${l.name} 改名或删除`} onClick={onEdit}><Settings2 size={16} /></IconButton>
            <Link className="button" to={`/settings/advanced/layers/${l.id}`}><Pencil size={14} aria-hidden />编辑规则</Link>
          </>
        )}
      </div>
      <FeedError status={status} />
    </div>
  )
}

function FeedFields({ f, onChange, hint }: { f: Feed; onChange: (f: Feed) => void; hint: string }) {
  const options = [...new Set([...intervals, f.intervalHours])].sort((a, b) => a - b).map((n) => ({ value: String(n), label: interval(n) }))
  return (
    <>
      <TextField label="链接" type="url" required value={f.url} onChange={(url) => onChange({ ...f, url })} placeholder="https://" hint={hint} />
      <SelectField label="更新方式" value={String(f.intervalHours)} options={options} onChange={(v) => onChange({ ...f, intervalHours: Number(v) })} />
      <Checkbox checked={f.useProxy} onChange={(useProxy) => onChange({ ...f, useProxy })}>更新时使用代理（在“测速和网络”里填写地址）</Checkbox>
    </>
  )
}

function BaseDialog({ base, onClose }: { base: Feed; onClose: () => void }) {
  const [f, setF] = useState(base)
  return (
    <FormDialog title="规则库" onClose={onClose} onSubmit={() => changeDraft((c) => ({ ...c, base: { ...f, url: f.url.trim() } }), '已修改规则库')}
      extra={f.url !== ACL4SSR && <Button kind="quiet" onClick={() => setF({ ...f, url: ACL4SSR })}>填入 ACL4SSR 完整版</Button>}>
      <FeedFields f={f} onChange={setF} hint="ACL4SSR 格式的 .ini 文件。第一次保存时会下载，需要等几秒。" />
    </FormDialog>
  )
}

function LayerDialog({ layer, onClose }: { layer?: Layer; onClose: () => void }) {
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
    return changeDraft((c) => addLayer(c, { name: label, overlay, ...(kind === 'url' ? { feed } : {}) }).config, `已新增 ${label}`)
  }
  const remove = async () => {
    const ok = await changeDraft((c) => ({
      ...c, layers: c.layers.filter((l) => l.id !== layer?.id), devices: c.devices.map((d) => ({ ...d, layers: (d.layers ?? []).filter((id) => id !== layer?.id) })),
    }), `已删除 ${layer?.name}`)
    if (ok) onClose()
  }
  const kinds = [['page', '在页面上编辑'], ['file', '导入文件'], ['url', '订阅链接']] as const
  return (
    <FormDialog title={layer ? `编辑 ${layer.name}` : '新增一层规则'} submit={layer ? '保存' : missing.length ? '仍然导入' : '新增'} onClose={onClose} onSubmit={save}
      disabled={!name.trim() || (!layer && kind === 'file' && !text.trim())} extra={layer && <Button kind="danger" onClick={() => void remove()}>删除</Button>}>
      <TextField label="名称" required autoFocus value={name} onChange={setName} placeholder="我的规则" hint={layer ? undefined : kind === 'url' ? '会放在页面编辑的层下面，并用于所有设备。' : '会放在最上面，并用于所有设备。'} />
      {!layer && (
        <div className="choices" role="radiogroup" aria-label="内容从哪里来">
          {kinds.map(([k, label]) => <button key={k} type="button" role="radio" className="choice" aria-checked={kind === k} onClick={() => setKind(k)}>{label}</button>)}
        </div>
      )}
      {!layer && kind === 'file' && (
        <>
          <Field label="选择文件">{(id) => <input id={id} type="file" accept=".yaml,.yml" onChange={async (e) => setText((await e.target.files?.[0]?.text()) ?? '')} />}</Field>
          <Field label="或粘贴内容" hint="sub-hub 的覆盖文件，可以从别的规则层导出得到。导入后在页面上继续编辑。">{(id) => <textarea id={id} className="input" value={text} onChange={(e) => setText(e.target.value)} spellCheck={false} />}</Field>
        </>
      )}
      {kind === 'file' && missing.length > 0 && <Notice kind="warn">文件里用到的线路 {missing.join('、')} 不存在。可以先去建好同名线路再导入；仍然导入的话，对应的分类会走默认线路。</Notice>}
      {kind === 'url' && <FeedFields f={feed} onChange={setFeed} hint="sub-hub 的覆盖文件。文件里用线路名称指定去向，线路改名后需要一起改。" />}
    </FormDialog>
  )
}
