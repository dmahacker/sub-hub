import { useLayoutEffect, useRef, useState, type RefObject } from 'react'
import { Link } from 'react-router'
import { useDraft, usePreview, useSources, useStatus, useView } from '../lib/data'
import { ago, fullTime, hasTime, MODES, plain } from '../lib/format'
import type { Category, Config, Line, Match, Source, Target, View } from '../lib/types'
import { Badge, Loading } from '../ui'
import { CopyLink } from './devices'
import { MatchForm } from './match'

export function OverviewPage() {
  const draft = useDraft()
  const sources = useSources()
  const status = useStatus()
  const view = useView()
  const [match, setMatch] = useState<Match>()
  if (!draft.data || !sources.data || !status.data) return <Loading error={draft.error ?? sources.error ?? status.error} />
  const c = draft.data.config
  const steps = [
    { done: sources.data.some((s) => s.current), to: '/sources', label: '添加机场', hint: '填订阅链接，或直接粘贴节点' },
    { done: c.lines.length > 0, to: '/lines', label: '组合线路', hint: '比如“高质量”和“大流量”' },
    { done: !!c.base.url && !!c.defaultLine, to: '/traffic?tab=rules', label: '选分流规则', hint: '例如 ACL4SSR，再给每类流量指定线路' },
    { done: c.devices.length > 0, to: '/devices', label: '添加设备', hint: '每台设备有一个固定的订阅链接' },
    { done: status.data.version > 0, to: '', label: '发布', hint: '点页面底部的“发布”，链接就能用了' },
  ]
  const ready = steps.every((s) => s.done)
  const map = c.lines.length > 0 && !!c.base.url
  const nodes = sources.data.reduce((n, s) => n + (s.enabled ? s.nodes : 0), 0)
  return (
    <>
      {!ready && <Journey steps={steps} short={map} />}
      {map && (
        <>
          <header className="overview-head">
            <div className="grow">
              {ready ? <h1>线路图</h1> : <h2>线路图</h2>}
              <p className="muted">{sources.data.length} 个机场，{nodes} 个节点，{c.lines.length} 条线路</p>
            </div>
            <MatchForm e={{ c }} onMatch={setMatch} />
          </header>
          {view.data ? <TrackMap v={view.data} c={c} sources={sources.data} match={match} /> : <Loading error={view.error} retry={() => void view.refetch()} />}
          {c.devices.length > 0 && (
            <section className="terminals" aria-label="设备">
              {c.devices.map((d) => {
                const s = status.data.devices.find((x) => x.id === d.id)
                return (
                  <div key={d.id}>
                    <div className="grow">
                      <Link to="/devices"><strong>{d.name}</strong></Link>
                      <div className="muted small" title={fullTime(s?.fetchedAt)}>{!s?.ready ? '发布后可用' : hasTime(s.fetchedAt) ? `${ago(s.fetchedAt)}拉取过订阅` : '还没有拉取过订阅'}</div>
                    </div>
                    <CopyLink id={d.id} />
                  </div>
                )
              })}
            </section>
          )}
        </>
      )}
    </>
  )
}

/** Calls back with the element whenever it changes size. */
function useMeasured(ref: RefObject<HTMLElement | null>, measure: (el: HTMLElement) => void, key: string) {
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const run = () => measure(el)
    run()
    const observer = new ResizeObserver(run)
    observer.observe(el)
    return () => observer.disconnect()
  }, [key])
}

interface Step { done: boolean; to: string; label: string; hint: string }

/** The setup as a route: tracks fill with colour up to the current station. */
function Journey({ steps, short }: { steps: Step[]; short: boolean }) {
  const box = useRef<HTMLElement>(null)
  const [{ w, h }, setSize] = useState({ w: 0, h: 0 })
  useMeasured(box, (el) => setSize({ w: el.clientWidth, h: el.clientHeight }), '')
  const current = steps.findIndex((s) => !s.done)
  const left = steps.filter((s) => !s.done).length
  const step = w / steps.length
  const rise = Math.max(0, Math.min((h - 230) / (steps.length - 1), step * 0.55))
  const x = (i: number) => i * step + 16
  const y = (i: number) => h - 150 - i * rise
  const track = (i: number, shift: number) =>
    `M${i ? x(i) : -2000} ${y(i) + shift}${i < steps.length - 1 ? `H${x(i + 1) - rise}L${x(i + 1)} ${y(i + 1) + shift}` : `H${w + 2000}`}`
  return (
    <section ref={box} className={`journey ${short ? 'short' : ''}`} aria-label="开始使用">
      <header>
        <h1>{left === steps.length ? '五步配好订阅' : `还差 ${left} 步`}</h1>
        <p className="muted">把几家机场合成一个链接，什么流量走哪条线路由你定。</p>
      </header>
      {w > 0 && (
        <svg aria-hidden>
          {['sage', 'clay', 'blue'].map((color, n) => steps.map((_, i) => (
            <path key={color + i} data-color={color} className={i < current ? '' : 'ahead'} d={track(i, (n - 1) * 11)} />
          )))}
          {steps.map((s, i) => <rect key={s.label} className={i === current ? 'now' : s.done ? 'done' : ''} x={x(i) - 10} y={y(i) - 22} width={20} height={44} rx={10} />)}
        </svg>
      )}
      <ol>
        {steps.map((s, i) => (
          <li key={s.label} className={i === current ? 'now' : s.done ? 'done' : ''} aria-current={i === current ? 'step' : undefined}
            style={{ '--x': `${x(i) - 10}px`, '--y': `${y(i) + 34}px`, '--w': `${step - 28}px` } as React.CSSProperties}>
            <strong>{s.to && i !== current ? <Link to={s.to}>{s.label}</Link> : s.label}</strong>
            <span className="muted small">{s.done ? '已完成' : s.hint}</span>
            {i === current && s.to && <Link className="button primary" to={s.to}>{s.label}</Link>}
          </li>
        ))}
      </ol>
    </section>
  )
}

export interface Route { key: string; name: string; color: string; line?: Line; stations: Category[] }

/** `all` keeps the built-in destinations that nothing uses. */
export function routes(v: View, c: Config, all = false): Route[] {
  const order = [...new Set([...v.sections.map((s) => s.category), v.final])]
  const stations = order.map((name) => v.categories.find((x) => x.name === name)).filter((x) => !!x)
  const of = (key: string) => stations.filter((s) => routeOf(s.target, c) === key)
  const list: Route[] = [
    ...c.lines.map((l) => ({ key: l.id, name: l.name, color: l.color, line: l, stations: of(l.id) })),
    { key: 'direct', name: '直连', color: 'direct', stations: of('direct') },
    { key: 'reject', name: '拦截', color: 'reject', stations: of('reject') },
  ]
  return list.filter((r) => all || r.line || r.stations.length)
}

export const routeOf = (t: Target, c: Config) => (t.kind === 'line' ? t.line : t.kind === 'default' ? c.defaultLine : t.kind)

const trackY = 17 // centre of the track in a row, as in styles.css

function TrackMap({ v, c, sources, match }: { v: View; c: Config; sources: Source[]; match?: Match }) {
  const box = useRef<HTMLDivElement>(null)
  const [paths, setPaths] = useState<{ source: string; line: string; color: string; d: string }[]>([])
  const [hover, setHover] = useState('')
  const list = routes(v, c)
  const used = (id: string) => c.lines.filter((l) => l.sources?.includes(id))

  useMeasured(box, (el) => {
    const origin = el.getBoundingClientRect()
    const find = (kind: string, id: string) => [...el.querySelectorAll<HTMLElement>(`[data-${kind}]`)].find((x) => x.dataset[kind] === id)?.getBoundingClientRect()
    setPaths(sources.flatMap((s) => used(s.id).flatMap((l, i, all) => {
      const a = find('source', s.id)
      const b = find('line', l.id)
      if (!a || !b) return []
      const gap = Math.min(8, 36 / all.length) // several lines leave a source side by side
      const x1 = a.right - origin.left
      const y1 = a.top + a.height / 2 - origin.top + (i - (all.length - 1) / 2) * gap
      const x2 = b.left - origin.left
      const y2 = b.top + trackY - origin.top
      const x = x1 + ((c.lines.indexOf(l) + 1) * (x2 - x1)) / (c.lines.length + 1)
      const dy = y2 - y1
      const r = Math.min(12, Math.abs(dy) / 2, (x2 - x1) / (c.lines.length + 1))
      const down = Math.sign(dy) * r
      return [{ source: s.id, line: l.id, color: l.color, d: `M${x1} ${y1}H${x - r}Q${x} ${y1} ${x} ${y1 + down}V${y2 - down}Q${x} ${y2} ${x + r} ${y2}H${x2}` }]
    })))
  }, JSON.stringify([c.lines, sources.map((s) => s.id), list.map((r) => r.stations.length)]))

  const matched = match && routeOf(match.target, c)
  const dimmed = (key: string) => (hover ? !used(hover).some((l) => l.id === key) : !!matched && matched !== key)
  const count = (name: string) => v.sections.reduce((n, s) => n + (s.category === name ? s.count : 0), 0)
  return (
    <div ref={box} className="map">
      <svg aria-hidden>
        {paths.map((p) => <path key={p.source + p.line} data-color={p.color} className={(hover ? hover !== p.source : dimmed(p.line)) ? 'dim' : ''} d={p.d} />)}
      </svg>
      <ul className="origins" aria-label="机场">
        {sources.map((s) => (
          <li key={s.id} data-source={s.id} className={used(s.id).length ? '' : 'unused'} onMouseEnter={() => setHover(used(s.id).length ? s.id : '')} onMouseLeave={() => setHover('')}>
            <Link to="/sources" onFocus={() => setHover(used(s.id).length ? s.id : '')} onBlur={() => setHover('')}>{s.name}</Link>
            <span className={`small ${s.pending || s.lastError ? 'warn-text' : 'muted'}`}>
              {!s.enabled ? '已停用' : s.pending ? '新内容待确认' : s.lastError ? '更新失败' : used(s.id).length ? `${s.nodes} 个节点` : '没有线路使用'}
            </span>
          </li>
        ))}
        {!sources.length && <li className="unused"><Link to="/sources">添加机场</Link></li>}
      </ul>
      <div className="routes">
        {list.map((r) => (
          <section key={r.key} className={`route ${dimmed(r.key) ? 'dim' : ''}`} data-color={r.color} aria-label={r.name}>
            <RouteHead r={r} sources={sources} />
            <ul className={r.stations.length ? 'stations' : 'stations none'}>
              {r.stations.map((s) => (
                <li key={s.name} className={match?.category === s.name ? 'hit' : ''}>
                  <Link to={`/traffic?show=${encodeURIComponent(s.name)}`}>{s.name === v.final ? '其他所有' : plain(s.name)}</Link>
                  <span className="muted small">{s.name === v.final ? plain(s.name) : `${count(s.name)} 条规则`}</span>
                </li>
              ))}
              {!r.stations.length && <li><Link to="/traffic">还没有流量走这里</Link></li>}
            </ul>
          </section>
        ))}
      </div>
    </div>
  )
}

export function RouteHead({ r, sources }: { r: Route; sources: Source[] }) {
  if (!r.line) return <div className="route-head"><Badge name={r.name} color={r.color} /><strong>{r.name}</strong><span className="muted small">{r.key === 'reject' ? '不让连接' : '不经过机场'}</span></div>
  return <LineHead l={r.line} sources={sources} />
}

function LineHead({ l, sources }: { l: Line; sources: Source[] }) {
  const preview = usePreview(l)
  const nodes = preview.data?.reduce((n, g) => n + g.nodes.length, 0)
  return (
    <div className="route-head" data-line={l.id}>
      <Badge name={l.name} color={l.color} />
      <strong><Link to="/lines">{l.name}</Link></strong>
      <span className={`small ${nodes === 0 ? 'warn-text' : 'muted'}`}>{nodes === 0 ? '没有可用节点' : `${MODES[l.mode]}${nodes === undefined ? '' : `，${nodes} 个节点`}`}</span>
      <span className="muted small feeds">{sources.filter((s) => l.sources?.includes(s.id)).map((s) => s.name).join('、')}</span>
    </div>
  )
}
