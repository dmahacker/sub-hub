import { ArrowLeft } from 'lucide-react'
import { useState } from 'react'
import { Link } from 'react-router'
import { api, changeDraft, queries, refresh, useAction, useDraft, useGeo, useSettings } from '../lib/data'
import { ago, bytes, hasTime } from '../lib/format'
import { toast } from '../lib/toast'
import type { Config, GeoStatus, Settings } from '../lib/types'
import { Button, Checkbox, Loading, PageHeader, TextField } from '../ui'
import { Block } from './settings'

/** What works without ever being opened. */
export function AdvancedPage() {
  const draft = useDraft()
  const settings = useSettings()
  if (!draft.data || !settings.data) return <Loading error={draft.error ?? settings.error} />
  const c = draft.data.config
  return (
    <>
      <p><Link className="back" to="/settings"><ArrowLeft size={15} aria-hidden />设置</Link></p>
      <PageHeader title="高级">测速和下载方式。默认值适合大多数情况。</PageHeader>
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
    <Block title="测速" hint="仅用于跟随全局的线路。可在编辑线路时单独选择健康检查策略。发布后由设备测速。">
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
