import { useQuery } from '@tanstack/react-query'
import { ArrowDown, ArrowUp, ChevronRight, Download, Pencil, Plus, Settings2, Trash2, Undo2 } from 'lucide-react'
import { useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { changeTotal, flatten, layerChanges, summary, type CategoryChange } from '../lib/changes'
import { conditionOf, describeRule } from '../lib/conditions'
import { api, changeDraft, useFeeds, useView } from '../lib/data'
import { newId, plain, routeId, sectionTitle, targetLabel } from '../lib/format'
import { AI_LAYER, copyAIRule, editableLayer } from '../lib/layers'
import { addRule, addRules, canCopyAIRule, disableSection, enableCategory, enableSection, removeRule, replaceRule, resetCategory, restoreCategory, restoreSection, setFinal, setTargets } from '../lib/overlay'
import type { Config, Layer, Overlay, View } from '../lib/types'
import { Button, Choices, Dot, Empty, FormDialog, IconButton, Loading, TextField } from '../ui'
import { AddDialog } from './add'
import { ConditionForm } from './category'
import { decode, destinations, encode, followers, makeEditing } from './editing'
import { Order } from './order'
import { FeedButtons, FeedError, LayerDialog, Library } from './rules'
import { RuleForm, type Editing } from './sections'
import { TextEditor } from './text'

const BASE = 'base'

/** The user's own rules: layers on top of the rule library, the upper ones win. */
export function MineTab({ c }: { c: Config }) {
  const [params, setParams] = useSearchParams()
  const [adding, setAdding] = useState(false)
  const pages = c.layers.filter(editableLayer)
  const top = pages.at(-1)
  const asked = params.get('layer') ?? ''
  const chosen = asked === BASE ? undefined : (c.layers.find((l) => l.id === asked) ?? top ?? c.layers.at(-1))
  const open = (layer: string) => setParams({ tab: 'mine', layer })
  const swap = (i: number, by: number) => void changeDraft((x) => {
    const layers = [...x.layers]
    ;[layers[i], layers[i + by]] = [layers[i + by], layers[i]]
    return { ...x, layers }
  }, '已调整上下顺序')
  return (
    <div className="mine-page">
      <nav className="layers" aria-label="规则的上下顺序">
        <p className="small muted">上面的盖住下面的</p>
        <ul>
          {!c.layers.length && <li className={asked === BASE ? '' : 'current'}><button type="button" onClick={() => setParams({ tab: 'mine' })}><strong>我的规则</strong><span className="muted small">还没有改动</span></button></li>}
          {c.layers.map((l, i) => (
            <li key={l.id} className={chosen?.id === l.id ? 'current' : ''}>
              <button type="button" aria-current={chosen?.id === l.id || undefined} onClick={() => open(l.id)}><strong>{l.name}</strong><span className="muted small"><LayerNote l={l} c={c} /></span></button>
              {l.id !== AI_LAYER && c.layers.length > 1 && (
                <span className="move">
                  <IconButton label={`${l.name} 上移`} disabled={i === c.layers.length - 1 || c.layers[i + 1].id === AI_LAYER} onClick={() => swap(i, 1)}><ArrowUp size={14} /></IconButton>
                  <IconButton label={`${l.name} 下移`} disabled={i === 0 || c.layers[i - 1].id === AI_LAYER} onClick={() => swap(i, -1)}><ArrowDown size={14} /></IconButton>
                </span>
              )}
            </li>
          )).reverse()}
          <li className={`library ${asked === BASE ? 'current' : ''}`}><button type="button" aria-current={asked === BASE || undefined} onClick={() => open(BASE)}><strong>规则库</strong><span className="muted small">别人整理好的，自动更新</span></button></li>
        </ul>
        <Button kind="quiet" onClick={() => setAdding(true)}><Plus size={15} aria-hidden />再加一层</Button>
      </nav>
      <div>
        {asked === BASE ? <LibraryPanel c={c} /> : chosen ? <LayerPanel key={chosen.id} l={chosen} c={c} isTop={chosen.id === top?.id} /> : <Nothing c={c} onImport={() => setAdding(true)} />}
      </div>
      {adding && <LayerDialog onClose={() => setAdding(false)} onAdded={open} />}
    </div>
  )
}

function LayerNote({ l, c }: { l: Layer; c: Config }) {
  const below = useView(c.layers.slice(0, c.layers.indexOf(l)).map((x) => x.id))
  const users = c.devices.filter((d) => d.layers?.includes(l.id)).map((d) => d.name)
  const what = l.feed ? '来自链接，自动更新' : below.data ? `${changeTotal(l.overlay, below.data, c.defaultLine)} 处改动` : '…'
  return users.length === c.devices.length ? what : `${what}，${users.length ? `只用于 ${users.join('、')}` : '没有设备使用'}`
}

function Nothing({ c, onImport }: { c: Config; onImport: () => void }) {
  const [adding, setAdding] = useState(false)
  const view = useView()
  if (!view.data) return <Loading error={view.error} />
  return (
    <>
      <Empty title="还没有自己的规则" action={<span className="inline"><Button kind="primary" onClick={() => setAdding(true)}><Plus size={16} aria-hidden />添加</Button><Button onClick={onImport}>导入或订阅别人的</Button></span>}>
        规则库没覆盖到的网站，或者你想换个走法的，在这里添加。规则库更新后，你的改动仍然有效。
      </Empty>
      {adding && <AddDialog v={view.data} e={makeEditing(c, view.data)} onClose={() => setAdding(false)} />}
    </>
  )
}

function LibraryPanel({ c }: { c: Config }) {
  const view = useView([])
  return (
    <div className="stack" style={{ gap: 24 }}>
      <Library c={c} />
      <section>
        <h2>规则库里有什么</h2>
        <p className="muted small" style={{ margin: '2px 0 10px' }}>没有加上你的改动时的样子，从上往下匹配。想改哪一处，在“按线路”里改，会记到你自己的规则里。</p>
        {view.data ? <Order v={view.data} e={{ ...makeEditing(c, view.data, []), readOnly: true }} /> : <Loading error={view.error} />}
      </section>
    </div>
  )
}

function LayerPanel({ l, c, isTop }: { l: Layer; c: Config; isTop: boolean }) {
  const [asText, setAsText] = useState(false)
  const [editing, setEditing] = useState(false)
  const feeds = useFeeds()
  const status = l.feed && feeds.data?.find((f) => f.url === l.feed?.url)
  const remote = useQuery({ queryKey: ['view', 'overlay', l.id, l.feed?.url], queryFn: () => api<Overlay>('GET', `/layers/${l.id}/overlay`), enabled: !!l.feed })
  const overlay = l.feed ? remote.data : l.overlay
  if (l.id === AI_LAYER) return (
    <>
      <header className="layer-head">
        <div className="grow"><h2>{l.name} <span className="tag">只读</span></h2>
          <p className="muted small">只收录你在<Link to="/ai?tab=proposals">提案</Link>里批准的改动。除后缀规则外，可展开分类后复制为人工覆盖。</p>
        </div>
        <Link className="button" to="/devices">按设备停用</Link>
      </header>
      <Changes l={l} o={l.overlay} c={c} />
    </>
  )
  return (
    <>
      <header className="layer-head">
        <div className="grow">
          <h2>{l.name}</h2>
          <p className="muted small break">{l.feed ? `来自 ${l.feed.url}。这里只能看；想改其中某处，写到自己的规则里并放在它上面。` : isTop ? '你在“按线路”里做的改动，也记在这里。' : '只有直接在这里改，才会记到这一层。'}</p>
        </div>
        <div className="inline">
          {l.feed ? <FeedButtons status={status} url={l.feed.url} /> : (
            <>
              <div className="switch" role="group" aria-label="显示方式">
                <button type="button" aria-pressed={!asText} onClick={() => setAsText(false)}>列表</button>
                <button type="button" aria-pressed={asText} onClick={() => setAsText(true)}>文本</button>
              </div>
              <a className="icon-button" href={`/api/layers/${l.id}/export`} download aria-label={`导出 ${l.name}`} title="导出为文件"><Download size={16} /></a>
            </>
          )}
          <IconButton label={`${l.name} 改名或删除`} onClick={() => setEditing(true)}><Settings2 size={16} /></IconButton>
        </div>
      </header>
      <FeedError status={status} />
      {asText ? <TextEditor l={l} /> : overlay ? <Changes l={l} o={overlay} c={c} /> : <Loading error={remote.error} />}
      {editing && <LayerDialog layer={l} onClose={() => setEditing(false)} />}
    </>
  )
}

function Changes({ l, o, c }: { l: Layer; o: Overlay; c: Config }) {
  const [params] = useSearchParams()
  const [q, setQ] = useState('')
  const [adding, setAdding] = useState(false)
  const [open, setOpen] = useState<string[]>(params.has('open') ? [params.get('open')!] : [])
  const at = c.layers.findIndex((x) => x.id === l.id)
  const ids = c.layers.slice(0, at + 1).map((x) => x.id)
  const below = useView(ids.slice(0, -1))
  const view = useView(ids)
  if (!below.data || !view.data) return <Loading error={below.error ?? view.error} />
  const e = { ...makeEditing(c, view.data, ids, l.id), readOnly: !editableLayer(l) }
  const all = layerChanges(o, below.data, c.defaultLine)
  const found = q.trim() ? layerChanges(o, below.data, c.defaultLine, q) : all
  return (
    <>
      <div className="toolbar">
        {all.length > 0 && <input className="input" type="search" aria-label="搜索改动" placeholder="搜索网站或分类" value={q} onChange={(ev) => setQ(ev.target.value)} />}
        <span className="grow" />
        {!e.readOnly && <Button kind="primary" onClick={() => setAdding(true)}><Plus size={16} aria-hidden />添加</Button>}
      </div>
      {found.length ? (
        <div className="list changes">
          {found.map((g) => (
            <Change key={g.name} g={all.find((x) => x.name === g.name)!} shown={g} v={view.data} below={below.data} e={e} covered={coveredBy(g, l, c)}
              open={!!q.trim() || open.includes(g.name)} onOpen={() => setOpen(open.includes(g.name) ? open.filter((x) => x !== g.name) : [...open, g.name])} />
          ))}
        </div>
      ) : <p className="muted">{q ? '这一层里没有。规则库自带的网站，用“按线路”里的查询找。' : '还没有改动。'}</p>}
      {adding && <AddDialog v={view.data} e={e} onClose={() => setAdding(false)} />}
    </>
  )
}

/** What an upper layer does to the same category, so that this one has no effect. */
function coveredBy(g: CategoryChange, l: Layer, c: Config): string {
  for (const x of c.layers.slice(c.layers.indexOf(l) + 1).reverse()) {
    const ops = (x.overlay.categories ?? []).filter((y) => y.name === g.name)
    if (ops.some((y) => y.op === 'disable')) return `上面的“${x.name}”删除了这个分类，这里的改动暂时不起作用`
    const other = ops.at(-1)?.target
    if (g.target && other) return routeId(other, c.defaultLine) === routeId(g.target, c.defaultLine) ? '' : `上面的“${x.name}”给它换了线路，以那里为准`
  }
  return ''
}

function Change({ g, shown, v, below, e, covered, open, onOpen }: { g: CategoryChange; shown: CategoryChange; v: View; below: View; e: Editing; covered: string; open: boolean; onOpen: () => void }) {
  const [adding, setAdding] = useState(false)
  const last = g.name === v.final
  const name = last ? '其他所有' : plain(g.name) || '规则库里已经没有的内容'
  const target = g.disabled ? undefined : (v.categories.find((x) => x.name === g.name)?.target ?? g.target)
  const to = target && targetLabel(target, e.c)
  const before = below.categories.find((x) => x.name === g.name)
  const { files, moved, off } = flatten(g)
  const { added, removed } = flatten(shown)
  const usable = !!g.name && !g.disabled && !e.readOnly
  const reset = () => void e.edit((c, layer) => resetCategory(c, layer, g.name, g.sections.map((s) => s.id), e.order), g.added ? `已删除 ${name}` : `已撤销对 ${name} 的改动`)
  const send = (value: string) => void e.edit((c, layer) => {
    const t = decode(value)
    return last && !e.above.length ? setFinal(c, layer, g.name, t, followers(v)) : setTargets(c, layer, [g.name], t)
  }, `${name} 改走 ${targetLabel(decode(value), e.c).text}`)
  return (
    <section className="item on-track" data-color={target ? (to?.color ?? target.kind) : 'slate'} aria-label={name}>
      <button type="button" className="change-row" aria-expanded={open} onClick={onOpen}>
        <ChevronRight size={16} aria-hidden />
        <span className="grow"><strong>{g.disabled ? <s>{name}</s> : name}</strong><span className="muted small">{summary(g)}</span>{covered && <span className="warn-text small">{covered}</span>}</span>
        {to && <span className="inline to"><Dot color={to.color ?? target.kind} />{to.text}</span>}
      </button>
      {open && (
        <div className="change-body">
          {g.disabled && <div className="inline"><span>这个分类已删除，里面的网站按其他分类处理。</span>{!e.readOnly && <Button onClick={() => void e.edit((c, layer) => enableCategory(c, layer, g.name), `已恢复 ${name}`)}>恢复这个分类</Button>}</div>}
          {usable && target && (
            <div className="inline" style={{ alignItems: 'flex-end' }}>
              <Choices label="走哪里" value={target.kind === 'default' ? `line:${e.c.defaultLine}` : encode(target)} options={destinations(e.c)} onChange={send} />
              {g.target && !g.added && before && <Button kind="quiet" onClick={() => void e.edit((c, layer) => restoreCategory(c, layer, g.name), `已恢复 ${name} 原来的线路`)}><Undo2 size={14} aria-hidden />恢复成{targetLabel(before.target, e.c).text}</Button>}
            </div>
          )}
          {(added.length > 0 || usable) && !last && (
            <div className="part">
              <h3>加入的{added.length > 0 && ` ${added.length} 项`}</h3>
              {usable && (adding
                ? <ConditionForm submit="添加" onCancel={() => setAdding(false)} onSubmit={(rules) => e.edit((c, layer) => addRules(c, layer, newId('own:'), g.name, rules, e.order), `已添加到 ${name}`)} />
                : <Button onClick={() => setAdding(true)}><Plus size={15} aria-hidden />添加网站</Button>)}
              <Rules list={added} e={e} />
            </div>
          )}
          {files.length > 0 && <div className="part"><h3>加入的规则文件</h3><ul>{files.map((s) => (
            <li key={s.id}><span className="grow break"><a href={s.url} target="_blank" rel="noreferrer">{sectionTitle(s)}</a></span>{!e.readOnly && <IconButton label={`删除 ${sectionTitle(s)}`} onClick={() => void e.edit((c, layer) => disableSection(c, layer, s.id, e.order), `已删除 ${sectionTitle(s)}`)}><Trash2 size={14} /></IconButton>}</li>
          ))}</ul></div>}
          {removed.length > 0 && <div className="part"><h3>去掉的 {removed.length} 项</h3><Limited>{removed.map((r) => (
            <li key={`${r.section} ${r.rule}`}><s className="grow break muted">{describeRule(r.rule).text}</s>{!e.readOnly && <Button kind="quiet" onClick={() => void e.edit((c, layer) => addRule(c, layer, r.section, r.rule, 'end'), `已恢复 ${describeRule(r.rule).text}`)}>恢复</Button>}</li>
          ))}</Limited></div>}
          {off.length > 0 && <div className="part"><h3>不用的规则文件</h3><ul>{off.map((s) => (
            <li key={s.id}><s className="grow break muted">{sectionTitle(s)}</s>{!e.readOnly && <Button kind="quiet" onClick={() => void e.edit((c, layer) => enableSection(c, layer, s.id), `已恢复 ${sectionTitle(s)}`)}>恢复</Button>}</li>
          ))}</ul></div>}
          {moved.length > 0 && <div className="part"><h3>调整过先后</h3><ul>{moved.map((s) => (
            <li key={s.id}><span className="grow break">{sectionTitle(s)}</span>{!e.readOnly && <Button kind="quiet" onClick={() => void e.edit((c, layer) => restoreSection(c, layer, s.id, e.order, true), `已恢复 ${sectionTitle(s)} 原来的位置`)}>恢复原来的位置</Button>}</li>
          ))}</ul></div>}
          {!e.readOnly && (!g.disabled || !!g.target || g.sections.length > 0) && <div><Button kind="danger" onClick={reset}>{g.added ? '删除这个分类' : '撤销这里的全部改动'}</Button></div>}
        </div>
      )}
    </section>
  )
}

/** Sites and other conditions that were added, each with its own form. */
function Rules({ list, e }: { list: { section: string; rule: string }[]; e: Editing }) {
  const [editing, setEditing] = useState('')
  return (
    <Limited>
      {list.map(({ section, rule }) => {
        const key = `${section} ${rule}`
        const { text, note } = describeRule(rule)
        const start = conditionOf(rule)
        const save = (to: string) => e.edit((c, layer) => replaceRule(c, layer, section, rule, to), `已改成 ${describeRule(to).text}`)
        if (editing === key) {
          return <li key={key} className="editing">{start ? <ConditionForm start={start} submit="保存" onCancel={() => setEditing('')} onSubmit={([to]) => save(to)} /> : <RuleForm rule={rule} onSubmit={save} onCancel={() => setEditing('')} />}</li>
        }
        return (
          <li key={key}>
            <span className="grow break">{text}{note && <span className="muted small"> {note}</span>}</span>
            {e.layers?.at(-1) === AI_LAYER && canCopyAIRule(rule) && <CopyRule c={e.c} section={section} rule={rule} />}
            {!e.readOnly && (
              <>
                <IconButton label={`修改 ${text}`} onClick={() => setEditing(key)}><Pencil size={14} /></IconButton>
                <IconButton label={`删除 ${text}`} onClick={() => void e.edit((c, layer) => removeRule(c, layer, section, rule, e.order), `已删除 ${text}`)}><Trash2 size={14} /></IconButton>
              </>
            )}
          </li>
        )
      })}
    </Limited>
  )
}

function CopyRule({ c, section, rule }: { c: Config; section: string; rule: string }) {
  const [open, setOpen] = useState(false)
  return <>
    <Button kind="quiet" onClick={() => setOpen(true)}>复制为人工覆盖</Button>
    {open && <CopyDialog c={c} section={section} rule={rule} onClose={() => setOpen(false)} />}
  </>
}

function CopyDialog({ c, section, rule, onClose }: { c: Config; section: string; rule: string; onClose: () => void }) {
  const view = useView()
  const [name, setName] = useState(describeRule(rule).text)
  const [to, setTo] = useState('')
  const taken = view.data?.categories.some((x) => x.name === name.trim()) || c.lines.some((x) => x.name === name.trim())
  const devices = c.devices.filter((d) => d.layers?.includes(AI_LAYER)).map((d) => d.name)
  return <FormDialog title="复制为人工覆盖" onClose={onClose} submit="写入草稿" disabled={!view.data || !name.trim() || taken || !to}
    description="在 AI 规则前插入一份独立的人工规则，不删除原规则。检查顺序和影响后，按普通草稿发布。"
    onSubmit={() => changeDraft((x) => copyAIRule(x, section, rule, name.trim(), decode(to)), '已添加人工覆盖')}>
    <code className="break">{rule}</code>
    <p className="muted break">新层只为以下设备启用：{devices.join('、') || '暂无设备'}。</p>
    {view.error && <Loading error={view.error} />}
    <TextField label="新分类名称" value={name} onChange={setName} hint={taken && '请换一个没用过的名称'} />
    <Choices label="走哪里" options={destinations(c)} value={to} onChange={setTo} />
  </FormDialog>
}

/** A list that starts short. */
function Limited({ children }: { children: React.ReactNode[] }) {
  const [all, setAll] = useState(false)
  const limit = 24
  if (!children.length) return null
  return (
    <>
      <ul className="two">{all ? children : children.slice(0, limit)}</ul>
      {!all && children.length > limit && <Button kind="quiet" onClick={() => setAll(true)}>显示全部 {children.length} 项</Button>}
    </>
  )
}
