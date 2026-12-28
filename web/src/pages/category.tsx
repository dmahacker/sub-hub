import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { Pencil, Plus, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { Link } from 'react-router'
import { condition, conditionOf, conditionRules, describeRule, type Condition, type Kind } from '../lib/conditions'
import { api } from '../lib/data'
import { layerName, newId, plain, ruleText, targetLabel } from '../lib/format'
import { AI_LAYER } from '../lib/layers'
import { addRules, disableCategory, removeRule, replaceRule } from '../lib/overlay'
import type { Category, Fate, Rule, View } from '../lib/types'
import { Button, Dot, FormDialog, IconButton, Loading, Sheet } from '../ui'
import { ConditionInput } from './condition'
import { changedIn } from './editing'
import type { Editing } from './sections'

const kinds: Kind[] = ['site', 'keyword', 'ip', 'port', 'app', 'country']

/** What a category contains. */
export function CategorySheet({ x, v, e, onClose }: { x: Category; v: View; e: Editing; onClose: () => void }) {
  const [adding, setAdding] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const last = x.name === v.final
  const name = last ? '其他所有' : plain(x.name)
  const to = targetLabel(x.target, e.c)
  return (
    <Sheet title={name} onClose={onClose} subtitle={<><Dot color={to.color ?? x.target.kind} />走{to.text}</>}>
      {last ? <p className="muted">其他分类都不包含的网站，走这里。把它拖到别的线路，就能改变这些网站的去向。</p> : (
        <>
          {x.origin === AI_LAYER ? <p className="muted">AI 专用层只读，可在<Link to="/ai?tab=rules">已发布规则</Link>查看。</p> : adding
            ? <ConditionForm submit="添加" onCancel={() => setAdding(false)} onSubmit={(rules) => e.edit((c, layer) => addRules(c, layer, newId('own:'), x.name, rules, e.order), `已添加到 ${name}`)} />
            : <Button onClick={() => setAdding(true)}><Plus size={16} aria-hidden />添加网站</Button>}
          <Contents x={x} e={e} />
          {x.origin !== AI_LAYER && <footer><Button kind="danger" onClick={() => setDeleting(true)}>删除这个分类</Button></footer>}
        </>
      )}
      {changedIn(x, v).length > 0 && (
        <p className="small muted">分类改动见 {changedIn(x, v).map((id, i) => <span key={id}>{i > 0 && '、'}<Link to={`/traffic?${new URLSearchParams({ tab: 'mine', layer: id, open: x.name })}`}>{layerName(id, e.c.layers)}</Link></span>)}</p>
      )}
      {deleting && <DeleteDialog x={x} e={e} onDone={onClose} onClose={() => setDeleting(false)} />}
    </Sheet>
  )
}

export function ConditionForm({ start, submit, onSubmit, onCancel }: { start?: Condition; submit: string; onSubmit: (rules: string[]) => Promise<boolean>; onCancel: () => void }) {
  const [d, setD] = useState(start ?? condition('site'))
  const [busy, setBusy] = useState(false)
  const { rules, bad } = conditionRules(d)
  return (
    <form className="stack condition" onKeyDown={(ev) => { if (ev.key === 'Escape') { ev.stopPropagation(); onCancel() } }} onSubmit={async (ev) => {
      ev.preventDefault()
      setBusy(true)
      const ok = await onSubmit(rules)
      setBusy(false)
      if (ok) onCancel()
    }}>
      <ConditionInput d={d} onChange={setD} kinds={start ? undefined : kinds} single={!!start} autoFocus />
      <div className="inline">
        <Button kind="primary" type="submit" busy={busy} disabled={!rules.length || bad.length > 0 || (!!start && rules.length > 1)}>{submit}</Button>
        <Button onClick={onCancel}>取消</Button>
      </div>
    </form>
  )
}

function Contents({ x, e }: { x: Category; e: Editing }) {
  const [q, setQ] = useState('')
  const [editing, setEditing] = useState('')
  const list = useInfiniteQuery({
    queryKey: ['rules', 'category', x.name, q],
    queryFn: ({ pageParam }) => api<{ total: number; rules: Rule[] }>('GET', `/view/rules?${new URLSearchParams({ category: x.name, q, offset: String(pageParam) })}`),
    initialPageParam: 0,
    getNextPageParam: (page, pages) => {
      const n = pages.reduce((sum, y) => sum + y.rules.length, 0)
      return n < page.total ? n : undefined
    },
    placeholderData: (old) => old,
  })
  if (!list.data) return <Loading error={list.error} />
  const rules = list.data.pages.flatMap((p) => p.rules)
  const total = list.data.pages[0].total
  const remove = (r: Rule, text: string) => e.edit((c, layer) => [r.section, ...(r.also ?? [])].reduce((next, id) => removeRule(next, layer, id, text, e.order), c), `已删除 ${describeRule(text).text}`)
  return (
    <section className="contents">
      {(total > 12 || q) && <input className="input" type="search" aria-label="搜索这个分类" placeholder={q ? '' : `在 ${total} 项里搜索`} value={q} onChange={(ev) => setQ(ev.target.value)} />}
      <ul>
        {rules.map((r) => {
          const text = ruleText(r)
          const { text: shown, note } = describeRule(text)
          const start = r.own ? conditionOf(text) : undefined
          if (editing === text && start) {
            return <li key={text} className="editing"><ConditionForm start={start} submit="保存" onCancel={() => setEditing('')} onSubmit={([to]) => e.edit((c, layer) => replaceRule(c, layer, r.section, text, to), `已改成 ${describeRule(to).text}`)} /></li>
          }
          return (
            <li key={text}>
              <span className="grow break">{shown}{note && <span className="muted small"> {note}</span>}{r.now && <span className="warn-text small"> 已归到 {e.c.layers.find((l) => l.id === AI_LAYER)?.overlay.categories?.some((x) => x.name === r.now) ? <Link to="/ai?tab=rules">AI 规则</Link> : plain(r.now)}</span>}</span>
              {r.origin === AI_LAYER || x.origin === AI_LAYER ? <span className="tag">AI · 只读</span> : <>
                {r.own && <span className="tag">自己加的</span>}
                {start && <IconButton label={`修改 ${shown}`} onClick={() => setEditing(text)}><Pencil size={14} /></IconButton>}
                <IconButton label={`删除 ${shown}`} onClick={() => void remove(r, text)}><Trash2 size={14} /></IconButton>
              </>}
            </li>
          )
        })}
        {!rules.length && <li className="muted">{q ? '没有找到' : '里面还没有内容'}</li>}
      </ul>
      {list.hasNextPage && <Button kind="quiet" busy={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()}>再显示一些（还有 {total - rules.length} 项）</Button>}
    </section>
  )
}

function DeleteDialog({ x, e, onClose, onDone }: { x: Category; e: Editing; onClose: () => void; onDone: () => void }) {
  const name = plain(x.name)
  const fates = useQuery({ queryKey: ['rules', 'fates', x.name], queryFn: () => api<Fate[]>('GET', `/view/fates?category=${encodeURIComponent(x.name)}`) })
  const total = fates.data?.reduce((n, f) => n + f.count, 0) ?? 0
  const byLine = new Map<string, { color: string; count: number }>()
  for (const f of fates.data ?? []) {
    const to = targetLabel(f.target, e.c)
    byLine.set(to.text, { color: to.color ?? f.target.kind, count: (byLine.get(to.text)?.count ?? 0) + f.count })
  }
  const own = x.origin === e.layer
  return (
    <FormDialog danger title={`删除 ${name}？`} submit="删除" onClose={onClose} description={own ? '里面自己加的内容会一起删除。' : '以后可以在流量页的“已删除的分类”里恢复。'}
      onSubmit={async () => {
        const ok = await e.edit((c, layer) => disableCategory(c, layer, x.name, e.order), `已删除 ${name}`)
        if (ok) onDone()
        return ok
      }}>
      {!fates.data ? <Loading error={fates.error} /> : total > 0 && (
        <div className="stack" style={{ gap: 6 }}>
          <p>删除后，这些网站会改走：</p>
          <ul className="now">
            {[...byLine].map(([text, f]) => <li key={text}><Dot color={f.color} /><strong>{text}</strong>{byLine.size > 1 && <span className="muted">约 {Math.max(1, Math.round((f.count / total) * 100))}%</span>}</li>)}
          </ul>
        </div>
      )}
    </FormDialog>
  )
}
