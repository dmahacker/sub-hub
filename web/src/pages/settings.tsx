import { useState, type ReactNode } from 'react'
import { signOut } from '../app'
import { api, changeDraft, queries, refresh, useAction, useDraft, useGeo, useHistory, useSettings } from '../lib/data'
import { ago, bytes, fullTime, hasTime } from '../lib/format'
import { guideHidden, hideGuide } from '../lib/guide'
import { toast } from '../lib/toast'
import type { Config, GeoStatus, Settings, Version } from '../lib/types'
import { Button, Checkbox, FormDialog, Loading, PageHeader, SelectField, TextField } from '../ui'

function Block({ title, hint, children }: { title: string; hint?: ReactNode; children: ReactNode }) {
  return (
    <section className="block">
      <div><h2>{title}</h2>{hint && <p>{hint}</p>}</div>
      <div className="stack" style={{ justifyItems: 'start' }}>{children}</div>
    </section>
  )
}

export function SettingsPage() {
  const draft = useDraft()
  const settings = useSettings()
  const [guide, setGuide] = useState(guideHidden)
  if (!draft.data || !settings.data) return <Loading error={draft.error ?? settings.error} />
  const c = draft.data.config
  return (
    <>
      <PageHeader title="设置" />
      <Block title="默认线路" hint="没有单独指定去向的流量走这里。发布后生效。">
        <div style={{ width: 'min(320px, 100%)' }}>
          <SelectField label="线路" value={c.defaultLine} placeholder={c.lines.length ? '请选择' : '还没有线路'} disabled={!c.lines.length}
            options={c.lines.map((l) => ({ value: l.id, label: l.name, color: l.color }))}
            onChange={(id) => void changeDraft((x) => ({ ...x, defaultLine: id }), '已修改默认线路')} />
        </div>
      </Block>
      <TestOptions key={JSON.stringify(c.test)} c={c} />
      <Proxy key={settings.data.proxy} s={settings.data} />
      <Geo s={settings.data} />
      <History />
      <Password />
      <Block title="备份" hint="包含所有来源、规则和设备链接。文件里有机场链接和节点密码，请妥善保管。">
        <a className="button" href="/api/backup" download>下载备份</a>
      </Block>
      <Block title="其他">
        {guide && <Button onClick={() => { hideGuide(false); setGuide(false); toast({ text: '引导会显示在来源页，完成所有步骤后自动消失' }) }}>重新显示引导</Button>}
        <Button onClick={() => void signOut()}>退出登录</Button>
      </Block>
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
    toast({ text: '已保存出站代理' })
  })
  return (
    <Block title="出站代理" hint="服务器连不上 GitHub 或机场时使用。每个来源和规则可以单独选择用不用。立即生效。">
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
      toast({ text: 'GEO 数据已更新' })
    } finally {
      refresh('geo', 'status')
    }
  })
  const [setUse] = useAction(async (geoUseProxy: boolean) => {
    await api('PUT', '/settings', { ...s, geoUseProxy })
    await queries.invalidateQueries({ queryKey: ['settings'] })
  })
  return (
    <Block title="GEO 数据" hint="只用来在发布前检查 GEOIP 这类规则。没有它也能发布，设备用的是自己的数据。">
      <ul className="pairs">
        {geo.data?.map((g) => <li key={g.name}><span style={{ width: 80 }}>{g.type}</span><span className="muted">{hasTime(g.at) ? `${ago(g.at)}更新，${bytes(g.size)}` : '未下载'}</span></li>)}
      </ul>
      <Checkbox checked={s.geoUseProxy} onChange={(v) => void setUse(v)}>下载时使用出站代理</Checkbox>
      <Button busy={busy} onClick={() => void update()}>{geo.data?.some((g) => hasTime(g.at)) ? '更新' : '下载'}</Button>
    </Block>
  )
}

function History() {
  const history = useHistory()
  const [chosen, setChosen] = useState<Version | null>(null)
  const [rollback] = useAction(async () => {
    await api('POST', `/history/${chosen?.version}`)
    await queries.invalidateQueries({ queryKey: ['draft'] })
    refresh()
    toast({ text: '已恢复并重新发布' })
  })
  return (
    <Block title="发布历史" hint="保留最近 20 次。恢复的是线路、规则和设备，节点仍用现在的缓存。">
      {history.data?.length ? (
        <ul className="pairs scroll" style={{ width: '100%' }}>
          {history.data.map((v, i) => (
            <li key={v.version}>
              <span title={fullTime(v.at)}>{ago(v.at)}</span><span className="muted">第 {v.version} 次</span>
              {i === 0 ? <span className="tag accent">正在使用</span> : <Button kind="quiet" onClick={() => setChosen(v)}>恢复</Button>}
            </li>
          ))}
        </ul>
      ) : <p className="muted">还没有发布过。</p>}
      {chosen && <FormDialog title={`恢复到第 ${chosen.version} 次发布？`} submit="恢复并发布" onClose={() => setChosen(null)} onSubmit={rollback} description="会立即影响所有设备的订阅，未发布的改动会丢失。" />}
    </Block>
  )
}

function Password() {
  const [current, setCurrent] = useState('')
  const [next, setNext] = useState('')
  const [save, busy] = useAction(async () => {
    await api('POST', '/password', { current, next })
    setCurrent('')
    setNext('')
    toast({ text: '密码已修改，其他地方的登录已失效' })
  })
  return (
    <Block title="修改密码">
      <form className="stack" style={{ width: '100%', justifyItems: 'start' }} onSubmit={(e) => { e.preventDefault(); void save() }}>
        <div className="fields" style={{ width: '100%' }}>
          <TextField label="当前密码" type="password" autoComplete="current-password" required value={current} onChange={setCurrent} />
          <TextField label="新密码" type="password" autoComplete="new-password" required minLength={10} value={next} onChange={setNext} hint="至少 10 个字符。" />
        </div>
        <Button type="submit" busy={busy}>修改</Button>
      </form>
    </Block>
  )
}
