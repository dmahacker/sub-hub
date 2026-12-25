import { useInfiniteQuery } from '@tanstack/react-query'
import { ArrowDown, ArrowUp, ChevronRight, Pencil, Trash2 } from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { api } from '../lib/data'
import { layerName, newId, plain, ruleParts, ruleText, sectionTitle, targetLabel } from '../lib/format'
import { addCategory, addRule, addSection, disableSection, removeRule, replaceRule, restoreSection } from '../lib/overlay'
import type { Config, Rule, Section, Target, View } from '../lib/types'
import { Button, Checkbox, Field, FormDialog, IconButton, Loading, Select, SelectField, TextField, type Option } from '../ui'

export interface Editing {
  c: Config
  layers?: string[] // what is shown; undefined: all
  layer: string // where changes go
  readOnly: boolean
  above: string[] // layers on top of it, whose objects it cannot refer to
  order: string[] // sections it can refer to
  edit: (change: (c: Config, layer: string) => Config, message: string, show?: (v: View) => View) => Promise<boolean>
}

export const encode = (t: Target) => (t.kind === 'line' ? `line:${t.line}` : t.kind)
export const decode = (v: string): Target => (v.startsWith('line:') ? { kind: 'line', line: v.slice(5) } : { kind: v as Target['kind'] })

export function targetOptions(c: Config): Option[] {
  const fallback = targetLabel({ kind: 'default' }, c)
  return [
    { value: 'default', label: fallback.text, color: fallback.color },
    ...c.lines.map((l) => ({ value: `line:${l.id}`, label: l.name, color: l.color })),
    { value: 'direct', label: '直连', separated: true },
    { value: 'reject', label: '拦截' },
  ]
}

/** One section of a category with its rules. */
export function SectionItem({ s, e, up, down }: { s: Section; e: Editing; up?: () => void; down?: () => void }) {
  const [open, setOpen] = useState(false)
  const name = sectionTitle(s)
  const readOnly = e.readOnly || !e.order.includes(s.id)
  const changed = s.changedBy.includes(e.layer) && s.origin !== e.layer
  return (
    <div className="section">
      <div className="bar">
        <IconButton label={open ? `收起 ${name}` : `展开 ${name}`} aria-expanded={open} onClick={() => setOpen(!open)}><ChevronRight size={15} className={open ? 'turned' : ''} /></IconButton>
        <span className="name truncate" title={s.url || s.id}>{name} <span className="muted small">{s.count} 条 · {layerName(s.origin || undefined, e.c.layers)}{s.changedBy.length > 0 && ` · ${s.changedBy.map((id) => layerName(id, e.c.layers)).join('、')}有改动`}</span></span>
        {!readOnly && (
          <>
            {changed && <Button kind="quiet" onClick={() => void e.edit((c, layer) => restoreSection(c, layer, s.id, e.order), `已还原 ${name}`)}>还原</Button>}
            {(up || down) && (
              <>
                <IconButton label={`${name} 上移`} disabled={!up} onClick={up}><ArrowUp size={15} /></IconButton>
                <IconButton label={`${name} 下移`} disabled={!down} onClick={down}><ArrowDown size={15} /></IconButton>
              </>
            )}
            <Button kind="quiet" onClick={() => void e.edit((c, layer) => disableSection(c, layer, s.id, e.order), s.origin === e.layer ? `已删除 ${name}` : `已停用 ${name}`)}>{s.origin === e.layer ? '删除' : '停用'}</Button>
          </>
        )}
      </div>
      {open && <Rules s={s} e={readOnly ? { ...e, readOnly } : e} />}
    </div>
  )
}

const ruleTypes: Option[] = [
  { value: 'DOMAIN-SUFFIX', label: '域名及子域名' }, { value: 'DOMAIN', label: '完整域名' }, { value: 'DOMAIN-KEYWORD', label: '域名关键词' },
  { value: 'DOMAIN-REGEX', label: '域名正则' }, { value: 'IP-CIDR', label: 'IP 网段' }, { value: 'PROCESS-NAME', label: '进程名' }, { value: 'DST-PORT', label: '目标端口' },
]

/** Adds a rule, or edits the given one. */
export function RuleForm({ rule, onSubmit, onCancel }: { rule?: string; onSubmit: (rule: string, position: 'start' | 'end') => Promise<boolean>; onCancel?: () => void }) {
  const old = rule === undefined ? undefined : ruleParts(rule)
  const [type, setType] = useState(old?.type ?? 'DOMAIN-SUFFIX')
  const [value, setValue] = useState(old?.value ?? '')
  const [position, setPosition] = useState('start')
  const [resolve, setResolve] = useState(old ? !old.noResolve : false)
  const [busy, setBusy] = useState(false)
  const ip = /^(IP-|GEOIP)/.test(type)
  const types = ruleTypes.some((x) => x.value === type) ? ruleTypes : [...ruleTypes, { value: type, label: type }]
  return (
    <form className="add-rule" onKeyDown={(e) => { if (e.key === 'Escape' && onCancel) { e.stopPropagation(); onCancel() } }} onSubmit={async (e) => {
      e.preventDefault()
      setBusy(true)
      const ok = await onSubmit(ruleText({ type, value: value.trim(), noResolve: ip && !resolve }), position as 'start' | 'end')
      setBusy(false)
      if (ok) old ? onCancel?.() : setValue('')
    }}>
      <Select label="规则类型" value={type} options={types} onChange={setType} />
      <input className="input" aria-label="规则内容" autoFocus={!!old} spellCheck={false} placeholder={type === 'IP-CIDR' ? '192.0.2.0/24' : type === 'DST-PORT' ? '443' : 'example.com'} value={value} onChange={(e) => setValue(e.target.value)} />
      {!old && <Select label="加在哪里" value={position} options={[{ value: 'start', label: '加在开头' }, { value: 'end', label: '加在末尾' }]} onChange={setPosition} />}
      <Button type="submit" busy={busy} disabled={!value.trim()}>{old ? '保存' : '添加'}</Button>
      {onCancel && <Button kind="quiet" onClick={onCancel}>取消</Button>}
      {ip && <Checkbox checked={resolve} onChange={setResolve}>访问域名时也解析 IP 来匹配（会多一次 DNS 查询）</Checkbox>}
    </form>
  )
}

export function RuleRow({ rule, tag, readOnly, onEdit, onRemove }: { rule: string; tag?: ReactNode; readOnly?: boolean; onEdit: (rule: string) => Promise<boolean>; onRemove: () => void }) {
  const [editing, setEditing] = useState(false)
  const { type, value } = ruleParts(rule)
  if (editing) return <li className="editing"><RuleForm rule={rule} onSubmit={onEdit} onCancel={() => setEditing(false)} /></li>
  return (
    <li>
      <span className="type small" title={type}>{ruleTypes.find((x) => x.value === type)?.label ?? type}</span>
      <code className="grow break">{value}</code>
      {tag}
      {!readOnly && (
        <>
          <IconButton label={`修改 ${value}`} onClick={() => setEditing(true)}><Pencil size={14} /></IconButton>
          <IconButton label={`删除 ${value}`} onClick={onRemove}><Trash2 size={14} /></IconButton>
        </>
      )}
    </li>
  )
}

function Rules({ s, e }: { s: Section; e: Editing }) {
  const [q, setQ] = useState('')
  const list = useInfiniteQuery({
    queryKey: ['rules', s.id, q, e.layers ?? 'all'],
    queryFn: ({ pageParam }) => {
      const p = new URLSearchParams({ section: s.id, q, offset: String(pageParam) })
      if (e.layers) p.set('layers', e.layers.join(','))
      return api<{ total: number; rules: Rule[] }>('GET', `/view/rules?${p}`)
    },
    initialPageParam: 0,
    getNextPageParam: (page, pages) => {
      const n = pages.reduce((sum, x) => sum + x.rules.length, 0)
      return n < page.total ? n : undefined
    },
    placeholderData: (old) => old,
  })
  const rules = list.data?.pages.flatMap((p) => p.rules) ?? []
  const total = list.data?.pages[0].total ?? 0
  return (
    <div className="rules">
      {s.count > 12 && <input className="input" type="search" aria-label="搜索规则" placeholder={`在 ${s.count} 条里搜索`} value={q} onChange={(ev) => setQ(ev.target.value)} />}
      {list.error ? <Loading error={list.error} /> : (
        <ul className="scroll">
          {rules.map((r) => (
            <RuleRow key={ruleText(r)} rule={ruleText(r)} readOnly={e.readOnly} tag={r.origin && <span className="tag">{layerName(r.origin, e.c.layers)}</span>}
              onEdit={(rule) => e.edit((c, layer) => replaceRule(c, layer, s.id, ruleText(r), rule), `已修改 ${r.value}`)}
              onRemove={() => void e.edit((c, layer) => removeRule(c, layer, s.id, ruleText(r), e.order), `已删除 ${r.value}`)} />
          ))}
          {list.data && !rules.length && <li className="muted">没有匹配的规则</li>}
        </ul>
      )}
      {list.hasNextPage && <div className="inline muted small">已显示 {rules.length} / {total} 条 <Button kind="quiet" busy={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()}>再显示一些</Button></div>}
      {!e.readOnly && <RuleForm onSubmit={(rule, position) => e.edit((c, layer) => addRule(c, layer, s.id, rule, position), `已添加 ${ruleParts(rule).value}`)} />}
    </div>
  )
}

export function AddDialog({ v, e, onClose }: { v: View; e: Editing; onClose: () => void }) {
  const [category, setCategory] = useState('new')
  const [name, setName] = useState('')
  const [target, setTarget] = useState('default')
  const [kind, setKind] = useState<'rules' | 'url'>('rules')
  const [text, setText] = useState('')
  const [url, setUrl] = useState('')
  const [place, setPlace] = useState('start')
  const fresh = category === 'new'
  const submit = () => e.edit((c, layer) => {
    const label = fresh ? name.trim() : category
    if (fresh) c = addCategory(c, layer, label, decode(target))
    const first = e.order[0]
    return addSection(c, layer, {
      id: newId('own:'), category: label,
      ...(kind === 'url' ? { url: url.trim() } : { rules: text.split('\n').map((x) => x.trim()).filter((x) => x && !x.startsWith('#')).map((x) => (x.includes(',') ? x : `DOMAIN-SUFFIX,${x}`)) }),
      ...(place === 'start' && first ? { before: first } : {}),
    })
  }, `已新增 ${plain(fresh ? name : category)}`)
  const hidden = fresh && !!e.c.layers.find((l) => l.id === e.layer)?.overlay.categories?.some((x) => x.op === 'disable' && x.name === name.trim())
  const taken = hidden || (fresh && v.categories.some((x) => x.name === name.trim()))
  return (
    <FormDialog title="新增规则" submit="新增" onClose={onClose} onSubmit={submit} disabled={taken || (fresh && !name.trim()) || !(kind === 'url' ? url : text).trim()}>
      <SelectField label="属于哪个分类" value={category} onChange={setCategory}
        options={[{ value: 'new', label: '新建一个分类' }, ...v.categories.map((x, i) => ({ value: x.name, label: plain(x.name), separated: i === 0 }))]} />
      {fresh && (
        <div className="fields">
          <TextField label="分类名称" value={name} required autoFocus onChange={setName} hint={taken ? <span className="error-text">{hidden ? '这个分类被停用了，请先在页面下方恢复它' : '已有这个分类，请在上面直接选择它'}</span> : undefined} />
          <SelectField label="走哪里" value={target} onChange={setTarget} options={targetOptions(e.c)} />
        </div>
      )}
      <div className="field">
        <span className="label">规则内容</span>
        <div className="choices" role="radiogroup" aria-label="规则内容">
          <button type="button" role="radio" className="choice" aria-checked={kind === 'rules'} onClick={() => setKind('rules')}>自己写</button>
          <button type="button" role="radio" className="choice" aria-checked={kind === 'url'} onClick={() => setKind('url')}>规则文件链接</button>
        </div>
      </div>
      {kind === 'rules'
        ? <Field label="每行一条" hint="直接写域名表示该域名及其子域名，也可以写成 IP-CIDR,192.0.2.0/24,no-resolve 这样的完整格式。">{(id) => <textarea id={id} className="input" value={text} onChange={(ev) => setText(ev.target.value)} spellCheck={false} placeholder={'example.com\nDOMAIN-KEYWORD,example'} />}</Field>
        : <TextField label="链接" type="url" value={url} onChange={setUrl} placeholder="https://…/rules.list" hint="ACL4SSR 的 .list 格式，会缓存在服务器上，和基础规则一起更新。" />}
      <SelectField label="位置" value={place} onChange={setPlace} options={[{ value: 'start', label: '最前面，优先匹配' }, { value: 'end', label: '最后，其他规则都没匹配到时才用' }]} hint="之后可以拖动调整。" />
    </FormDialog>
  )
}
