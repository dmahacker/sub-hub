import { useInfiniteQuery } from '@tanstack/react-query'
import { ArrowDown, ArrowUp, ChevronRight, Pencil, Trash2 } from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { api } from '../lib/data'
import { layerName, ruleParts, ruleText, sectionTitle } from '../lib/format'
import { addRule, disableSection, removeRule, replaceRule, restoreSection } from '../lib/overlay'
import type { Config, Rule, Section, View } from '../lib/types'
import { Button, Checkbox, IconButton, Loading, Select, type Option } from '../ui'

export interface Editing {
  c: Config
  layers?: string[] // what is shown; undefined: all
  layer: string // where changes go
  readOnly: boolean
  above: string[] // layers on top of it, whose objects it cannot refer to
  order: string[] // sections it can refer to
  edit: (change: (c: Config, layer: string) => Config, message: string, show?: (v: View) => View) => Promise<boolean>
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
            <Button kind="quiet" onClick={() => void e.edit((c, layer) => disableSection(c, layer, s.id, e.order), `已删除 ${name}`)}>删除</Button>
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
