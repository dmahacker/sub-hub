import { ChevronRight, Pencil, Plus, RefreshCw } from 'lucide-react'
import { useState } from 'react'
import { api, changeDraft, refresh, useAction, useDraft, useSourceDetail, useSources } from '../lib/data'
import { ago, fullTime, interval, plain, REGIONS, traffic } from '../lib/format'
import { toast, toastAfterDialog } from '../lib/toast'
import type { Source } from '../lib/types'
import { Button, Checkbox, Choices, Dot, Empty, Field, FormDialog, IconButton, Loading, More, Notice, PageHeader, SelectField, TextField } from '../ui'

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
  const add = <Button kind="primary" onClick={() => setAdding(true)}><Plus size={16} aria-hidden />添加机场</Button>
  return (
    <>
      <PageHeader title="机场" actions={sources.data?.length ? add : undefined}>
        节点保存在这里。设备更新订阅时不会去连机场，只有点“更新”或到了定时才会。
      </PageHeader>
      {!sources.data ? <Loading error={sources.error} retry={() => void sources.refetch()} />
        : sources.data.length ? <div className="list">{sources.data.map((s) => <SourceItem key={s.id} s={s} />)}</div>
          : <Empty title="还没有机场" action={add}>填机场的订阅链接，或直接粘贴节点。</Empty>}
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
          <div className="sub">{!s.url ? '粘贴的节点' : s.intervalHours ? `${interval(s.intervalHours)}自动更新` : '手动更新'}</div>
        </div>
        <div className="used small">
          {lines?.map((l) => <span key={l.id}><Dot color={l.color} />{l.name}</span>)}
          {lines?.length === 0 && <span className="muted">还没加进线路</span>}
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
          {!s.url && <Button onClick={() => setDialog('import')}>粘贴节点</Button>}
          <IconButton label={`编辑 ${s.name}`} onClick={() => setDialog('edit')}><Pencil size={16} /></IconButton>
        </div>
      </div>
      {(s.lastError || s.pending) && (
        <div className="notices" style={{ marginBottom: 14 }}>
          {s.lastError && (
            <Notice kind="warn">
              最近一次更新失败（{ago(s.lastAttempt)}）：{s.lastError}。{s.current ? `正在使用 ${ago(s.lastSuccess)}的节点。` : '还没有可用的节点。'}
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
      {open && <SourceDetails s={s} use={use} onImport={() => setDialog('import')} />}
      {dialog === 'edit' && <SourceDialog source={s} onClose={() => setDialog(null)} />}
      {dialog === 'import' && <ImportDialog s={s} onClose={() => setDialog(null)} />}
    </div>
  )
}

function SourceDetails({ s, use, onImport }: { s: Source; use: (id: number) => Promise<boolean>; onImport: () => void }) {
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
          <h3>没有使用的 {skipped.length} 项</h3>
          <ul className="pairs scroll">
            {skipped.map((n, i) => <li key={i}><span>{n.name}</span><span className="muted small break">{n.reason}</span></li>)}
          </ul>
        </section>
      )}
      {snapshots.length > 1 && (
        <section>
          <h3>以前的节点</h3>
          <ul className="pairs">
            {snapshots.map((x) => (
              <li key={x.id}>
                <span title={fullTime(x.at)}>{ago(x.at)}</span>
                <span className="muted">{x.nodes} 个节点{x.origin === 'import' && '，粘贴的'}</span>
                {x.id === s.current ? <span className="tag accent">正在使用</span>
                  : <Button kind="quiet" onClick={() => void use(x.id)}>换回这一份</Button>}
              </li>
            ))}
          </ul>
        </section>
      )}
      {s.url && <div><Button kind="quiet" onClick={onImport}>链接打不开？直接粘贴节点</Button></div>}
    </div>
  )
}

function ImportDialog({ s, onClose }: { s: Source; onClose: () => void }) {
  const [text, setText] = useState('')
  const [submit] = useAction(() => call('POST', `/sources/${s.id}/import`, text))
  return (
    <FormDialog title={`给 ${s.name} 粘贴节点`} submit="使用这些节点" disabled={!text.trim()} onClose={onClose} onSubmit={submit}
      description="可以是 Clash 配置，也可以是每行一个的节点链接。会替换这个机场现在的节点。">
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
  const [pasted, setPasted] = useState(false)
  const [text, setText] = useState('')
  const all = draft.data?.config.lines ?? []
  const [lines, setLines] = useState<string[]>([])
  const [submit] = useAction(async () => {
    const body = { ...f, url: pasted ? '' : f.url, exclude: f.exclude.split(/[,，\n]/).map((x) => x.trim()).filter(Boolean) }
    const saved = await call(source ? 'PUT' : 'POST', source ? `/sources/${source.id}` : '/sources', body)
    if (source) return
    if (lines.length) await changeDraft((c) => ({ ...c, lines: c.lines.map((l) => (lines.includes(l.id) ? { ...l, sources: [...(l.sources ?? []), saved.id] } : l)) }))
    try {
      if (pasted) await call('POST', `/sources/${saved.id}/import`, text)
      else if (saved.url) await call('POST', `/sources/${saved.id}/refresh`)
    } catch (e) { // the source itself was saved; its row shows the details
      toastAfterDialog({ text: `机场已保存，但还没有节点：${(e as Error).message}`, error: true })
    }
  })
  const [remove] = useAction(() => call('DELETE', `/sources/${source?.id}`))
  if (removing && source) {
    const users = draft.data?.config.lines.filter((l) => l.sources?.includes(source.id)).map((l) => l.name) ?? []
    return (
      <FormDialog danger title={`删除 ${source.name}？`} submit="删除" onClose={onClose} onSubmit={remove}
        description={`它的节点会一起删除，不能恢复。${users.length ? `正在使用它的线路：${users.join('、')}。` : ''}`} />
    )
  }
  const options = [...new Set([...intervals, f.intervalHours])].sort((a, b) => a - b).map((n) => ({ value: String(n), label: interval(n) }))
  return (
    <FormDialog title={source ? `编辑 ${source.name}` : '添加机场'} submit={source ? '保存' : '添加'} onClose={onClose} onSubmit={submit} disabled={!source && (pasted ? !text.trim() : !f.url.trim())}
      extra={source && <Button kind="danger" onClick={() => setRemoving(true)}>删除</Button>}>
      <TextField label="名称" value={f.name} required autoFocus onChange={(name) => set(prefixTouched ? { name } : { name, prefix: name.replaceAll('|', '') })} />
      {!source && <Choices label="节点从哪里来" value={pasted ? 'text' : 'url'} onChange={(v) => setPasted(v === 'text')} options={[{ value: 'url', label: '订阅链接' }, { value: 'text', label: '直接粘贴节点' }]} />}
      {pasted ? <Field label="节点" hint="可以是 Clash 配置，也可以是每行一个的节点链接。">{(id) => <textarea id={id} className="input" value={text} onChange={(e) => setText(e.target.value)} spellCheck={false} />}</Field> : (source?.url || !source) && (
        <>
          <TextField label="订阅链接" type="url" value={f.url} onChange={(url) => set({ url })} placeholder="https://" />
          <SelectField label="自动更新" value={String(f.intervalHours)} options={options} onChange={(v) => set({ intervalHours: Number(v) })}
            hint="需要先在机场网站打开开关才能更新的，选“仅手动”。" />
        </>
      )}
      {!source && all.length > 0 && (
        <div className="field">
          <span className="label">加进哪些线路</span>
          <div className="choices">
            {all.map((l) => <button key={l.id} type="button" className="choice" aria-pressed={lines.includes(l.id)} onClick={() => setLines(lines.includes(l.id) ? lines.filter((x) => x !== l.id) : [...lines, l.id])}><Dot color={l.color} />{l.name}</button>)}
          </div>
          <p className="hint">可以多选，之后也能在线路页改。</p>
        </div>
      )}
      <More open={!!source && (!source.enabled || !!source.userAgent || source.useProxy)}>
        <TextField label="节点名前缀" value={f.prefix} required onChange={(prefix) => { setPrefixTouched(true); set({ prefix }) }} hint={`用来区分不同机场的节点，显示为“${f.prefix || '前缀'} | 香港 01”。`} />
        <TextField label="不要这些节点" value={f.exclude} onChange={(exclude) => set({ exclude })} hint="名称包含这些词的节点不会使用，用逗号分隔。" />
        <TextField label="User-Agent" value={f.userAgent} onChange={(userAgent) => set({ userAgent })} placeholder="clash.meta" hint="机场只认特定客户端时才需要改。" />
        <Checkbox checked={f.useProxy} onChange={(useProxy) => set({ useProxy })}>更新时使用代理（在“设置 › 高级”里填写地址）</Checkbox>
        <Checkbox checked={f.enabled} onChange={(enabled) => set({ enabled })}>启用这个机场</Checkbox>
      </More>
    </FormDialog>
  )
}
