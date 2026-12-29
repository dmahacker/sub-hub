import { useState } from 'react'
import type { Config, LineHealth, LineMode } from '../lib/types'
import { Checkbox, Choices, TextField } from '../ui'

const probe = { url: 'https://www.gstatic.com/generate_204', timeout: 5000, expectedStatus: '204' }
const presets = [
  { name: '节省资源', hint: '适合不常用的备用线路。', settings: { ...probe, interval: 300, maxFailedTimes: 5, tolerance: 50, lazy: true } },
  { name: '均衡', hint: '适合日常浏览。', settings: { ...probe, interval: 120, maxFailedTimes: 3, tolerance: 50, lazy: true } },
  { name: '快速恢复', hint: '推荐给大流量线路。空闲时也会检查所有节点。', settings: { ...probe, interval: 60, maxFailedTimes: 2, tolerance: 50, lazy: false } },
  { name: '高可用', hint: '检查频繁，建议只用于节点较少的关键线路。', settings: { ...probe, interval: 30, maxFailedTimes: 2, tolerance: 100, lazy: false } },
] as const

type Strategy = '跟随全局' | typeof presets[number]['name'] | '自定义'
const options = ['跟随全局', ...presets.map((p) => p.name), '自定义'].map((name) => ({ value: name as Strategy, label: name }))

export function healthName(value?: LineHealth): Strategy {
  if (!value) return '跟随全局'
  return presets.find(({ settings }) => (Object.keys(settings) as (keyof LineHealth)[])
    .every((k) => settings[k] === value[k]))?.name ?? '自定义'
}

export function chooseHealth(name: Strategy, defaults: Config['test'], current?: LineHealth): LineHealth | undefined {
  if (name === '跟随全局') return undefined
  if (name === '自定义') return current ?? { ...defaults, timeout: 5000, maxFailedTimes: 5, lazy: true, expectedStatus: '*' }
  return { ...presets.find((p) => p.name === name)!.settings }
}

export function HealthEditor({ mode, defaults, value, onChange }: {
  mode: LineMode; defaults: Config['test']; value?: LineHealth; onChange: (health?: LineHealth) => void
}) {
  // Keep the fields visible even when the edited values match a preset.
  const [editing, setEditing] = useState(healthName(value) === '自定义')
  if (mode === 'manual') return null
  const name = editing ? '自定义' : healthName(value)
  const preset = presets.find((p) => p.name === name)
  const hint = preset
    ? `${preset.hint}每 ${preset.settings.interval} 秒${preset.settings.lazy ? '按需' : '持续'}检查，短时失败 ${preset.settings.maxFailedTimes} 次触发复测，容差 ${preset.settings.tolerance} 毫秒。选“自定义”可微调。`
    : editing ? '只用于这条线路，不跟随全局变化。' : `使用全局测速设置：间隔 ${defaults.interval} 秒，容差 ${defaults.tolerance} 毫秒。`
  const update = (patch: Partial<LineHealth>) => { if (value) onChange({ ...value, ...patch }) }
  const number = (key: 'interval' | 'timeout' | 'maxFailedTimes' | 'tolerance', label: string, min: number, max: number) => (
    <TextField label={label} type="number" min={min} max={max} required value={Number.isFinite(value?.[key]) ? value?.[key] : ''}
      onChange={(v) => update({ [key]: v === '' ? NaN : Number(v) })} />
  )
  return (
    <div className="stack">
      <Choices label="健康检查" value={name} options={options} onChange={(next) => {
        setEditing(next === '自定义')
        onChange(chooseHealth(next, defaults, value))
      }} hint={hint + (mode === 'fallback' ? ' 备用组和机场子组共用此设置，容差只用于子组选点。' : '')} />
      {editing && value && <>
        <TextField label="测速地址" type="url" required value={value.url} onChange={(url) => update({ url })} hint="使用 HTTP 或 HTTPS 地址。测速成功不代表所有业务都可用。" />
        <div className="fields">
          {number('interval', '间隔（秒）', 10, 86400)}
          {number('tolerance', '切换容差（毫秒）', 0, 10000)}
          {number('timeout', '超时（毫秒）', 1000, 60000)}
          {number('maxFailedTimes', '触发复测的失败次数', 2, 100)}
        </div>
        <p className="hint">在超时窗口内达到失败次数会触发复测，不会直接切换节点。</p>
        <TextField label="预期状态码" required pattern="[1-5][0-9]{2}|[*]" value={value.expectedStatus} onChange={(expectedStatus) => update({ expectedStatus })} hint="填写地址正常返回的状态码（如 204），或用 * 接受任意状态码。" />
        <Checkbox checked={value.lazy} onChange={(lazy) => update({ lazy })}>按需测速：最近未使用时跳过定时检查</Checkbox>
      </>}
    </div>
  )
}
