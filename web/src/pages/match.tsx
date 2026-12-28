import { useQuery } from '@tanstack/react-query'
import { Search, X } from 'lucide-react'
import { useEffect, useState } from 'react'
import { Link } from 'react-router'
import { AI_LAYER, aiRulesLink, aiScope } from '../lib/layers'
import { describeRule } from '../lib/conditions'
import { api } from '../lib/data'
import { layerName, plain, sectionName, targetLabel } from '../lib/format'
import type { Config, Match } from '../lib/types'
import { Button, Dot, IconButton } from '../ui'

export function MatchOrigin({ m }: { m: Match }) {
  if (m.layer === AI_LAYER) return <Link className="break" to={aiRulesLink(m.section)}>AI · 只读 · {aiScope(m.rule)} · 查看详情</Link>
  return <span className="muted">{m.rule === 'FINAL' ? '没有分类包含它，按“其他所有”处理' : `属于 ${plain(m.category)}`}</span>
}

/** Tells where a site goes. `detail` names the rule behind it. */
export function MatchForm({ c, layers, detail, onMatch, onChange }: { c: Config; layers?: string[]; detail?: boolean; onMatch?: (m?: Match) => void; onChange?: (host: string) => void }) {
  const [host, setHost] = useState('')
  const [asked, setAsked] = useState('')
  // Under the key of the rules, so that it is asked again after every edit.
  const result = useQuery({
    queryKey: ['rules', 'match', asked, layers ?? 'all'],
    queryFn: () => {
      const p = new URLSearchParams({ host: asked })
      if (layers) p.set('layers', layers.join(','))
      return api<Match>('GET', `/match?${p}`)
    },
    enabled: !!asked,
    placeholderData: (old) => old,
    retry: false,
  })
  const m = asked ? result.data : undefined
  const to = m && targetLabel(m.target, c)
  useEffect(() => onMatch?.(result.error ? undefined : m), [m, result.error])
  return (
    <>
      <form className="field" onSubmit={(ev) => { ev.preventDefault(); setAsked(host.trim()) }}>
        <label htmlFor="match">查一个网站走哪条线路</label>
        <div className="search">
          <input id="match" className="input" value={host} onChange={(ev) => setHost(ev.target.value)} placeholder="粘贴网址，例如 youtube.com" spellCheck={false} autoCapitalize="off" />
          <IconButton type="submit" label="查询"><Search size={16} /></IconButton>
        </div>
      </form>
      {asked && (m || result.error) && (
        <div className="match" style={{ flexBasis: '100%', margin: 0 }} role="status">
          <IconButton label="关闭结果" onClick={() => setAsked('')}><X size={15} /></IconButton>
          {result.error && <span className="error-text">{result.error.message}</span>}
          {m && to && !result.error && (
            <>
              <span className="inline">
                <strong className="break">{m.host}</strong> 走 <Dot color={to.color ?? m.target.kind} /><strong>{to.text}</strong>
                <MatchOrigin m={m} />
                {onChange && m.layer !== AI_LAYER && <Button onClick={() => onChange(m.host)}>改走别处</Button>}
              </span>
              {detail && m.rule !== 'FINAL' && <span className="muted small break">匹配的规则：<code>{m.rule}</code>{m.layer !== AI_LAYER && <>，在 {sectionName(m.section ?? '')}（{layerName(m.layer, c.layers)}）</>}</span>}
              {m.ipRule && m.ipCategory !== m.category && <span className="muted small break">如果它的服务器{m.ipRule.startsWith('GEOIP') ? '在' : '属于'}{describeRule(m.ipRule).text}，会改按“{plain(m.ipCategory ?? '')}”处理。</span>}
            </>
          )}
        </div>
      )}
    </>
  )
}
