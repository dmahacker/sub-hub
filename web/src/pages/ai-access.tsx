import { Check, Copy, KeyRound } from 'lucide-react'
import { useCallback, useRef, useState } from 'react'
import { Link } from 'react-router'
import { editSettings, scopeText, settingsBody, type Named, type Scope, type Token, type Workspace } from '../lib/ai'
import { aiPost, stageBindings } from '../lib/ai-api'
import { permissions, readiness } from '../lib/ai-readiness'
import { useAction, useDraft } from '../lib/data'
import { copyText } from '../lib/format'
import { AI_LAYER } from '../lib/layers'
import { toast } from '../lib/toast'
import { Button, Checkbox, Dialog, Field, FormDialog, Notice, TextField } from '../ui'

function TrustNotice() {
  return <Notice kind="warn">接收方可查看授权内的完整域名。备份含密钥与分析记录，请妥善保管。</Notice>
}

export function Access({ data }: { data: Workspace }) {
  // Both switches save the same settings record. Do not race the two requests.
  const [saving, setSaving] = useState(false)
  return <div className="stack">
    <TrustNotice />
    <div className="ai-columns">
      <fieldset disabled={saving} className="ai-fields"><ModelSettings key={modelKey(data)} data={data} saving={setSaving} /></fieldset>
      <div className="stack">
        <fieldset disabled={saving} className="ai-fields"><MCPSettings key={String(data.settings.mcpEnabled)} data={data} saving={setSaving} /></fieldset>
        <LayerSettings data={data} />
      </div>
    </div>
  </div>
}

// A change to the other switch must not reset unsaved model edits or API keys.
const modelKey = ({ settings }: Workspace) => JSON.stringify({ ...settings, mcpEnabled: undefined })

export type AccessTarget = 'builtin' | 'grant' | 'mcp' | 'token'
export function AccessPanel({ data, target, close, focusDevice }: { data: Workspace; target: AccessTarget; close: () => void; focusDevice?: string }) {
  const focus = useCallback((box: HTMLDivElement | null) => {
    if (!box || focusDevice) return
    const grant = target === 'grant' && box.querySelector<HTMLInputElement>('[role="group"] input:not(:checked)')
    const field = grant || box.querySelector<HTMLInputElement>('input')
    field?.focus()
  }, [target, focusDevice])
  if (target === 'token' && data.settings.mcpEnabled) return <IssueToken data={data} close={close} focusDevice={focusDevice} />
  const model = target !== 'mcp' && target !== 'token'
  return <Dialog title={model ? '内置 AI 授权' : '接入 MCP'} onClose={close}>
    <div ref={focus} className="stack">
      <TrustNotice />
      {model ? <ModelSettings key={modelKey(data)} data={data} onSaved={close} focusDevice={focusDevice} /> : <MCPSettings key={String(data.settings.mcpEnabled)} data={data} />}
    </div>
  </Dialog>
}

function Selection({ label, list, selected, onChange, focusId }: { label: string; list: Named[]; selected: string[]; onChange: (ids: string[]) => void; focusId?: string }) {
  const missing = selected.filter((id) => !list.some((n) => n.id === id))
  return (
    <div className="field" role="group" aria-label={label}>
      <span className="label">{label} · 已选 {selected.length}</span>
      <div className="inline break">
        {!list.length && <p className="muted small">暂无可选项</p>}
        {list.map(({ id, name }) => <Checkbox key={id} autoFocus={id === focusId} checked={selected.includes(id)} onChange={(on) => onChange(on ? [...selected, id] : selected.filter((v) => v !== id))}>
          {name} <span className="muted small">{id}</span>
        </Checkbox>)}
        {missing.map((id) => <Checkbox key={id} checked onChange={() => onChange(selected.filter((v) => v !== id))}><span className="warn-text">已失效：{id}</span></Checkbox>)}
      </div>
    </div>
  )
}

function Authorization({ data, value, onChange, focusDevice }: { data: Workspace; value: Scope; onChange: (scope: Scope) => void; focusDevice?: string }) {
  return (
    <div className="stack">
      <Selection label="统计实例" list={data.instances} selected={value.instances} onChange={(instances) => onChange({ ...value, instances })} />
      <Selection label="订阅设备" focusId={focusDevice} list={data.devices} selected={value.devices} onChange={(devices) => onChange({ ...value, devices })} />
      <TextField type="number" min={1} max={35} required label="最长回看天数（1–35）" value={value.days || ''} onChange={(v) => onChange({ ...value, days: Number(v) })} />
      <Checkbox checked={value.allTraffic} onChange={(allTraffic) => onChange({ ...value, allTraffic })}>额外授权整实例流量（包括未归属到设备的记录）</Checkbox>
      <p className="hint">不选不代表全部。默认只读所选设备的统计；不授权实例时无法查看流量。<Link to="/settings/collectors">管理采集实例</Link></p>
    </div>
  )
}

type SettingsProps = { data: Workspace; saving?: (busy: boolean) => void }

async function saveSettings(body: ReturnType<typeof settingsBody>, saving: SettingsProps['saving']) {
  saving?.(true)
  try {
    await aiPost('settings', body)
  } finally {
    saving?.(false)
  }
}

function ModelSettings({ data, saving, onSaved, focusDevice }: SettingsProps & { onSaved?: () => void; focusDevice?: string }) {
  const [form, setForm] = useState(() => editSettings(data.settings))
  const [models, setModels] = useState<string[]>([])
  const change = (fields: Partial<typeof form>) => setForm({ ...form, ...fields })
  const [submit, busy] = useAction(async (action: 'models' | 'test' | 'settings') => {
    const body = settingsBody({ ...form, mcpEnabled: data.settings.mcpEnabled }, data.settings)
    if (action === 'models') {
      const { models } = await aiPost<{ models: string[] | null }>('models', body)
      setModels(models ?? [])
      toast({ text: models?.length ? `已获取 ${models.length} 个模型，在模型输入框中选择` : '服务没有返回可用模型，请手动填写' })
      return
    }
    if (action === 'settings') {
      await saveSettings(body, saving)
      change({ apiKey: '' })
      onSaved?.()
    } else await aiPost(action, body)
    toast({ text: action === 'test' ? '连接成功，设置尚未保存' : '已保存接入与授权设置' })
  })
  return (
    <form className="ai-panel stack" onSubmit={(e) => { e.preventDefault(); void submit('settings') }}>
      <Checkbox disabled={busy} checked={form.enabled} onChange={(enabled) => change(enabled ? { enabled } : { ...editSettings(data.settings), enabled, schedule: false })}>启用内置 AI</Checkbox>
      {form.enabled && <fieldset className="stack ai-fields" disabled={busy}>
        <TextField type="url" label="模型服务地址" value={form.baseUrl} required={form.enabled} placeholder="https://…/v1" onChange={(baseUrl) => { change({ baseUrl }); setModels([]) }} />
        <TextField label="API Key" type="password" value={form.apiKey} autoComplete="new-password" placeholder={form.hasKey ? '已保存，留空沿用' : '仅发送到服务端'} onChange={(apiKey) => { change({ apiKey }); setModels([]) }} />
        <TextField label="模型" list="ai-models" value={form.model} required={form.enabled} onChange={(model) => change({ model })} placeholder="填写或从列表选择，需支持工具调用" />
        <datalist id="ai-models">{models.map((model) => <option key={model} value={model} />)}</datalist>
        <div className="inline">
          <Button disabled={!form.baseUrl} onClick={() => void submit('models')}>获取模型</Button>
          <Button disabled={!form.baseUrl || !form.model} onClick={() => void submit('test')}>测试连接</Button>
        </div>
        <h3 className="ai-divider">内置 AI 可查看的范围</h3>
        <Authorization data={data} focusDevice={focusDevice} value={form.scope} onChange={(scope) => change({ scope })} />
        <div className="ai-divider"><Checkbox disabled={!form.enabled} checked={form.schedule} onChange={(schedule) => change({ schedule })}>每天自动分析，只生成待审建议</Checkbox></div>
        {form.schedule && <div className="fields">
          <TextField required type="time" label="运行时间" value={form.time} onChange={(time) => change({ time })} />
          <TextField required label="时区" value={form.timezone} placeholder="Asia/Shanghai" onChange={(timezone) => change({ timezone })} />
        </div>}
      </fieldset>}
      {(form.enabled || data.settings.enabled) && <div className="inline"><Button kind="primary" type="submit" busy={busy}>保存内置 AI 设置</Button><span className="hint">更改授权可能使提案失效</span></div>}
    </form>
  )
}

function MCPSettings({ data, saving }: SettingsProps) {
  const [enabled, setEnabled] = useState(data.settings.mcpEnabled)
  const [save, busy] = useAction(async () => {
    await saveSettings(settingsBody({ ...editSettings(data.settings), mcpEnabled: enabled }, data.settings), saving)
    toast({ text: enabled ? 'MCP 已启用' : 'MCP 已关闭' })
  })
  return <section className="ai-panel stack">
    <Checkbox checked={enabled} disabled={busy} onChange={setEnabled}>允许外部 MCP 客户端接入</Checkbox>
    {enabled !== data.settings.mcpEnabled && <div className="inline">
      <Button busy={busy} kind="primary" onClick={() => void save()}>{enabled ? '启用 MCP' : '关闭 MCP'}</Button>
      {!enabled && <span className="hint">关闭后相关待审提案失效</span>}
    </div>}
    <Tokens data={data} canIssue={enabled && data.settings.mcpEnabled} />
  </section>
}

function Tokens({ data, canIssue }: { data: Workspace; canIssue: boolean }) {
  const [create, setCreate] = useState(false)
  const [revoke, setRevoke] = useState<Token>()
  const [remove] = useAction(async () => { await aiPost('revoke', { id: revoke?.id }); toast({ text: '令牌已撤销' }) })
  if (!canIssue && !data.tokens.length) return null
  return (
    <div className="stack">
      <header className="inline"><h2 className="grow">MCP 令牌</h2>
        {canIssue && <Button onClick={() => setCreate(true)}><KeyRound size={15} aria-hidden />新建令牌</Button>}
      </header>
      {canIssue ? <>
        <p className="break">Streamable HTTP · <code>{globalThis.location?.origin}/mcp</code></p>
        <p className="hint">远程接入必须使用 HTTPS。每个客户端使用独立的 Bearer 令牌。</p>
      </> : <p className="hint">关闭 MCP 不会撤销令牌，重新启用后未撤销的令牌仍可使用。</p>}
      {data.tokens.map((t) => (
        <article key={t.id} className="stack ai-divider">
          <div className="inline"><strong className="grow break">{t.name}</strong><span className="tag">{t.write ? '可提交提案' : '只读'}</span>
            <Button kind="danger" aria-label={`撤销 ${t.name}`} onClick={() => setRevoke(t)}>撤销</Button>
          </div>
          <p className="hint">{t.id} · {scopeText(data, t.scope)}</p>
          {data.devices.map((d) => {
            const { traffic, submit } = permissions(data, t, d.id)
            return <div className="inline small" key={d.id}><strong className="grow">{d.name}</strong>
              <span>流量权限 {traffic ? '✓' : '—'}</span><span>提交权限 {submit ? '✓' : '—'}</span>
            </div>
          })}
        </article>
      ))}
      {canIssue && create && <IssueToken data={data} close={() => setCreate(false)} />}
      {revoke && <FormDialog title="撤销令牌？" description={`“${revoke.name}”将无法再连接，相关待审提案可能失效。`} danger submit="撤销令牌" onClose={() => setRevoke(undefined)} onSubmit={remove} />}
    </div>
  )
}

function IssueToken({ data, close, focusDevice }: { data: Workspace; close: () => void; focusDevice?: string }) {
  const issuing = useRef(false)
  const [secret, setSecret] = useState('')
  const [name, setName] = useState('')
  const [scope, setScope] = useState<Scope>({ instances: [], devices: [], days: 7, allTraffic: false })
  const [write, setWrite] = useState(false)
  const [issue, busy] = useAction(async () => {
    const { token } = await aiPost<{ token: string }>('token', { name: name.trim(), scope, write })
    setSecret(token)
  })
  if (secret) return <Secret token={secret} close={close} />
  // Keep the form mounted until the one-time secret takes over, including same-tick dismissals.
  async function submit() {
    if (issuing.current) return false
    issuing.current = true
    if (!(await issue())) issuing.current = false
    return false
  }
  return (
    <FormDialog title="新建 MCP 令牌" description="客户端能读取授权内的完整域名。默认只读，允许提交也不能审批或发布。"
      disabled={busy || !name.trim()} submit="签发令牌" onSubmit={submit} onClose={() => { if (!issuing.current) close() }}>
      <div className="stack" inert={busy}>
        <TextField label="客户端名称" required autoFocus={!focusDevice} value={name} onChange={setName} />
        <Authorization data={data} focusDevice={focusDevice} value={scope} onChange={setScope} />
        <Checkbox checked={write} onChange={setWrite}>允许提交策略草案和分流提案</Checkbox>
      </div>
    </FormDialog>
  )
}

function Secret({ token, close }: { token: string; close: () => void }) {
  const [copied, setCopied] = useState(false)
  return (
    <Dialog title="保存令牌" onClose={close} description="只在这里显示一次。请放入客户端的 Authorization: Bearer 请求头，不要写进 URL。"
      footer={<><Button onClick={async () => setCopied(await copyText(token))}>{copied ? <Check size={15} /> : <Copy size={15} />}{copied ? '已复制' : '复制令牌'}</Button><span className="grow" /><Button kind="primary" onClick={close}>已保存</Button></>}>
      <Field label="令牌">{(id) => <input id={id} className="input" readOnly autoComplete="off" value={token} onFocus={(e) => e.target.select()} />}</Field>
    </Dialog>
  )
}

function LayerSettings({ data }: { data: Workspace }) {
  const draft = useDraft()
  const [devices, setDevices] = useState<string[]>([])
  const [create, busy] = useAction(async () => {
    if (await stageBindings(data, draft.data, devices)) toast({ text: '已写入草稿，检查后请在页面下方发布' })
  })
  const staged = draft.data?.config.layers.find((l) => l.id === AI_LAYER)
  const { canEdit } = readiness(data, '', draft.isSuccess ? draft.data : undefined)
  const [resetRevision, setResetRevision] = useState<number>()
  const [reset] = useAction(async () => {
    await aiPost('reset-layer', { revision: resetRevision, confirm: true })
    toast({ text: '已将清空操作写入草稿，请检查后人工发布' })
  })
  const count = staged?.overlay.sections?.length ?? 0
  const affected = draft.data?.config.devices.filter((d) => d.layers?.includes(AI_LAYER)).map((d) => d.name) ?? []
  return (
    <section className="ai-panel stack">
      <header><h2>AI 专用层</h2><p className="hint">这是规则生效的范围，与读取流量的授权分开。创建后仍需人工发布草稿。</p></header>
      {data.layer || staged ? <>
        <p>{data.layer ? '已发布' : '草稿待发布'} · 规则只读，可按设备停用或复制为人工覆盖。</p>
        <div className="inline"><Link className="button" to={`/traffic?tab=mine&layer=${AI_LAYER}`}>预览专用层</Link><Link to="/devices">管理设备</Link></div>
        {data.layer && count > 0 && <>
          <p className="hint">规则失效时可清空全部 AI 例外，人工发布后再重新分析。{data.dirty && '请先处理未发布的草稿。'}</p>
          <div><Button kind="danger" disabled={!canEdit} onClick={() => setResetRevision(draft.data?.revision)}>清空专用层</Button></div>
        </>}
        {resetRevision !== undefined && <FormDialog title="清空全部 AI 例外？" submit="确认写入草稿" danger onClose={() => setResetRevision(undefined)} onSubmit={reset}
          disabled={!canEdit || draft.data?.revision !== resetRevision}
          description={`将从草稿移除全部 ${count} 条 AI 例外，包括仍有效的规则。保留人工规则和设备选择。检查并人工发布前，线上配置不变。`}>
          <p className="break">启用该层的设备：{affected.join('、') || '无'}</p>
        </FormDialog>}
      </> : <>
        <Selection label="启用专用层的设备" list={data.devices} selected={devices} onChange={setDevices} />
        <div><Button busy={busy} disabled={!canEdit || !devices.length} onClick={() => void create()}>创建专用层草稿</Button></div>
        {data.dirty && <p className="hint">请先处理未发布的草稿，再创建专用层。</p>}
      </>}
    </section>
  )
}
