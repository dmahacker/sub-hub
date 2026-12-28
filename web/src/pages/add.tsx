import { Check, Search } from 'lucide-react'
import { useState } from 'react'
import { addFile, addServices, categoryOf, GROUPS, searchServices, SERVICES, type Service } from '../lib/catalog'
import { condition, conditionRules, nameFor, type Kind } from '../lib/conditions'
import { newId, plain, sectionName, targetLabel } from '../lib/format'
import { AI_LAYER } from '../lib/layers'
import { addCategory, addRules, enableCategory, enableSection, setTargets } from '../lib/overlay'
import type { View } from '../lib/types'
import { Button, Choices, Dialog, Dot, FormDialog, TextField } from '../ui'
import { ConditionInput, SitesNow } from './condition'
import { decode, destinations } from './editing'
import type { Editing } from './sections'

const tabs = [['services', '选服务'], ['site', '填网站'], ['other', '其他条件'], ['file', '规则文件']] as const
type Tab = (typeof tabs)[number][0]
const others: Kind[] = ['ip', 'port', 'app', 'country', 'keyword']

/** Sends more traffic somewhere: services by name, sites, or anything else. */
export function AddDialog({ v, e, site, onClose }: { v: View; e: Editing; site?: string; onClose: () => void }) {
  const [tab, setTab] = useState<Tab>(site ? 'site' : 'services')
  const [picked, setPicked] = useState<Service[]>([])
  const [sites, setSites] = useState(condition('site', site))
  const [other, setOther] = useState(condition('ip'))
  const [url, setUrl] = useState('')
  const [name, setName] = useState('')
  const [to, setTo] = useState('')
  const d = tab === 'site' ? sites : other
  const { rules, bad } = conditionRules(d)
  const link = /^https?:\/\/\S+\.\S+/.test(url.trim()) ? url.trim() : ''
  const suggested = tab === 'file' ? (link ? sectionName('', link).replace(/\.\w+$/, '') : '') : nameFor(rules)
  const wanted = name.trim() || suggested
  const there = v.categories.find((x) => x.name === wanted || plain(x.name) === wanted)
  const label = there?.name ?? wanted
  const taken = tab !== 'services' && (e.c.lines.some((l) => l.name === wanted) || there?.name === v.final || there?.origin === AI_LAYER)
  const target = decode(to)
  const submit = () => {
    if (tab === 'services') return e.edit((c, layer) => addServices(c, layer, picked, target, v, e.order), `${picked.map((s) => s.name).join('、')} 改走 ${targetLabel(target, e.c).text}`)
    if (tab === 'file') return e.edit((c, layer) => addFile(c, layer, label, link, target, v, e.order), `${wanted} 改走 ${targetLabel(target, e.c).text}`)
    return e.edit((c, layer) => {
      const next = there ? setTargets(c, layer, [label], target) : addCategory(enableCategory(c, layer, label), layer, label, target)
      return addRules(next, layer, newId('own:'), label, rules, e.order)
    }, `${wanted} 改走 ${targetLabel(target, e.c).text}`)
  }
  const nothing = tab === 'services' ? !picked.length : tab === 'file' ? !link : !rules.length || bad.length > 0
  return (
    <FormDialog wide title="添加" submit="添加" onClose={onClose} onSubmit={submit} disabled={nothing || taken || !to}>
      <div className="tabs" role="tablist" style={{ margin: 0 }}>
        {tabs.map(([id, text]) => <button key={id} type="button" role="tab" aria-selected={tab === id} onClick={() => { setTab(id); setName('') }}>{text}</button>)}
      </div>
      {tab === 'services' ? <Services v={v} e={e} picked={picked} onPick={setPicked} onSite={(text) => { setSites({ ...sites, text }); setTab('site') }} /> : (
        <>
          {tab === 'file' ? <TextField label="链接" type="url" autoFocus value={url} onChange={setUrl} placeholder="https://…/rules.list" hint="别人整理好的 .list 规则文件。会保存在服务器上，每天更新。" />
            : <ConditionInput key={tab} d={d} onChange={tab === 'site' ? setSites : setOther} kinds={tab === 'site' ? undefined : others} autoFocus={tab === 'site'} />}
          {tab === 'site' && <SitesNow text={sites.text} c={e.c} />}
          {(tab === 'file' ? !!link : rules.length > 0) && <TextField label="名称" value={name} onChange={setName} placeholder={suggested}
            hint={taken ? <span className="error-text">这个名字已经有别的用途了，请换一个</span> : there ? '已有这个分类，会加到里面，整个分类一起改走下面选的线路。' : '在流量页上显示的名字，可以不填。'} />}
        </>
      )}
      <Choices label="走哪里" value={to} options={destinations(e.c)} onChange={setTo} />
    </FormDialog>
  )
}

function Services({ v, e, picked, onPick, onSite }: { v: View; e: Editing; picked: Service[]; onPick: (s: Service[]) => void; onSite: (text: string) => void }) {
  const [q, setQ] = useState('')
  const [group, setGroup] = useState('常用')
  const found = q.trim() ? searchServices(q) : SERVICES.filter((s) => (group === '常用' ? s.popular : s.group === group))
  const toggle = (s: Service) => onPick(picked.includes(s) ? picked.filter((x) => x !== s) : [...picked, s])
  return (
    <>
      <div className="search first">
        <Search size={16} aria-hidden />
        <input className="input" type="search" autoFocus aria-label="搜索服务" placeholder="搜索服务，例如 spotify" value={q} onChange={(ev) => setQ(ev.target.value)} onKeyDown={(ev) => {
          if (ev.key !== 'Enter') return
          ev.preventDefault() // picks instead of submitting
          if (found.length === 1) toggle(found[0])
        }} />
      </div>
      {!q.trim() && <Choices label="类别" hideLabel value={group} options={['常用', ...GROUPS].map((g) => ({ value: g, label: g }))} onChange={setGroup} />}
      <div className="services">
        {found.map((s) => {
          const at = categoryOf(s, v)
          const to = at && targetLabel(at.target, e.c)
          return (
            <button key={s.id} type="button" className="service" aria-pressed={picked.includes(s)} onClick={() => toggle(s)}>
              <span className="grow"><strong>{s.name}</strong>{to && <span className="muted small inline"><Dot color={to.color ?? at.target.kind} />现在走{to.text}</span>}</span>
              {picked.includes(s) && <Check size={16} aria-hidden />}
            </button>
          )
        })}
      </div>
      {!found.length && <p className="muted">没有这个服务。<Button kind="quiet" onClick={() => onSite(/[.]/.test(q) ? q.trim() : '')}>直接填它的网址</Button></p>}
      {picked.length > 0 && <p className="muted small">已选 {picked.map((s) => s.name).join('、')}</p>}
    </>
  )
}

/** What was deleted from the rule library, and can come back. */
export function removed(e: Editing) {
  const o = e.c.layers.find((l) => l.id === e.layer)?.overlay
  return [
    ...(o?.categories ?? []).filter((x) => x.op === 'disable').map((x) => ({ id: x.name, name: plain(x.name), restore: () => e.edit((c, layer) => enableCategory(c, layer, x.name), `已恢复 ${plain(x.name)}`) })),
    ...(o?.sections ?? []).filter((x) => x.op === 'disable').map((x) => ({ id: x.id, name: sectionName(x.id).replace(/\.list$/, ''), restore: () => e.edit((c, layer) => enableSection(c, layer, x.id), `已恢复 ${sectionName(x.id)}`) })),
  ]
}

export function RemovedDialog({ e, onClose }: { e: Editing; onClose: () => void }) {
  const list = removed(e)
  return (
    <Dialog title="已删除的分类" description="这些网站现在按其他分类处理。恢复后，会回到原来的分类和线路。" onClose={onClose}>
      <ul className="list">
        {list.map((x) => (
          <li key={x.id} className="item inline" style={{ minHeight: 48 }}><span className="grow">{x.name}</span><Button onClick={() => void x.restore().then((ok) => ok && list.length === 1 && onClose())}>恢复</Button></li>
        ))}
      </ul>
    </Dialog>
  )
}
