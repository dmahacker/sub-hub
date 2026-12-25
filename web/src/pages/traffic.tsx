import { Plus } from 'lucide-react'
import { useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { api, changeDraft, refresh, useAction, useDraft, useFeeds } from '../lib/data'
import { plain, sectionName } from '../lib/format'
import { dropAllStale } from '../lib/overlay'
import type { Match, View } from '../lib/types'
import { Button, Empty, Loading, Notice, PageHeader } from '../ui'
import { AddDialog, removed, RemovedDialog } from './add'
import { Board } from './board'
import { useTraffic } from './editing'
import { MatchForm } from './match'
import { ACL4SSR } from './rules'

export function TrafficPage() {
  const [params] = useSearchParams()
  const { c, v, e, error, retry } = useTraffic()
  const base = useDraft().data?.config.base.url
  const [dialog, setDialog] = useState<'add' | 'removed' | null>(null)
  const [site, setSite] = useState('')
  const [match, setMatch] = useState<Match>()
  const [choose, choosing] = useAction(() => changeDraft((x) => ({ ...x, base: { ...x.base, url: ACL4SSR } }), '已选好规则库'))
  if (c && !base) {
    return (
      <>
        <PageHeader title="流量" />
        <Empty title="先选一份规则库" action={<span className="inline"><Button kind="primary" busy={choosing} onClick={() => void choose()}>使用 ACL4SSR</Button><Link className="button quiet" to="/settings/advanced?tab=rules">用别的</Link></span>}>
          规则库已经把常见网站分好类，例如视频、游戏、国内网站，还会自动更新。你只要决定每一类走哪条线路。
        </Empty>
      </>
    )
  }
  if (!c || !v || !e) return <Loading error={error} retry={retry} />
  const gone = removed(e).length
  return (
    <>
      <PageHeader title="流量" actions={<Button kind="primary" onClick={() => { setSite(''); setDialog('add') }}><Plus size={16} aria-hidden />添加</Button>}>
        把分类拖到别的线路，就改走那里。点一下，看里面有哪些网站。
      </PageHeader>
      <div className="toolbar"><MatchForm c={c} onMatch={setMatch} onChange={(host) => { setSite(host); setDialog('add') }} /></div>
      <Problems v={v} />
      <Board v={v} e={e} hit={match?.category} show={params.get('show') ?? ''} />
      {gone > 0 && <p style={{ marginTop: 14 }}><Button kind="quiet" onClick={() => setDialog('removed')}>已删除的分类（{gone}）</Button></p>}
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
  const stale = v.problems.filter((p) => !p.blocking && p.change)
  if (!blocking.length && !stale.length) return null
  const missing = feeds.data?.filter((f) => !f.cached) ?? []
  return (
    <div className="notices">
      {blocking.length > 0 && (
        <Notice kind="error" action={missing.length > 0 && <Button busy={busy} onClick={() => void retry()}>重新下载</Button>}>
          <strong>处理好下面的问题，设备才能收到更新</strong>
          <ul>{blocking.map((p, i) => <li key={i}>{v.categories.some((x) => x.name === p.object) ? `${plain(p.object)}：` : ''}{p.message}</li>)}</ul>
          {missing[0]?.lastError && <p className="small">{missing[0].lastError}</p>}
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
