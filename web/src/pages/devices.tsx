import { Copy, Pencil, Plus } from 'lucide-react'
import { useState } from 'react'
import { api, changeDraft, refresh, useAction, useDeviceLink, useDraft, useStatus } from '../lib/data'
import { ago, copyText, fullTime, hasTime, newId } from '../lib/format'
import { AI_LAYER } from '../lib/layers'
import { toast } from '../lib/toast'
import type { Config, Device, DeviceStatus } from '../lib/types'
import { Button, Checkbox, Empty, FormDialog, IconButton, Loading, More, PageHeader, TextField } from '../ui'

export function DevicesPage() {
  const draft = useDraft()
  const status = useStatus()
  const [editing, setEditing] = useState<Device | null>(null)
  if (!draft.data) return <Loading error={draft.error} />
  const c = draft.data.config
  const create = () => setEditing({ id: newId(), name: '', layers: c.layers.filter((l) => l.id !== AI_LAYER).map((l) => l.id), format: 'mihomo' })
  const add = <Button kind="primary" onClick={create}><Plus size={16} aria-hidden />添加设备</Button>
  return (
    <>
      <PageHeader title="设备" actions={c.devices.length ? add : undefined}>
        每台设备一个固定的订阅链接，适用于 mihomo 内核的客户端，例如 Nikki。以后改机场和线路，都不用换链接。
      </PageHeader>
      {c.devices.length ? (
        <div className="list">
          {c.devices.map((d) => <DeviceItem key={d.id} d={d} c={c} status={status.data?.devices.find((x) => x.id === d.id)} onEdit={() => setEditing(d)} />)}
        </div>
      ) : <Empty title="还没有设备" action={add}>添加后会得到一个订阅链接，填到路由器或客户端里。</Empty>}
      {c.devices.length > 0 && (
        <p className="hint" style={{ marginTop: 18, maxWidth: '68ch' }}>
          在客户端的面板里给某一类手动选过线路的，会以那里的选择为准。选回“默认”，就重新跟随这里的设置。
        </p>
      )}
      {editing && <DeviceDialog device={editing} c={c} exists={c.devices.some((d) => d.id === editing.id)} onClose={() => setEditing(null)} />}
    </>
  )
}

export function CopyLink({ id }: { id: string }) {
  const link = useDeviceLink(id)
  return (
    <Button kind="quiet" disabled={!link.data} onClick={async () => {
      const ok = await copyText(location.origin + link.data!.path)
      toast(ok ? { text: '已复制订阅链接' } : { text: '没能复制，请到设备页手动选中链接', error: true })
    }}><Copy size={14} aria-hidden />复制链接</Button>
  )
}

function DeviceItem({ d, c, status, onEdit }: { d: Device; c: Config; status?: DeviceStatus; onEdit: () => void }) {
  const link = useDeviceLink(d.id)
  const url = link.data ? location.origin + link.data.path : ''
  const without = c.layers.filter((l) => !d.layers?.includes(l.id)).map((l) => l.name)
  return (
    <div className="item stack" style={{ padding: '16px 0', gap: 10 }}>
      <div className="inline">
        <div className="grow">
          <div className="row" style={{ minHeight: 0, padding: 0 }}><span className="title">{d.name}
            {!status?.ready && <span className="tag warn">发布后可用</span>}
            {status?.error && <span className="tag warn">没有更新</span>}
          </span></div>
          <p className="muted small">
            {without.length > 0 && `没有使用 ${without.join('、')} · `}
            {status?.ready && <><span title={fullTime(status.at)}>{ago(status.at)}生成</span> · <span title={fullTime(status.fetchedAt)}>{hasTime(status.fetchedAt) ? `设备${ago(status.fetchedAt)}拉取` : '设备还没有拉取过'}</span></>}
          </p>
        </div>
        <IconButton label={`编辑 ${d.name}`} onClick={onEdit}><Pencil size={16} /></IconButton>
      </div>
      <div className="link-box">
        <code className="grow truncate">{url || '…'}</code>
        <CopyLink id={d.id} />
      </div>
      {!!status?.notes.length && (
        <details className="small muted">
          <summary>{status.notes.length} 项提示，不影响使用</summary>
          <ul className="pairs" style={{ marginTop: 6 }}>{status.notes.map((n, i) => <li key={i} className="break">{n}</li>)}</ul>
        </details>
      )}
    </div>
  )
}

function DeviceDialog({ device, c, exists, onClose }: { device: Device; c: Config; exists: boolean; onClose: () => void }) {
  const [d, setD] = useState(device)
  const [resetting, setResetting] = useState(false)
  const layers = d.layers ?? []
  const [reset] = useAction(async () => {
    await api('POST', `/devices/${d.id}/link`)
    refresh('link')
    toast({ text: '已换成新链接，记得更新到设备上' })
  })
  if (resetting) {
    return <FormDialog danger title={`重置 ${device.name} 的链接？`} submit="重置" onClose={onClose} onSubmit={reset} description="旧链接会立即失效，需要在设备上换成新链接。链接泄露时才需要这样做。" />
  }
  const save = () => {
    const next = { ...d, name: d.name.trim() }
    return changeDraft((x) => ({ ...x, devices: exists ? x.devices.map((o) => (o.id === d.id ? next : o)) : [...x.devices, next] }), `${exists ? '已保存' : '已添加'} ${next.name}`)
  }
  const remove = async () => {
    if (await changeDraft((x) => ({ ...x, devices: x.devices.filter((o) => o.id !== d.id) }), `已删除 ${device.name}，发布后链接失效`)) onClose()
  }
  return (
    <FormDialog title={exists ? `编辑 ${device.name}` : '添加设备'} submit={exists ? '保存' : '添加'} disabled={!d.name.trim()} onClose={onClose} onSubmit={save}
      extra={exists && <><Button kind="danger" onClick={() => void remove()}>删除</Button><Button onClick={() => setResetting(true)}>重置链接</Button></>}>
      <TextField label="名称" value={d.name} required autoFocus onChange={(name) => setD({ ...d, name })} placeholder="路由器" />
      {(c.layers.length > 1 || c.layers.some((l) => l.id === AI_LAYER)) && (
        <More open={c.layers.some((l) => !layers.includes(l.id))}>
          <div className="field">
            <span className="label">这台设备使用哪些规则</span>
            {c.layers.map((l) => (
              <Checkbox key={l.id} checked={layers.includes(l.id)} onChange={(on) => setD({ ...d, layers: on ? [...layers, l.id] : layers.filter((x) => x !== l.id) })}>{l.name}</Checkbox>
            ))}
            <p className="hint">{c.layers.some((l) => l.id === AI_LAYER) ? '新设备默认不使用 AI 专用层。' : '默认全部使用。'}想让某台设备的分流和别的不同，可以在“流量 › 我的规则”里再加一层，只给它勾选。</p>
          </div>
        </More>
      )}
    </FormDialog>
  )
}
