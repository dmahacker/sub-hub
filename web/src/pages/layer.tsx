import { ArrowLeft, Plus } from 'lucide-react'
import { useEffect, useState } from 'react'
import { Link, useParams } from 'react-router'
import { layerChanges, type CategoryChange, type SectionChange } from '../lib/changes'
import { api, changeDraft, useAction, useDraft, useView } from '../lib/data'
import { plain, ruleParts, sectionTitle } from '../lib/format'
import { addRule, disableCategory, disableSection, enableCategory, enableSection, removeRule, replaceRule, restoreCategory, restoreSection, setTargets } from '../lib/overlay'
import type { Config, Layer, Overlay } from '../lib/types'
import { Button, Loading, Notice, PageHeader, Select } from '../ui'
import { decode, encode } from './editing'
import { AddSectionDialog, RuleForm, RuleRow, targetOptions, type Editing } from './sections'

/** Everything one layer changes, as a list or as text. */
export function LayerPage() {
  const { id = '' } = useParams()
  const draft = useDraft()
  const [asText, setAsText] = useState(false)
  if (!draft.data) return <Loading error={draft.error} />
  const c = draft.data.config
  const l = c.layers.find((x) => x.id === id && !x.feed)
  return (
    <>
      <p><Link className="back" to="/settings/advanced?tab=rules"><ArrowLeft size={15} aria-hidden />规则库和规则层</Link></p>
      {!l ? <Notice kind="warn">这一层已被删除，或不能在页面上编辑。</Notice> : (
        <>
          <PageHeader title={l.name}>这里是这一层记录的全部改动，发布后对使用它的设备生效。</PageHeader>
          <div className="tabs" role="tablist">
            <button type="button" role="tab" aria-selected={!asText} onClick={() => setAsText(false)}>逐条编辑</button>
            <button type="button" role="tab" aria-selected={asText} onClick={() => setAsText(true)}>编辑文本</button>
          </div>
          {/* Both stay mounted, so that switching does not lose unsaved text. */}
          <div hidden={asText}><Changes key={l.id} l={l} c={c} /></div>
          <div hidden={!asText}><TextEditor key={l.id} l={l} /></div>
        </>
      )}
    </>
  )
}

function Changes({ l, c }: { l: Layer; c: Config }) {
  const [q, setQ] = useState('')
  const [adding, setAdding] = useState(false)
  const at = c.layers.findIndex((x) => x.id === l.id)
  const ids = c.layers.slice(0, at + 1).map((x) => x.id)
  const below = useView(ids.slice(0, -1))
  const view = useView(ids)
  if (!c.base.url) return <Notice>还没有选择规则库。</Notice>
  if (!below.data || !view.data) return <Loading error={below.error ?? view.error} />
  const e: Editing = {
    c, layers: ids, layer: l.id, readOnly: false, above: [], order: view.data.sections.map((s) => s.id),
    edit: (change, message) => changeDraft((x) => change(x, l.id), message),
  }
  const groups = layerChanges(l.overlay, below.data, q)
  return (
    <>
      <div className="toolbar">
        <input className="input" type="search" aria-label="搜索改动" placeholder="搜索域名、分类或规则文件" value={q} onChange={(ev) => setQ(ev.target.value)} />
        <span className="grow" />
        <Button kind="primary" onClick={() => setAdding(true)}><Plus size={16} aria-hidden />新增规则</Button>
      </div>
      {!groups.length && <p className="muted">{q ? '没有找到。这里只搜索这一层的改动，不包括规则库。' : '还没有改动。'}</p>}
      {groups.map((g) => <Group key={g.name} g={g} e={e} />)}
      {adding && <AddSectionDialog v={view.data} e={e} onClose={() => setAdding(false)} />}
    </>
  )
}

function Group({ g, e }: { g: CategoryChange; e: Editing }) {
  const name = plain(g.name) || '已不存在的规则文件'
  const options = targetOptions(e.c)
  const value = g.target ? encode(g.target) : ''
  return (
    <section className="group" aria-label={name}>
      <header className="inline">
        <h2>{name}</h2>
        {g.added && <span className="tag">这一层新建的分类</span>}
        {!g.name && <span className="muted small">规则库更新后，这些改动不再生效。</span>}
        <span className="grow" />
        {g.target && <Select label={`${name} 走哪里`} value={options.some((o) => o.value === value) ? value : ''} placeholder="线路不存在" options={options} onChange={(t) => void e.edit((c, layer) => setTargets(c, layer, [g.name], decode(t)), `已修改 ${name} 的去向`)} />}
        {g.target && !g.added && <Button kind="quiet" onClick={() => void e.edit((c, layer) => restoreCategory(c, layer, g.name), `已还原 ${name} 的去向`)}>还原去向</Button>}
        {g.added && <Button kind="quiet" onClick={() => void e.edit((c, layer) => disableCategory(c, layer, g.name, e.order), `已删除 ${name}`)}>删除分类</Button>}
      </header>
      {g.disabled && <p className="inline"><span className="muted">整个分类已停用</span><Button kind="quiet" onClick={() => void e.edit((c, layer) => enableCategory(c, layer, g.name), `已恢复 ${name}`)}>恢复</Button></p>}
      {g.sections.map((s) => <SectionChanges key={s.id} s={s} e={e} />)}
    </section>
  )
}

function SectionChanges({ s, e }: { s: SectionChange; e: Editing }) {
  const [adding, setAdding] = useState(false)
  const name = sectionTitle(s)
  const exists = e.order.includes(s.id)
  return (
    <div className="rules">
      <div className="inline">
        <h3 title={s.url || s.id}>{name}</h3>
        {s.own && s.url && <span className="tag">这一层添加的文件</span>}
        {s.moved && <span className="inline small"><span className="muted">调整过顺序</span><Button kind="quiet" onClick={() => void e.edit((c, layer) => restoreSection(c, layer, s.id, e.order, true), `已还原 ${name} 的顺序`)}>还原顺序</Button></span>}
        {s.disabled && <span className="inline small"><span className="muted">已停用</span><Button kind="quiet" onClick={() => void e.edit((c, layer) => enableSection(c, layer, s.id), `已恢复 ${name}`)}>恢复</Button></span>}
        <span className="grow" />
        {exists && <Button kind="quiet" onClick={() => setAdding(!adding)}><Plus size={14} aria-hidden />加一条</Button>}
        {s.own && <Button kind="quiet" onClick={() => void e.edit((c, layer) => disableSection(c, layer, s.id, e.order), `已删除 ${name}`)}>{s.url ? '删除文件' : '全部删除'}</Button>}
      </div>
      {adding && <RuleForm onSubmit={(rule, position) => e.edit((c, layer) => addRule(c, layer, s.id, rule, position), `已添加 ${ruleParts(rule).value}`)} onCancel={() => setAdding(false)} />}
      {s.rules.length > 0 && (
        <ul>
          {s.rules.map((r, i) => (
            <RuleRow key={`${i} ${r}`} rule={r} onEdit={(rule) => e.edit((c, layer) => replaceRule(c, layer, s.id, r, rule), `已修改 ${ruleParts(r).value}`)}
              onRemove={() => void e.edit((c, layer) => removeRule(c, layer, s.id, r, e.order), `已删除 ${ruleParts(r).value}`)} />
          ))}
        </ul>
      )}
      {s.removed.length > 0 && (
        <ul aria-label="去掉的规则">
          {s.removed.map((r) => (
            <li key={r}>
              <span className="type small">去掉</span><code className="grow break"><s>{r}</s></code>
              <Button kind="quiet" onClick={() => void e.edit((c, layer) => addRule(c, layer, s.id, r, 'end'), `已恢复 ${ruleParts(r).value}`)}>恢复</Button>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

function TextEditor({ l }: { l: Layer }) {
  const now = JSON.stringify(l.overlay)
  const [saved, setSaved] = useState<{ text: string; overlay: string }>()
  const [text, setText] = useState('')
  const [error, setError] = useState('')
  const dirty = !!saved && text !== saved.text
  const [load] = useAction(async () => {
    const res = await fetch(`/api/layers/${l.id}/export`)
    const body = await res.text()
    if (!res.ok) throw new Error((JSON.parse(body) as { error: string }).error)
    setSaved({ text: body, overlay: now })
    setText(body)
    setError('')
  })
  useEffect(() => {
    if (!dirty && saved?.overlay !== now) void load()
  }, [now, dirty])
  useEffect(() => {
    if (!dirty) return
    const warn = (e: BeforeUnloadEvent) => e.preventDefault()
    addEventListener('beforeunload', warn)
    return () => removeEventListener('beforeunload', warn)
  }, [dirty])
  const [save, busy] = useAction(async () => {
    setError('')
    let parsed: { overlay: Overlay; unknownLines: string[] }
    try {
      parsed = await api('POST', `/overlay/parse?layer=${l.id}`, text)
    } catch (e) {
      return setError((e as Error).message)
    }
    if (parsed.unknownLines.length) return setError(`没有叫“${parsed.unknownLines.join('”“')}”的线路，请检查名称。`)
    const done = await changeDraft((c) => ({ ...c, layers: c.layers.map((x) => (x.id === l.id ? { ...x, overlay: parsed.overlay } : x)) }), `已保存 ${l.name}`)
    if (done) setSaved({ text, overlay: '' }) // loads the text again in its usual form
  })
  if (!saved) return <Loading />
  const changed = dirty && saved.overlay !== now
  return (
    <div className="stack">
      <textarea className="input code" aria-label={`${l.name} 的文本`} value={text} spellCheck={false} onChange={(e) => setText(e.target.value)} />
      {changed && <Notice kind="warn" action={<Button onClick={() => void load()}>放弃并重新载入</Button>}>这一层刚刚在别处改过。请先复制你的修改，重新载入后再改，以免覆盖。</Notice>}
      {error && <div role="alert"><Notice kind="error">没有保存：{error}</Notice></div>}
      <div className="inline">
        <Button kind="primary" busy={busy} disabled={!dirty || changed} onClick={() => void save()}>保存</Button>
        <Button disabled={!dirty} onClick={() => { setText(saved.text); setError('') }}>放弃修改</Button>
        <span className="hint">保存前会检查格式。自己写的注释（# 开头）不会保留。</span>
      </div>
    </div>
  )
}
