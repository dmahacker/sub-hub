import { ChevronRight, ClipboardPaste, Pencil, Plus, RefreshCw } from 'lucide-react'
import { useState } from 'react'
import { api, refresh, useAction, useDraft, useSourceDetail, useSources } from '../lib/data'
import { ago, fullTime, interval, plain, REGIONS, traffic } from '../lib/format'
import { toast, toastAfterDialog } from '../lib/toast'
import type { Source } from '../lib/types'
import { Button, Checkbox, Dot, Empty, Field, FormDialog, IconButton, Loading, Notice, PageHeader, SelectField, TextField } from '../ui'

const defaultExclude = ['剩余流量', '到期', '过期', '官网', '套餐', '重置', 'Expire']
const intervals = [0, 1, 6, 12, 24, 72, 168]

/** Calls the server and reloads afterwards, also on failure: the server records why. */
async function call(method: string, path: string, body?: unknown) {
  try {
    return await api<Source>(method, path, body)
  } finally {
    refresh()
  }
}

export function SourcesPage() {
  const sources = useSources()
  const [adding, setAdding] = useState(false)
  const add = <Button kind="primary" onClick={() => setAdding(true)}><Plus size={16} aria-hidden />添加来源</Button>
  return (
    <>
      <PageHeader title="来源" actions={sources.data?.length ? add : undefined}>
        机场的节点缓存在这里。设备拉取订阅时只读缓存，不会去连机场。
      </PageHeader>
      {!sources.data ? <Loading error={sources.error} retry={() => void sources.refetch()} />
        : sources.data.length ? <div className="list">{sources.data.map((s) => <SourceItem key={s.id} s={s} />)}</div>
          : <Empty title="还没有来源" action={add}>填机场的订阅链接，或直接粘贴节点。</Empty>}
      {adding && <SourceDialog onClose={() => setAdding(false)} />}
    </>
  )
}

function SourceItem({ s }: { s: Source }) {
  const [open, setOpen] = useState(false)
  const [dialog, setDialog] = useState<'edit' | 'import' | null>(null)
  const [update, busy] = useAction(async () => {
    const now = await call('POST', `/sources/${s.id}/refresh`)
    if (!now.pending) toast({ text: `${s.name} 已更新，共 ${now.nodes} 个节点` })
  })
  const [use, using] = useAction((id: number) => call('POST', `/sources/${s.id}/snapshots/${id}`))
  const [drop, dropping] = useAction(() => call('DELETE', `/sources/${s.id}/pending`))
  const quota = traffic(s.userInfo)
  const lines = useDraft().data?.config.lines.filter((l) => l.sources?.includes(s.id))
  return (
    <div className="item">
      <div className="row source">
        <IconButton label={open ? '收起' : `查看 ${s.name} 的节点`} aria-expanded={open} onClick={() => setOpen(!open)}>
          <ChevronRight size={17} className={open ? 'turned' : ''} />
        </IconButton>
        <div>
          <div className="title">{s.name}{!s.enabled && <span className="tag">已停用</span>}</div>
          <div className="sub">{s.url ? interval(s.intervalHours) : '粘贴导入'} · 前缀 {s.prefix}</div>
        </div>
        <div className="used small">
          {lines?.map((l) => <span key={l.id}><Dot color={l.color} />{l.name}</span>)}
          {lines?.length === 0 && <span className="muted">没有线路使用</span>}
        </div>
        <div className="number">{s.nodes} 个</div>
        <div className="number when" title={fullTime(s.lastSuccess)}>
          {ago(s.lastSuccess)}<div className="sub">上次成功更新</div>
        </div>
        <div className="number quota" title={quota.left ? '上次更新时机场提供的数据' : undefined}>
          {quota.left && <>剩 {quota.left}<div className="meter" aria-hidden><span style={{ width: `${(quota.share ?? 0) * 100}%` }} /></div></>}
          {quota.expires && <div className="sub">{quota.expires} 到期</div>}
        </div>
        <div className="actions buttons">
          {s.url && <Button busy={busy} onClick={() => void update()}>{!busy && <RefreshCw size={14} aria-hidden />}更新</Button>}
          <IconButton label={`给 ${s.name} 粘贴或上传内容`} onClick={() => setDialog('import')}><ClipboardPaste size={16} /></IconButton>
          <IconButton label={`编辑 ${s.name}`} onClick={() => setDialog('edit')}><Pencil size={16} /></IconButton>
        </div>
      </div>
      {(s.lastError || s.pending) && (
        <div className="notices" style={{ marginBottom: 14 }}>
          {s.lastError && (
            <Notice kind="warn">
              最近一次更新失败（{ago(s.lastAttempt)}）：{s.lastError}。{s.current ? `正在使用 ${ago(s.lastSuccess)}的缓存。` : '还没有可用的缓存。'}
            </Notice>
          )}
          {s.pending && (
            <Notice kind="warn" action={
              <span className="inline">
                <Button busy={using} onClick={() => void use(s.pending!.id)}>采用新的</Button>
                <Button busy={dropping} onClick={() => void drop()}>丢弃</Button>
              </span>
            }>
              新内容只有 {s.pending.nodes} 个节点，原来有 {s.nodes} 个，可能不正常。确认之前继续使用原来的。
            </Notice>
          )}
        </div>
      )}
      {open && <SourceDetails s={s} use={use} />}
      {dialog === 'edit' && <SourceDialog source={s} onClose={() => setDialog(null)} />}
      {dialog === 'import' && <ImportDialog s={s} onClose={() => setDialog(null)} />}
    </div>
  )
}

function SourceDetails({ s, use }: { s: Source; use: (id: number) => Promise<boolean> }) {
  const detail = useSourceDetail(s.id)
  if (!detail.data) return <div className="detail"><Loading error={detail.error} /></div>
  const { nodes, skipped, snapshots } = detail.data
  return (
    <div className="detail">
      <section>
        <h3>节点</h3>
        {nodes.length ? (
          <ul className="columns scroll">
            {nodes.map((n) => <li key={n.name} className="truncate" title={`${n.name}（${n.type}）`}>{plain(n.name.slice(s.prefix.length + 3))} <span className="tag">{REGIONS[n.region]}</span></li>)}
          </ul>
        ) : <p className="muted">还没有节点。</p>}
      </section>
      {skipped.length > 0 && (
        <section>
          <h3>没有采用的 {skipped.length} 项</h3>
          <ul className="pairs scroll">
            {skipped.map((n, i) => <li key={i}><span>{n.name}</span><span className="muted small break">{n.reason}</span></li>)}
          </ul>
        </section>
      )}
      {snapshots.length > 1 && (
        <section>
          <h3>历史缓存</h3>
          <ul className="pairs">
            {snapshots.map((x) => (
              <li key={x.id}>
                <span title={fullTime(x.at)}>{ago(x.at)}</span>
                <span className="muted">{x.nodes} 个节点{x.origin === 'import' && '，手动导入'}</span>
                {x.id === s.current ? <span className="tag accent">正在使用</span>
                  : <Button kind="quiet" onClick={() => void use(x.id)}>改用这一份</Button>}
              </li>
            ))}
          </ul>
        </section>
      )}
    </div>
  )
}

function ImportDialog({ s, onClose }: { s: Source; onClose: () => void }) {
  const [text, setText] = useState('')
  const [submit] = useAction(() => call('POST', `/sources/${s.id}/import`, text))
  return (
    <FormDialog title={`给 ${s.name} 导入内容`} submit="导入" disabled={!text.trim()} onClose={onClose} onSubmit={submit}
      description="支持 Clash 配置，或每行一个的节点链接（可以是 base64）。导入后会替换这个来源的缓存。">
      <Field label="内容">
        {(id) => <textarea id={id} className="input" value={text} onChange={(e) => setText(e.target.value)} spellCheck={false} autoFocus />}
      </Field>
      <Field label="或选择文件">
        {(id) => <input id={id} type="file" onChange={async (e) => setText((await e.target.files?.[0]?.text()) ?? '')} />}
      </Field>
    </FormDialog>
  )
}

function SourceDialog({ source, onClose }: { source?: Source; onClose: () => void }) {
  const draft = useDraft()
  const [f, setF] = useState({
    name: source?.name ?? '', prefix: source?.prefix ?? '', url: source?.url ?? '', userAgent: source?.userAgent ?? '',
    intervalHours: source?.intervalHours ?? 0, enabled: source?.enabled ?? true, useProxy: source?.useProxy ?? false,
    exclude: (source?.exclude ?? defaultExclude).join('，'),
  })
  const [removing, setRemoving] = useState(false)
  const [prefixTouched, setPrefixTouched] = useState(!!source)
  const set = (change: Partial<typeof f>) => setF({ ...f, ...change })
  const [submit] = useAction(async () => {
    const body = { ...f, exclude: f.exclude.split(/[,，\n]/).map((x) => x.trim()).filter(Boolean) }
    const saved = await call(source ? 'PUT' : 'POST', source ? `/sources/${source.id}` : '/sources', body)
    if (!source && saved.url) {
      try {
        await call('POST', `/sources/${saved.id}/refresh`)
      } catch (e) { // the source itself was saved; its row shows the details
        toastAfterDialog({ text: `来源已保存，但第一次更新失败：${(e as Error).message}`, error: true })
      }
    }
  })
  const [remove] = useAction(() => call('DELETE', `/sources/${source?.id}`))
  if (removing && source) {
    const users = draft.data?.config.lines.filter((l) => l.sources?.includes(source.id)).map((l) => l.name) ?? []
    return (
      <FormDialog danger title={`删除 ${source.name}？`} submit="删除" onClose={onClose} onSubmit={remove}
        description={`缓存会一起删除，不能恢复。${users.length ? `正在使用它的线路：${users.join('、')}。` : ''}`} />
    )
  }
  const options = [...new Set([...intervals, f.intervalHours])].sort((a, b) => a - b).map((n) => ({ value: String(n), label: interval(n) }))
  return (
    <FormDialog title={source ? `编辑 ${source.name}` : '添加来源'} submit={source ? '保存' : '添加'} onClose={onClose} onSubmit={submit}
      extra={source && <Button kind="danger" onClick={() => setRemoving(true)}>删除</Button>}>
      <div className="fields">
        <TextField label="名称" value={f.name} required autoFocus onChange={(name) => set(prefixTouched ? { name } : { name, prefix: name.replaceAll('|', '') })} />
        <TextField label="节点前缀" value={f.prefix} required onChange={(prefix) => { setPrefixTouched(true); set({ prefix }) }}
          hint={`节点会显示为“${f.prefix || '前缀'} | 香港 01”`} />
      </div>
      <TextField label="订阅链接" type="url" value={f.url} onChange={(url) => set({ url })} placeholder="https://" hint="没有链接可以留空，添加后再粘贴内容。" />
      <SelectField label="更新方式" value={String(f.intervalHours)} options={options} onChange={(v) => set({ intervalHours: Number(v) })}
        hint="需要先在机场打开开关才能同步的，选“仅手动”。" />
      <TextField label="排除关键词" value={f.exclude} onChange={(exclude) => set({ exclude })} hint="名称包含这些词的节点不会使用，用逗号分隔。" />
      <TextField label="User-Agent" value={f.userAgent} onChange={(userAgent) => set({ userAgent })} placeholder="clash.meta" />
      <Checkbox checked={f.useProxy} onChange={(useProxy) => set({ useProxy })}>更新时使用出站代理（在设置里填写地址）</Checkbox>
      <Checkbox checked={f.enabled} onChange={(enabled) => set({ enabled })}>启用</Checkbox>
    </FormDialog>
  )
}
