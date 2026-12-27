import { useQuery } from '@tanstack/react-query'
import { CalendarDays, X } from 'lucide-react'
import { useState } from 'react'
import { Link } from 'react-router'
import { api } from '../lib/data'
import { bytes, fullTime } from '../lib/format'
import {
  collectorMode, customRange, dimensions, explore, identityNames, initialView, modeNames, nativeClearHint, observation, pageSize, presets, queryBody,
  statusNames, timeRange, total, trendPath,
  type Change, type Coverage, type Dimension, type Instance, type Period, type Result, type Row, type View,
} from '../lib/stats'
import { Button, Checkbox, Dot, Empty, FormDialog, Loading, Notice, PageHeader, Select, TextField } from '../ui'
import { NativeTiming, useCollectors } from './collectors'

type Update = (change: Change) => void

function TrafficDot({ dimension, value }: { dimension: Dimension; value: string }) {
  if (value === ':direct' || (dimension === 'outbound' && value === 'v:direct')) return <Dot color="sage" />
  if (value === ':own' || (dimension === 'outbound' && value === 'v:proxy')) return <Dot color="blue" />
  if (value === ':missing' || (dimension === 'outbound' && value === 'v:unknown')) return <Dot color="slate" />
  return null
}

function trafficLabel(dimension: Dimension, { key, label }: Pick<Row, 'key' | 'label'>) {
  // A user-defined name can match a special group, even on a different page.
  if (key.startsWith('v:') && dimension !== 'outbound' && ['直连', '自建节点', '未识别'].includes(label)) {
    return `${label}（${dimensions[dimension]}）`
  }
  return label
}

function percent(ratio: number) {
  if (ratio > 0 && ratio < 0.001) return '<0.1%'
  if (ratio < 1 && ratio > 0.999) return '>99.9%'
  return `${Number((ratio * 100).toFixed(1))}%`
}
const coverageText = (c: Coverage) => c.expectedSeconds ? percent(c.coveredSeconds / c.expectedSeconds) : '暂无数据'
const minute = (iso: string) => new Date(iso).toLocaleString('zh-CN', { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })

export function StatsPage() {
  const list = useCollectors()
  if (!list.data) return <Loading error={list.error} retry={() => void list.refetch()} />
  const { instances } = list.data
  return (
    <>
      <PageHeader title="统计" actions={<Link className="button" to="/settings/collectors">流量采集</Link>}>
        只统计经过 Mihomo 的流量。归因是估算，不代表宽带用量或机场账单。
      </PageHeader>
      {list.error && <Notice kind="warn">无法更新实例状态，以下为上次获取的状态。</Notice>}
      {instances.length ? <Explorer instances={instances} /> : (
        <Empty title="还没有采集实例" action={<Link className="button primary" to="/settings/collectors">去设置流量采集</Link>}>
          添加 Mihomo 控制器后，就能查看设备、域名和实际线路的流量。启用之前的数据不会回填。
        </Empty>
      )}
    </>
  )
}

function Explorer({ instances }: { instances: Instance[] }) {
  const [view, setView] = useState(() => initialView(instances[0].id))
  const change: Update = patch => setView(v => explore(v, patch))
  const selected = instances.filter(i => !view.instance || i.id === view.instance)
  const range = timeRange(view.period, new Date())
  const query = useQuery({
    queryKey: ['stats', view.period, view.instance, view.groupBy, view.filters, view.offset, range.from, range.timezone, selected.map(i => i.id)],
    // Resolve relative ranges on each poll, including when the day rolls over.
    queryFn: () => api<Result>('POST', '/stats/query', queryBody(view, new Date())),
    enabled: selected.length > 0, refetchInterval: range.current ? 10000 : false, gcTime: 0,
  })
  return (
    <div className="stack">
      <div className="stats-panel stack">
        <div className="inline">
          <Select label="采集实例" value={view.instance || '*'} onChange={id => change({ instance: id === '*' ? '' : id })}
            options={[...instances.map(i => ({ value: i.id, label: i.name })), { value: '*', label: '全部实例', separated: true }]} />
          {selected.map(i => (
            <span className="inline muted break" key={i.id}>
              <Dot color={i.status === 'collecting' ? 'sage' : i.enabled ? 'ochre' : 'slate'} />
              {selected.length > 1 && i.name + ' · '}{modeNames[collectorMode(i)]} · {statusNames[i.status]} · 最后入库 {i.lastCommit ? fullTime(i.lastCommit) : '暂无'}
              <NativeTiming instance={i} />
            </span>
          ))}
        </div>
        {selected.length > 1 && <p className="hint">各实例直接相加，级联时同一份流量可能被多次统计。</p>}
        {selected.some(i => i.mode === 'native') && <p className="hint">原生分钟每 60 秒读取一次，短暂断连后最多补采最近 10 个已结束分钟。启用或切入后从首个完整分钟开始统计。{nativeClearHint}。</p>}
        {selected.some(i => i.status !== 'collecting') && <p className="warn-text">仍可查询已入库的历史。停用期间的流量和连接快照的缺口不会补记。</p>}
        <PeriodPicker period={view.period} range={range} change={change} />
        {view.filters.length > 0 && <div className="inline">
          <strong>已筛选</strong>
          {view.filters.map(f => (
            <Button key={`${f.dimension}:${f.key}`} className="stats-filter" onClick={() => change({ remove: f })}>
              <TrafficDot dimension={f.dimension} value={f.key} />
              <span>{dimensions[f.dimension]} · {trafficLabel(f.dimension, f)}</span><X size={14} aria-label="移除" />
            </Button>
          ))}
          <Button kind="quiet" onClick={() => change({ clear: true })}>清空筛选</Button>
        </div>}
      </div>
      {!selected.length ? <Notice kind="warn">该实例已删除，请重新选择实例。</Notice>
        : !query.data || query.error ? <Loading error={query.error} retry={() => void query.refetch()} />
          : <StatsResults result={query.data} instances={selected} view={view} change={change} />}
    </div>
  )
}

function PeriodPicker({ period, range, change }: { period: Period; range: ReturnType<typeof timeRange>; change: Update }) {
  const [editing, setEditing] = useState(false)
  return (
    <div className="inline">
      {(Object.keys(presets) as (keyof typeof presets)[]).map(p => (
        <button key={p} className="choice" aria-pressed={period === p} onClick={() => change({ period: p })}>{presets[p]}</button>
      ))}
      <button className="choice" aria-pressed={typeof period === 'object'} onClick={() => setEditing(true)}>
        <CalendarDays size={15} aria-hidden />{typeof period === 'object' ? `${minute(range.from)} – ${minute(range.to)}` : '自定义'}
      </button>
      <span className="grow" />
      <span className="muted small">本地时区 · {range.timezone}{range.current && ' · 当前分钟未完，每 10 秒刷新'}</span>
      {editing && <CustomPeriod range={range} change={change} onClose={() => setEditing(false)} />}
    </div>
  )
}

function CustomPeriod({ range, change, onClose }: { range: ReturnType<typeof timeRange>; change: Update; onClose: () => void }) {
  const [from, setFrom] = useState(range.from.slice(0, 16))
  const [to, setTo] = useState(range.to.slice(0, 16))
  const period = customRange(from, to)
  return (
    <FormDialog title="自定义时间" submit="查询" description={`按本地时间（${range.timezone}）查询，最长 35 天。`}
      disabled={!period} onClose={onClose} onSubmit={async () => {
        if (!period) return false
        change({ period })
        return true
      }}>
      <TextField type="datetime-local" label="开始时间" required value={from} onChange={setFrom} />
      <TextField type="datetime-local" label="结束时间（不含）" required value={to} onChange={setTo} />
      {!period && <p className="warn-text">请选择有效的起止时间，结束时间须晚于开始时间且相隔不超过 35 天。</p>}
    </FormDialog>
  )
}

export function StatsResults({ result, view, instances, change }: { result: Result; view: View; instances: Instance[]; change: Update }) {
  const { summary, coverage, sessions } = result
  const filtered = view.filters.length > 0
  const state = observation(coverage.coveredSeconds, total(summary.total), filtered, total(coverage.unknown))
  const name = (id: string) => instances.find(i => i.id === id)?.name ?? id
  const cards = { total: filtered ? '匹配量' : '观测总量', proxy: '代理', direct: '直连', unknown: '未归因' }
  return (
    <>
      {state !== 'missing' && <div className="stats-cards">
        {(Object.keys(cards) as (keyof typeof cards)[]).map(key => (
          <div key={key}>
            <h3>{cards[key]}</h3><strong>{bytes(total(summary[key]))}</strong>
            <p className="inline small"><span>↓ {bytes(summary[key].download)}</span><span>↑ {bytes(summary[key].upload)}</span></p>
          </div>
        ))}
      </div>}
      {!coverage.coveredSeconds && state !== 'missing' && <Notice kind="warn">所选时段没有覆盖时长，但分钟边界记录了流量增量。趋势图保留缺口。</Notice>}
      {state === 'missing' && <Notice>
        {instances.every(i => !i.lastSample && !i.lastCommit) ? '还没有采样。' : '所选时段没有采集数据。'}
        这不等于流量为零，请检查采集状态或换个时段。
      </Notice>}
      {state === 'zero' && <Notice>覆盖时段内观测流量为零。</Notice>}
      {state === 'unmatched' && <Notice>没有匹配这些筛选条件的流量。可以移除部分条件再试。</Notice>}
      <section className="stats-panel stack">
        {state !== 'missing' && result.series.length > 0 && <Trend result={result} filtered={filtered} />}
        <div className="inline break">
          <strong>整体覆盖 {coverageText(coverage)}</strong>
          <span>未归因 {state === 'missing' ? '—' : bytes(total(coverage.unknown))}</span>
          <span className={result.conflicts ? 'warn-text' : ''}>计数冲突 {result.conflicts} 次</span>
          <span className="grow" />
          <span className="muted small">{minute(result.from)} – {minute(result.to)}（不含）</span>
        </div>
        <div>
          <div className="inline break">{coverage.instances.map(i => <span key={i.id}>{name(i.id)} · {coverageText(i)}</span>)}</div>
          <p className="hint">整体覆盖按所有选中实例在这段时间内已流逝的秒数计算，不受明细筛选影响。未启用、停用和断采均算缺失。缺口表示没有覆盖；未归因是已记录但无法确定出站的流量。</p>
        </div>
      </section>
      <details className="stats-panel stats-timeline">
        <summary>运行时间轴 · {sessions.length} 段<span className="muted small">按实例和时间查看</span></summary>
        <p className="hint">时间不是精确切换时刻。原生统计只记录有流量证据的分钟，同一分钟可有多个段。路径已核验不代表完整配置一致。</p>
        <p className="hint">运行段看当时发生的流量；归属段看连接来自哪一段，长连接可跨段。配置合并同一成品的归属量，三个视角不可相加。</p>
        {!sessions.length && <p className="muted">此时段没有运行记录。</p>}
        <ol>{sessions.map(s => (
          <li key={s.id} className="inline break">
            <div className="grow">
              <h3>{name(s.instanceId)} · {fullTime(s.from)} — {s.to ? fullTime(s.to) : '未结束'}</h3>
              <span className="muted">{identityNames[s.state]}{s.device && ` · ${s.device}`}{s.config && ` · ${s.config}`}</span>
            </div>
            {s.config && <Button onClick={() => change({ add: [{ dimension: 'config', key: s.config, label: `${s.device} · ${s.config}` }] })}>筛选配置</Button>}
            <Button onClick={() => change({ add: [{ dimension: 'observedSession', key: s.id, label: `${name(s.instanceId)} ${fullTime(s.from)}` }] })}>筛选运行段</Button>
          </li>
        ))}</ol>
      </details>
      <section className="stats-panel stack">
        <div>
          <h2>流量明细</h2>
          <p className="hint">点行筛选，再切换维度继续查。同一维度多选时匹配任一项，不同维度须同时匹配。没有对应标签的流量不分摊。</p>
        </div>
        <div className="choices" aria-label="分组维度" role="group">
          {(Object.keys(dimensions) as Dimension[]).map(d => (
            <button key={d} className="choice" aria-pressed={view.groupBy === d} onClick={() => change({ groupBy: d })}>{dimensions[d]}</button>
          ))}
        </div>
        {view.groupBy === 'config' && <p className="hint">按连接归属配置合计。未识别项单独汇总，不代表出站未知。</p>}
        {view.groupBy === 'originSession' && <p className="hint">按连接最初归属的段查看，包括切换后仍在传输的长连接。</p>}
        {view.groupBy === 'observedSession' && <p className="hint">按流量发生时的运行段查看，不按连接最初归属拆分。</p>}
        <Breakdown key={view.groupBy} view={view} result={result} change={change} />
      </section>
    </>
  )
}

function Trend({ result, filtered }: { result: Result; filtered: boolean }) {
  const { series, granularity } = result
  const [cursor, setCursor] = useState<number | null>(null)
  const index = Math.min(cursor ?? series.length - 1, series.length - 1)
  const point = series[index]
  const peak = Math.max(1, ...series.map(b => Math.max(b.download, b.upload)))
  const unit = { minute: '分钟', hour: '小时', day: '天' }[granularity]
  const detail = point.coveredSeconds ? `下载 ${bytes(point.download)} · 上传 ${bytes(point.upload)} · 覆盖 ${coverageText(point)}` : '无覆盖'
  return (
    <div className="stats-trend">
      <div className="inline">
        <h2 className="grow">{filtered ? '匹配量' : '流量'}趋势 · 每{unit}</h2>
        <Dot color="blue" />下载<Dot color="clay" />上传<span className="tag warn">底色表示部分覆盖</span>
      </div>
      <div className="stats-plot">
        <span className="small muted">{bytes(peak)}</span>
        <svg viewBox={`0 -2 ${series.length} 104`} preserveAspectRatio="none" aria-hidden>
          {series.map((b, i) => b.coveredSeconds > 0 && b.coveredSeconds < b.expectedSeconds &&
            <rect key={b.from} x={i} width="1" height="100" fill="var(--warn-soft)" />)}
          <path data-color="blue" d={trendPath(series, 'download', peak)} />
          <path data-color="clay" d={trendPath(series, 'upload', peak)} strokeDasharray="5 3" />
          <line x1={index + 0.5} x2={index + 0.5} y2="100" stroke="var(--line-strong)" vectorEffect="non-scaling-stroke" />
        </svg>
        <input type="range" min="0" max={series.length - 1} value={index} aria-label="查看趋势时段" aria-valuetext={`${minute(point.from)} ${detail}`}
          onChange={e => setCursor(+e.target.value)} onPointerMove={e => {
            const box = e.currentTarget.getBoundingClientRect()
            setCursor(Math.max(0, Math.floor((e.clientX - box.left) / box.width * series.length)))
          }} />
      </div>
      <div className="inline small muted">{minute(series[0].from)}<span className="grow" />{minute(series.at(-1)!.to)}</div>
      <div className="inline"><strong>{minute(point.from)} – {minute(point.to)}</strong>{detail}<span className="grow" /><span className="hint">空白表示缺少数据</span></div>
    </div>
  )
}

function Breakdown({ view, result, change }: { view: View; result: Result; change: Update }) {
  const { groupBy, offset, pending } = view
  const { rows, totalRows } = result
  const amount = total(result.summary.total)
  const apply = (row: Row) => {
    if (groupBy === 'instance') change({ instance: row.key })
    else change({ add: [{ dimension: groupBy, key: row.key, label: row.label }] })
  }
  return (
    <>
      {pending.length > 0 && <div className="inline">
        <Button kind="primary" onClick={() => change({ add: pending })}>筛选所选 {pending.length} 项</Button>
        <Button kind="quiet" onClick={() => change({ pending: [] })}>取消选择</Button>
      </div>}
      {rows.length > 0 && <div className="stats-table">
        <table aria-label={`按${dimensions[groupBy]}分组`}>
          <thead><tr><th>{dimensions[groupBy]}</th><th>下载</th><th>上传</th><th>合计</th><th>占{view.filters.length ? '匹配量' : '总量'}</th></tr></thead>
          <tbody>{rows.map(row => {
            const share = amount ? total(row) / amount : 0
            const label = trafficLabel(groupBy, row)
            return (
              <tr key={row.key} onClick={() => apply(row)}>
                <td><div className="inline">
                  {groupBy !== 'instance' && <span onClick={e => e.stopPropagation()}>
                    <Checkbox label={`选择${label}`} checked={pending.some(f => f.key === row.key)} onChange={checked => change({
                      pending: checked ? [...pending, { dimension: groupBy, key: row.key, label: row.label }] : pending.filter(f => f.key !== row.key),
                    })} />
                  </span>}
                  <TrafficDot dimension={groupBy} value={row.key} />
                  <button className="grow break" title={`筛选${dimensions[groupBy]}`}>{label}</button>
                </div></td>
                <td>{bytes(row.download)}</td><td>{bytes(row.upload)}</td><td><strong>{bytes(total(row))}</strong></td>
                <td><span className="stats-share"><i style={{ width: `${share * 100}%` }} /></span>{percent(share)}</td>
              </tr>
            )
          })}</tbody>
        </table>
      </div>}
      <div className="inline">
        <span className="grow muted">共 {totalRows} 项{totalRows > 0 && ` · 第 ${offset / pageSize + 1} / ${Math.ceil(totalRows / pageSize)} 页`}</span>
        {(offset > 0 || totalRows > pageSize) && <>
          <Button disabled={!offset} onClick={() => change({ offset: offset - pageSize })}>上一页</Button>
          <Button disabled={offset + pageSize >= totalRows} onClick={() => change({ offset: offset + pageSize })}>下一页</Button>
        </>}
      </div>
    </>
  )
}
