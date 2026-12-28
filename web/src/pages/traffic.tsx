import { Plus } from 'lucide-react'
import { useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { api, changeDraft, refresh, useAction, useDraft, useFeeds } from '../lib/data'
import { plain, sectionName } from '../lib/format'
import { AI_LAYER } from '../lib/layers'
import { dropAllStale } from '../lib/overlay'
import type { Config, Match, View } from '../lib/types'
import { Button, Empty, Loading, Notice, PageHeader } from '../ui'
import { AddDialog, removed, RemovedDialog } from './add'
import { Board } from './board'
import { changedIn, useTraffic } from './editing'
import { MatchForm } from './match'
import { MineTab } from './mine'
import { OrderTab } from './order'
import { ACL4SSR, BaseDialog } from './rules'
import type { Editing } from './sections'

const tabs = [['', '按线路'], ['mine', '我的规则'], ['order', '匹配顺序']] as const
const about: Record<string, string> = {
  '': '把分类拖到别的线路，就改走那里。点一下，看里面有哪些网站。',
  mine: '你对规则库做的全部改动。规则库更新后，它们仍然有效。',
  order: '一个网站可能出现在几个分类里。从上往下找，先找到的算数。拖动可以调整先后。',
}

export function TrafficPage() {
  const [params, setParams] = useSearchParams()
  const tab = tabs.find(([id]) => id === params.get('tab'))?.[0] ?? ''
  const { c, v, e, error, retry } = useTraffic()
  const base = useDraft().data?.config.base
  const [other, setOther] = useState(false)
  const [choose, choosing] = useAction(() => changeDraft((x) => ({ ...x, base: { ...x.base, url: ACL4SSR } }), '已选好规则库'))
  if (base && !base.url) {
    return (
      <>
        <PageHeader title="流量" />
        <Empty title="先选一份规则库" action={<span className="inline"><Button kind="primary" busy={choosing} onClick={() => void choose()}>使用 ACL4SSR</Button><Button kind="quiet" onClick={() => setOther(true)}>用别的</Button></span>}>
          规则库已经把常见网站分好类，例如视频、游戏、国内网站，还会自动更新。你只要决定每一类走哪条线路。
        </Empty>
        {other && <BaseDialog base={base} onClose={() => setOther(false)} />}
      </>
    )
  }
  if (!c || !v || !e) return <Loading error={error} retry={retry} />
  return (
    <>
      <PageHeader title="流量">{about[tab]}</PageHeader>
      <div className="tabs" role="tablist">
        {tabs.map(([id, label]) => <button key={id} type="button" role="tab" aria-selected={tab === id} onClick={() => setParams(id ? { tab: id } : {})}>{label}</button>)}
      </div>
      <Problems v={v} />
      {tab === 'mine' ? <MineTab c={c} /> : tab === 'order' ? <OrderTab c={c} /> : <ByLine c={c} v={v} e={e} show={params.get('show') ?? ''} />}
    </>
  )
}

function ByLine({ c, v, e, show }: { c: Config; v: View; e: Editing; show: string }) {
  const [dialog, setDialog] = useState<'add' | 'removed' | null>(null)
  const [site, setSite] = useState('')
  const [match, setMatch] = useState<Match>()
  const gone = removed(e).length
  const changed = v.categories.some((x) => x.origin !== AI_LAYER && changedIn(x, v).some((id) => id !== AI_LAYER))
  return (
    <>
      <div className="toolbar">
        <Button kind="primary" onClick={() => { setSite(''); setDialog('add') }}><Plus size={16} aria-hidden />添加</Button>
        <MatchForm c={c} onMatch={setMatch} onChange={(host) => { setSite(host); setDialog('add') }} />
      </div>
      <Board v={v} e={e} hit={match?.category} show={show} />
      <div className="inline board-foot">
        {changed && <span className="muted small inline"><span className="mine" aria-hidden />有你的改动，<Link to="/traffic?tab=mine">在“我的规则”里看全部</Link></span>}
        {gone > 0 && <Button kind="quiet" onClick={() => setDialog('removed')}>已删除的分类（{gone}）</Button>}
      </div>
      {dialog === 'add' && <AddDialog v={v} e={e} site={site} onClose={() => setDialog(null)} />}
      {dialog === 'removed' && <RemovedDialog e={e} onClose={() => setDialog(null)} />}
    </>
  )
}

/** What stops the subscription from updating, and changes that lost their object. */
export function Problems({ v }: { v: View }) {
  const feeds = useFeeds()
  const [retry, busy] = useAction(async () => {
    try {
      for (const f of feeds.data ?? []) if (!f.cached) await api('POST', '/feeds/refresh', { url: f.url })
    } finally {
      refresh()
    }
  })
  const blocking = v.problems.filter((p) => p.blocking)
  const stale = v.problems.filter((p) => !p.blocking && p.change && p.layer !== AI_LAYER)
  const aiWarnings = v.problems.filter((p) => !p.blocking && p.layer === AI_LAYER)
  if (!blocking.length && !stale.length && !aiWarnings.length) return null
  const missing = feeds.data?.filter((f) => !f.cached) ?? []
  return (
    <div className="notices">
      {blocking.length > 0 && (
        <Notice kind="error" action={missing.length > 0 && <Button busy={busy} onClick={() => void retry()}>重新下载</Button>}>
          <strong>处理好下面的问题，设备才能收到更新</strong>
          <ul>{blocking.map((p, i) => <li key={i}>{p.layer === AI_LAYER ? 'AI 规则：' : v.categories.some((x) => x.name === p.object) ? `${plain(p.object)}：` : ''}{p.message}</li>)}</ul>
          {missing[0]?.lastError && <p className="small">{missing[0].lastError}</p>}
        </Notice>
      )}
      {aiWarnings.length > 0 && (
        <Notice kind="warn">
          <strong>AI 专用层（只读）</strong> · 请核对<Link to="/ai?tab=rules">已发布规则</Link>。如需重建，请在<Link to="/ai?tab=access">接入与授权中清空专用层</Link>，人工发布草稿后再重新分析。
          <ul>{aiWarnings.map((p, i) => <li key={i}>{p.message}</li>)}</ul>
        </Notice>
      )}
      {stale.length > 0 && (
        <Notice kind="warn" action={<Button onClick={() => void changeDraft((x) => dropAllStale(x, stale), '已清理')}>清理</Button>}>
          规则库更新后，你以前的 {stale.length} 处改动已经用不上了，清理掉不影响使用。
          <details className="small"><summary>看看是哪些</summary><ul>{stale.map((p, i) => <li key={i}>{plain(sectionName(p.object))}：{p.message}</li>)}</ul></details>
        </Notice>
      )}
    </div>
  )
}
