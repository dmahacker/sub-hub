import { useQueries } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { condition, conditionRules, COUNTRIES, KINDS, PORTS, type Condition, type Kind } from '../lib/conditions'
import { api } from '../lib/data'
import { plain, targetLabel } from '../lib/format'
import { AI_LAYER, aiScope } from '../lib/layers'
import { parseSites } from '../lib/sites'
import type { Config, Match } from '../lib/types'
import { Checkbox, Choices, Dot, Field, SelectField, TextField } from '../ui'

/** The form for one condition. Several kinds are offered if given. */
export function ConditionInput({ d, onChange, kinds, single, autoFocus }: { d: Condition; onChange: (d: Condition) => void; kinds?: Kind[]; single?: boolean; autoFocus?: boolean }) {
  const set = (change: Partial<Condition>) => onChange({ ...d, ...change })
  const { bad } = conditionRules(d)
  const ports = d.text.split(/[\s,，、/]+/).filter(Boolean)
  const wrong = bad.length > 0 && <span className="error-text">看不懂：{bad.join('、')}</span>
  return (
    <>
      {kinds && kinds.length > 1 && <Choices label="按什么区分" value={d.kind} options={kinds.map((k) => ({ value: k, label: KINDS[k] }))} onChange={(kind) => onChange(condition(kind))} />}
      {d.kind === 'site' && (
        <>
          {single ? <TextField label="网址或域名" value={d.text} autoFocus={autoFocus} onChange={(text) => set({ text })} hint={wrong || undefined} />
            : (
              <Field label="网址或域名" hint={wrong || '直接粘贴网址就行，可以一次粘贴多个。'}>
                {(id) => <textarea id={id} className="input sites" autoFocus={autoFocus} value={d.text} onChange={(e) => set({ text: e.target.value })} spellCheck={false} placeholder={'https://www.example.com/page\nexample.org'} />}
              </Field>
            )}
          <Choices label="范围" value={d.exact ? 'exact' : 'all'} onChange={(v) => set({ exact: v === 'exact' })} options={[{ value: 'all', label: '整个网站' }, { value: 'exact', label: '仅这个地址' }]}
            hint={d.exact ? '例如只算 www.example.com，不算 img.example.com。' : '包括它的所有子域名，例如 img.example.com。'} />
        </>
      )}
      {d.kind === 'keyword' && <TextField label="关键词" value={d.text} autoFocus={autoFocus} onChange={(text) => set({ text })} placeholder="google" hint={wrong || '域名里只要出现这个词就算，容易误伤，尽量用长一点的词。'} />}
      {d.kind === 'ip' && (
        <>
          <TextField label="IP 或网段" value={d.text} autoFocus={autoFocus} onChange={(text) => set({ text })} placeholder="192.0.2.1 或 192.0.2.0/24" hint={wrong || undefined} />
          <Checkbox checked={d.resolve} onChange={(resolve) => set({ resolve })}>网站的服务器在这些 IP 上时也算（打开网页会稍慢）</Checkbox>
        </>
      )}
      {d.kind === 'port' && (
        <div className="field">
          <span className="label">端口</span>
          <div className="choices">
            {PORTS.map(([port, name]) => (
              <button key={port} type="button" className="choice" aria-pressed={ports.includes(port)}
                onClick={() => set({ text: (ports.includes(port) ? ports.filter((x) => x !== port) : [...ports, port]).join(' ') })}>{port} <span className="muted small">{name}</span></button>
            ))}
          </div>
          <input className="input" aria-label="其他端口" value={d.text} onChange={(e) => set({ text: e.target.value })} placeholder="也可以自己填，例如 8080 或 8000-9000" />
          {wrong && <p className="hint">{wrong}</p>}
        </div>
      )}
      {d.kind === 'app' && <TextField label="程序名" value={d.text} autoFocus={autoFocus} onChange={(text) => set({ text })} placeholder="steam.exe" hint="只对运行代理客户端的那台设备有效。客户端装在路由器上时，认不出其他设备上的程序。" />}
      {d.kind === 'country' && (
        <SelectField label="国家或地区" value={d.text} onChange={(text) => set({ text })} placeholder="请选择" options={Object.entries(COUNTRIES).map(([value, label]) => ({ value, label }))}
          hint="看的是网站服务器在哪里。其他分类都不包含的网站，才会这样判断。" />
      )}
    </>
  )
}

/** Tells where the sites go now. */
export function SitesNow({ text, c }: { text: string; c: Config }) {
  const [asked, setAsked] = useState(text)
  useEffect(() => {
    const t = setTimeout(() => setAsked(text), 300)
    return () => clearTimeout(t)
  }, [text])
  const hosts = parseSites(asked).hosts.slice(0, 5)
  const now = useQueries({ queries: hosts.map((host) => ({ queryKey: ['rules', 'match', host, 'all'], queryFn: () => api<Match>('GET', `/match?host=${encodeURIComponent(host)}`), retry: false })) })
  return (
    <ul className="now" aria-live="polite">
      {hosts.map((host, i) => {
        const m = now[i].data
        if (!m) return null
        const to = targetLabel(m.target, c)
        return <li key={host}><strong className="break">{host}</strong> <span className="muted">现在走</span> <Dot color={to.color ?? m.target.kind} />{to.text}<span className="muted">（{m.layer === AI_LAYER ? `AI · ${aiScope(m.rule)}` : m.rule === 'FINAL' ? '其他所有' : plain(m.category)}）</span></li>
      })}
    </ul>
  )
}
