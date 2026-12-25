import { useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { changeDraft, queries, refresh, useDraft, useView } from '../lib/data'
import { layerName, plain, sectionName } from '../lib/format'
import { addLayer } from '../lib/layers'
import { dropStale, enableCategory, enableSection } from '../lib/overlay'
import type { Config, Match, Problem, View } from '../lib/types'
import { Button, Empty, Loading, Notice, PageHeader, SelectField } from '../ui'
import { Board } from './board'
import { MatchForm } from './match'
import { Order } from './order'
import { RulesTab } from './rules'
import type { Editing } from './sections'

const tabs = [['', '按线路'], ['order', '匹配顺序'], ['rules', '规则来源']] as const

export function TrafficPage() {
  const [params, setParams] = useSearchParams()
  const tab = params.get('tab') ?? ''
  const go = (to: string) => setParams(to ? { tab: to } : {})
  return (
    <>
      <PageHeader title="流量">{tab === 'order' ? '从上往下匹配，先匹配到的生效。拖动可以调整先后。' : '决定什么流量走哪条线路。'}</PageHeader>
      <div className="tabs" role="tablist">
        {tabs.map(([id, label]) => <button key={id} type="button" role="tab" aria-selected={tab === id} onClick={() => go(id)}>{label}</button>)}
      </div>
      {tab === 'rules' ? <RulesTab /> : <Split order={tab === 'order'} onSetup={() => go('rules')} />}
    </>
  )
}

function Split({ order: byOrder, onSetup }: { order: boolean; onSetup: () => void }) {
  const draft = useDraft()
  const [shown, setShown] = useState('all')
  const [target, setTarget] = useState('')
  const [match, setMatch] = useState<Match>()
  const c = draft.data?.config
  const device = c?.devices.find((d) => d.id === shown)
  const layers = shown === 'all' || !c ? undefined : (device?.layers ?? [])
  const view = useView(layers)
  if (!c) return <Loading error={draft.error} />
  if (!c.base.url) return <Empty title="先选一份基础规则" action={<Button kind="primary" onClick={onSetup}>去选择</Button>}>基础规则决定流量怎么分类，例如 ACL4SSR。选好后就能在这里给每一类指定线路。</Empty>
  if (!view.data) return <Loading error={view.error} retry={() => void view.refetch()} />

  const pages = c.layers.filter((l) => !l.feed)
  const layer = pages.some((l) => l.id === target) ? target : (pages.at(-1)?.id ?? '')
  const edit: Editing['edit'] = async (change, message, show) => {
    if (show) queries.setQueryData<View>(['view', layers ?? 'all'], (v) => v && show(v))
    const ok = await changeDraft((x) => {
      if (x.layers.some((l) => l.id === layer)) return change(x, layer)
      const made = addLayer(x, { name: '我的规则', overlay: {} }) // the first edit creates a layer
      return change(made.config, made.id)
    }, message)
    if (!ok) refresh('view')
    return ok
  }
  const above = layer ? c.layers.slice(c.layers.findIndex((l) => l.id === layer) + 1).map((l) => l.id) : []
  const order = view.data.sections.filter((s) => !above.includes(s.origin)).map((s) => s.id)
  const e: Editing = { c, layers, layer, readOnly: shown === 'base', above, order, edit }
  return (
    <>
      <div className="toolbar">
        <SelectField label="查看" value={shown} onChange={setShown} options={[
          { value: 'all', label: '最终结果' }, { value: 'base', label: '只看基础规则' },
          ...c.devices.map((d, i) => ({ value: d.id, label: `${d.name} 的结果`, separated: i === 0 })),
        ]} />
        <SelectField label="改动写入" value={layer} onChange={setTarget} disabled={!pages.length || shown === 'base'} placeholder="我的规则（自动新建）"
          options={pages.map((l) => ({ value: l.id, label: l.name }))} />
        {layer && shown !== 'base' && <Link className="button" to={`/traffic/layers/${layer}`}>编辑这一层</Link>}
        <MatchForm e={e} onMatch={setMatch} />
      </div>
      {device && layer && !device.layers?.includes(layer) && <div className="notices"><Notice kind="warn">{device.name} 没有使用“{layerName(layer, c.layers)}”，写入这一层的改动对它无效。</Notice></div>}
      <Problems v={view.data} c={c} />
      {byOrder ? <Order v={view.data} e={e} /> : <Board v={view.data} e={e} hit={match?.category} />}
      <Disabled e={e} />
      <Skipped v={view.data} />
      <p className="hint" style={{ marginTop: 18, maxWidth: '68ch' }}>
        如果在设备的面板上给某一类手动选过别的线路，会以设备上的选择为准。在面板里选回“默认”，就会重新跟随这里的设置。
      </p>
    </>
  )
}

function Problems({ v, c }: { v: View; c: Config }) {
  if (!v.problems.length) return null
  const blocking = v.problems.some((p) => p.blocking)
  const name = (p: Problem) => (v.categories.some((x) => x.name === p.object) ? plain(p.object) : plain(sectionName(p.object)))
  const editable = (p: Problem) => !p.blocking && p.change && c.layers.some((l) => l.id === p.layer && !l.feed)
  return (
    <div className="notices">
      <Notice kind={blocking ? 'error' : 'warn'}>
        <strong>需要处理</strong>{blocking ? '，处理前不会更新订阅' : '，不影响发布'}
        <ul>
          {v.problems.map((p, i) => (
            <li key={i}>
              <span className="grow">{name(p)}：{p.message}{p.layer && <span className="muted">（{layerName(p.layer, c.layers)}）</span>}</span>
              {editable(p) && <Button onClick={() => void changeDraft((x) => dropStale(x, p.layer!, p), '已移除失效的改动')}>移除这项改动</Button>}
            </li>
          ))}
        </ul>
      </Notice>
    </div>
  )
}

function Disabled({ e }: { e: Editing }) {
  const o = e.c.layers.find((l) => l.id === e.layer)?.overlay
  const categories = o?.categories?.filter((x) => x.op === 'disable') ?? []
  const sections = o?.sections?.filter((x) => x.op === 'disable') ?? []
  if (e.readOnly || !categories.length && !sections.length) return null
  return (
    <section style={{ marginTop: 26 }}>
      <h2>在“{layerName(e.layer, e.c.layers)}”里停用的</h2>
      <ul className="pairs" style={{ marginTop: 6 }}>
        {categories.map((x) => <li key={x.name}><span>{plain(x.name)}</span><Button kind="quiet" onClick={() => void e.edit((c, layer) => enableCategory(c, layer, x.name), `已恢复 ${plain(x.name)}`)}>恢复</Button></li>)}
        {sections.map((x) => <li key={x.id}><span>{sectionName(x.id)}</span><Button kind="quiet" onClick={() => void e.edit((c, layer) => enableSection(c, layer, x.id), `已恢复 ${sectionName(x.id)}`)}>恢复</Button></li>)}
      </ul>
    </section>
  )
}

function Skipped({ v }: { v: View }) {
  const list = Object.entries(v.skipped)
  if (!list.length) return null
  return <p className="hint" style={{ marginTop: 18 }}>有 {list.reduce((n, [, x]) => n + x, 0)} 条规则 mihomo 不支持，已跳过：{list.map(([type, n]) => `${type} ${n} 条`).join('，')}。</p>
}
