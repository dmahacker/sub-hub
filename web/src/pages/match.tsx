import { useQuery } from '@tanstack/react-query'
import { Search, X } from 'lucide-react'
import { useEffect, useState } from 'react'
import { api } from '../lib/data'
import { layerName, plain, sectionName, targetLabel } from '../lib/format'
import type { Config, Match } from '../lib/types'
import { Dot, IconButton } from '../ui'

export function MatchForm({ e, onMatch }: { e: { c: Config; layers?: string[] }; onMatch?: (m?: Match) => void }) {
  const [host, setHost] = useState('')
  const [asked, setAsked] = useState('')
  // Under the key of the rules, so that it is asked again after every edit.
  const result = useQuery({
    queryKey: ['rules', 'match', asked, e.layers ?? 'all'],
    queryFn: () => {
      const p = new URLSearchParams({ host: asked })
      if (e.layers) p.set('layers', e.layers.join(','))
      return api<Match>('GET', `/match?${p}`)
    },
    enabled: !!asked,
    placeholderData: (old) => old,
    retry: false,
  })
  const m = asked ? result.data : undefined
  const to = m && targetLabel(m.target, e.c)
  useEffect(() => onMatch?.(result.error ? undefined : m), [m, result.error])
  return (
    <>
      <form className="field" onSubmit={(ev) => { ev.preventDefault(); setAsked(host.trim()) }}>
        <label htmlFor="match">查一个域名走哪条线路</label>
        <div className="search">
          <input id="match" className="input" value={host} onChange={(ev) => setHost(ev.target.value)} placeholder="copilot.microsoft.com" spellCheck={false} autoCapitalize="off" />
          <IconButton type="submit" label="测试"><Search size={16} /></IconButton>
        </div>
      </form>
      {asked && (m || result.error) && (
        <div className="match" style={{ flexBasis: '100%', margin: 0 }} role="status">
          <IconButton label="关闭结果" onClick={() => setAsked('')}><X size={15} /></IconButton>
          {result.error && <span className="error-text">{result.error.message}</span>}
          {m && to && !result.error && (
            <>
              <span className="inline"><strong>{m.host}</strong> 属于 {plain(m.category)}，走 {to.color && <Dot color={to.color} />}<strong>{to.text}</strong></span>
              <span className="muted small break">{m.rule === 'FINAL' ? '没有匹配到任何规则，按“其他所有”处理。' : <>匹配的规则：<code>{m.rule}</code>，在 {sectionName(m.section ?? '')}（{layerName(m.layer, e.c.layers)}）</>}</span>
              {m.ipRule && <span className="warn-text small break">这里没有解析 IP，前面还有按 IP 判断的规则。例如匹配到 <code>{m.ipRule}</code> 时，会改按 {plain(m.ipCategory ?? '')} 处理。</span>}
            </>
          )}
        </div>
      )}
    </>
  )
}
