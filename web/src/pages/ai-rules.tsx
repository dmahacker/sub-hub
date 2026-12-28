import { Link, useSearchParams } from 'react-router'
import { type PublishedRule, type Workspace } from '../lib/ai'
import { proposalLink } from '../lib/ai-api'
import { fullTime } from '../lib/format'
import { Empty, Notice, Select } from '../ui'
import { Observation } from './ai-review'

function scope(r: PublishedRule) {
  if (!r.domain) return '查看完整规则'
  switch (r.match) {
    case 'suffix': return '后缀 · 含根域和所有子域'
    case 'keyword': return `仅子域名包含「${r.pattern}」`
    case 'regex': return '正则匹配 · 仅部分子域名'
    default: return '仅此域名'
  }
}

export function PublishedRules({ data }: { data: Workspace }) {
  const [params, setParams] = useSearchParams()
  const all = data.publishedRules ?? []
  const section = params.get('rule')
  const q = params.get('q') ?? ''
  const line = params.get('line') || '*'
  const filter = (key: string, value: string) => {
    const next = new URLSearchParams(params)
    next.delete('rule')
    if (value) next.set(key, value)
    else next.delete(key)
    setParams(next, { replace: true })
  }
  const devices = data.devices.filter((d) => d.ai).map((d) => d.name).join('、')
  const labels = new Map(data.lines.map((l) => [l.id, l.name]))
  labels.set('direct', '直连')
  const proposals = new Map(data.proposals.filter((p) => p.status === 'published').map((p) => [p.id, p]))
  const rows = all.map((r) => {
    const candidate = proposals.get(r.proposalId ?? '')
    const p = candidate?.version === r.version ? candidate : undefined
    const [subject, ...rest] = p?.title.split('：') ?? []
    const title = r.name || subject?.trim() || r.domain || 'AI 分流规则'
    const summary = r.name ? '' : rest.join('：').trim()
    return { r, p, title, summary }
  }).filter(({ r, p, title }) => section ? section === r.section :
    (line === '*' || line === r.line) && [title, r.domain, r.rule, r.pattern, p?.title].join(' ').toLowerCase().includes(q.trim().toLowerCase()))
    .sort((a, b) => (b.r.version ?? 0) - (a.r.version ?? 0))
  const reset = <Link to="/ai?tab=rules">查看全部规则</Link>
  if (section && !rows.length) return <Notice>当前版本没有这条规则。{reset}</Notice>
  if (!all.length) return <Empty title="还没有已发布的 AI 规则" action={<Link className="button" to="/ai?tab=proposals">查看提案</Link>}>批准并发布到 AI 专用层后，规则会显示在这里。</Empty>
  return <>
    <section className="ai-panel stack">
      <header>
        <div className="inline"><h2>已发布规则 · {rows.length}{rows.length !== all.length && ` / ${all.length}`}</h2><span className="tag">只读</span></div>
        <p className="hint">{devices ? `已启用设备：${devices}` : '目前没有设备启用 AI 规则'} · <Link to="/devices">管理设备</Link></p>
        {data.dirty && <p className="hint">这里只显示 v{data.version}，不包含未发布的草稿。</p>}
      </header>
      {section ? reset : <div className="ai-rule-filter">
        <input className="input" type="search" aria-label="搜索已发布规则" placeholder="搜索域名、规则或提案" value={q} onChange={(e) => filter('q', e.target.value)} />
        <Select label="按去向筛选" value={line} onChange={(value) => filter('line', value)} placeholder="选择线路"
          options={[{ value: '*', label: '全部线路' }, ...Array.from(new Set(all.map((r) => r.line)), (value) => ({ value, label: labels.get(value) || '未知线路' }))]} />
      </div>}
    </section>
    {!rows.length && <Notice>没有符合条件的规则。{reset}</Notice>}
    {rows.map(({ r, p, title, summary }) => {
      const before = r.previous && labels.get(r.previous)
      const to = labels.get(r.line) || '未知线路'
      return <article key={r.section} className="ai-panel ai-rule-card stack">
        <header>
          <div className="inline"><h3 className="grow">{title}</h3><strong className="tag accent">{before ? `${before} → ${to}` : `走${to}`}</strong></div>
          <p className="hint">{title !== r.domain && r.domain && <><strong>{r.domain}</strong> · </>}{scope(r)}</p>
          {summary && <p className="small ai-rule-summary">{summary}</p>}
        </header>
        <div className="inline small">
          <span className="muted grow">{[r.at && fullTime(r.at), r.source, r.version && `v${r.version}`].filter(Boolean).join(' · ') || '暂无发布来源'}</span>
          {p && <Link to={proposalLink(p.id)}>查看提案</Link>}
        </div>
        <details open={!!section}>
          <summary>查看详情</summary>
          <div className="stack">
            <code className="ai-prompt">{r.rule}</code>
            {before && <p className="hint">原线路为改动前的配置或审批预览结果，不代表实际流量。</p>}
            {p ? <>
              {p.title !== title && <p><strong>原提案：</strong>{p.title}</p>}
              <p className="ai-text"><strong>提案依据：</strong>{p.reason || '未提供'}</p>
              {p.changes.length > 1 && <p className="hint">以下观察涵盖同次提案发布的全部规则。</p>}
              <Observation key={p.id} data={data} proposal={p} />
            </> : <p className="hint">没有可用的原提案，无法查看分析依据和发布效果。</p>}
          </div>
        </details>
      </article>
    })}
  </>
}
