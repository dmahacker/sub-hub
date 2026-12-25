import { ArrowLeft } from 'lucide-react'
import { useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { api, changeDraft, queries, refresh, useAction, useDraft, useGeo, useSettings, useView } from '../lib/data'
import { ago, bytes, hasTime, layerName } from '../lib/format'
import { toast } from '../lib/toast'
import type { Config, GeoStatus, Settings, View } from '../lib/types'
import { Button, Checkbox, Loading, Notice, PageHeader, SelectField, TextField } from '../ui'
import { makeEditing } from './editing'
import { MatchForm } from './match'
import { Order } from './order'
import { RulesTab } from './rules'
import { Block } from './settings'
import { Problems } from './traffic'

const tabs = [['', '测速和网络'], ['order', '匹配顺序'], ['rules', '规则库和规则层']] as const

/** What works without ever being opened. */
export function AdvancedPage() {
  const [params, setParams] = useSearchParams()
  const tab = params.get('tab') ?? ''
  return (
    <>
      <p><Link className="back" to="/settings"><ArrowLeft size={15} aria-hidden />设置</Link></p>
      <PageHeader title="高级">平时用不到。这里的默认值适合大多数情况。</PageHeader>
      <div className="tabs" role="tablist">
        {tabs.map(([id, label]) => <button key={id} type="button" role="tab" aria-selected={tab === id} onClick={() => setParams(id ? { tab: id } : {})}>{label}</button>)}
      </div>
      {tab === 'order' ? <OrderTab /> : tab === 'rules' ? <RulesTab /> : <Network />}
    </>
  )
}

function Network() {
  const draft = useDraft()
  const settings = useSettings()
  if (!draft.data || !settings.data) return <Loading error={draft.error ?? settings.error} />
  const c = draft.data.config
  return (
    <>
      <TestOptions key={JSON.stringify(c.test)} c={c} />
      <Proxy key={settings.data.proxy} s={settings.data} />
      <Geo s={settings.data} />
    </>
  )
}

function TestOptions({ c }: { c: Config }) {
  const [f, setF] = useState({ url: c.test.url, interval: String(c.test.interval), tolerance: String(c.test.tolerance) })
  const next = { url: f.url.trim(), interval: Number(f.interval), tolerance: Number(f.tolerance) }
  return (
    <Block title="测速" hint="设备用它判断哪个节点最快。测速在设备上进行。发布后生效。">
      <form className="stack" style={{ width: '100%', justifyItems: 'start' }} onSubmit={(e) => { e.preventDefault(); void changeDraft((x) => ({ ...x, test: next }), '已修改测速设置') }}>
        <div style={{ width: '100%' }}><TextField label="测速地址" type="url" required value={f.url} onChange={(url) => setF({ ...f, url })} /></div>
        <div className="fields">
          <TextField label="间隔（秒）" type="number" min={10} max={86400} required value={f.interval} onChange={(interval) => setF({ ...f, interval })} />
          <TextField label="容差（毫秒）" type="number" min={0} max={10000} required value={f.tolerance} onChange={(tolerance) => setF({ ...f, tolerance })} hint="快出这么多才切换。" />
        </div>
        <Button type="submit" disabled={JSON.stringify(next) === JSON.stringify(c.test)}>保存</Button>
      </form>
    </Block>
  )
}

function Proxy({ s }: { s: Settings }) {
  const [proxy, setProxy] = useState(s.proxy)
  const [save, busy] = useAction(async () => {
    await api('PUT', '/settings', { ...s, proxy: proxy.trim() })
    refresh('settings')
    toast({ text: '已保存代理' })
  })
  return (
    <Block title="下载时用的代理" hint="服务器连不上 GitHub 或机场时才需要。填好后，在机场和规则库的设置里选择是否使用。">
      <form className="stack" style={{ width: '100%', justifyItems: 'start' }} onSubmit={(e) => { e.preventDefault(); void save() }}>
        <div style={{ width: '100%' }}><TextField label="地址" value={proxy} onChange={setProxy} placeholder="http://127.0.0.1:7890" hint="支持 http 和 socks5。留空表示不用。" /></div>
        <Button type="submit" busy={busy} disabled={proxy.trim() === s.proxy}>保存</Button>
      </form>
    </Block>
  )
}

function Geo({ s }: { s: Settings }) {
  const geo = useGeo()
  const [update, busy] = useAction(async () => {
    try {
      await api<GeoStatus[]>('POST', '/geo/refresh')
      toast({ text: '数据已更新' })
    } finally {
      refresh('geo', 'status')
    }
  })
  const [setUse] = useAction(async (geoUseProxy: boolean) => {
    await api('PUT', '/settings', { ...s, geoUseProxy })
    await queries.invalidateQueries({ queryKey: ['settings'] })
  })
  return (
    <Block title="国家和地区数据" hint="只用来在发布前检查按国家或地区区分的规则。没有它也能发布，设备用的是自己的数据。">
      <ul className="pairs">
        {geo.data?.map((g) => <li key={g.name}><span style={{ width: 80 }}>{g.type}</span><span className="muted">{hasTime(g.at) ? `${ago(g.at)}更新，${bytes(g.size)}` : '未下载'}</span></li>)}
      </ul>
      <Checkbox checked={s.geoUseProxy} onChange={(v) => void setUse(v)}>下载时使用代理</Checkbox>
      <Button busy={busy} onClick={() => void update()}>{geo.data?.some((g) => hasTime(g.at)) ? '更新' : '下载'}</Button>
    </Block>
  )
}

function OrderTab() {
  const draft = useDraft()
  const [shown, setShown] = useState('all')
  const [target, setTarget] = useState('')
  const c = draft.data?.config
  const device = c?.devices.find((d) => d.id === shown)
  const layers = shown === 'all' || !c ? undefined : (device?.layers ?? [])
  const view = useView(layers)
  if (!c) return <Loading error={draft.error} />
  if (!c.base.url) return <p className="muted">还没有选规则库。</p>
  if (!view.data) return <Loading error={view.error} retry={() => void view.refetch()} />

  const pages = c.layers.filter((l) => !l.feed)
  const e = { ...makeEditing(c, view.data, layers, target), readOnly: shown === 'base' }
  const { layer } = e
  return (
    <>
      <p className="muted" style={{ marginBottom: 16 }}>从上往下匹配，先匹配到的生效。拖动可以调整先后。</p>
      <div className="toolbar">
        <SelectField label="查看" value={shown} onChange={setShown} options={[
          { value: 'all', label: '最终结果' }, { value: 'base', label: '只看规则库' },
          ...c.devices.map((d, i) => ({ value: d.id, label: `${d.name} 的结果`, separated: i === 0 })),
        ]} />
        <SelectField label="改动写入" value={layer} onChange={setTarget} disabled={!pages.length || shown === 'base'} placeholder="我的规则（自动新建）"
          options={pages.map((l) => ({ value: l.id, label: l.name }))} />
        {layer && shown !== 'base' && <Link className="button" to={`/settings/advanced/layers/${layer}`}>编辑这一层</Link>}
        <MatchForm c={c} layers={layers} detail />
      </div>
      {device && layer && !device.layers?.includes(layer) && <div className="notices"><Notice kind="warn">{device.name} 没有使用“{layerName(layer, c.layers)}”，写入这一层的改动对它无效。</Notice></div>}
      <Problems v={view.data} />
      <Order v={view.data} e={e} />
      <Skipped v={view.data} />
    </>
  )
}

function Skipped({ v }: { v: View }) {
  const list = Object.entries(v.skipped)
  if (!list.length) return null
  return <p className="hint" style={{ marginTop: 18 }}>有 {list.reduce((n, [, x]) => n + x, 0)} 条规则 mihomo 不支持，已跳过：{list.map(([type, n]) => `${type} ${n} 条`).join('，')}。</p>
}
