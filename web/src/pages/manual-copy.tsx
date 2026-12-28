import { useState } from 'react'
import { describeRule } from '../lib/conditions'
import { changeDraft, useView } from '../lib/data'
import { AI_LAYER, copyAIRule } from '../lib/layers'
import { canCopyAIRule } from '../lib/overlay'
import type { Config } from '../lib/types'
import { Button, Choices, FormDialog, Loading, TextField } from '../ui'
import { decode, destinations } from './editing'

export function ManualCopy({ c, section, rule }: { c: Config; section: string; rule: string }) {
  const [open, setOpen] = useState(false)
  if (!canCopyAIRule(rule)) return null
  return <>
    <Button kind="quiet" onClick={() => setOpen(true)}>复制为人工覆盖</Button>
    {open && <CopyDialog c={c} section={section} rule={rule} onClose={() => setOpen(false)} />}
  </>
}

function CopyDialog({ c, section, rule, onClose }: { c: Config; section: string; rule: string; onClose: () => void }) {
  const view = useView()
  const [name, setName] = useState(describeRule(rule).text)
  const [to, setTo] = useState('')
  const taken = view.data?.categories.some((x) => x.name === name.trim()) || c.lines.some((x) => x.name === name.trim())
  const devices = c.devices.filter((d) => d.layers?.includes(AI_LAYER)).map((d) => d.name)
  return <FormDialog title="复制为人工覆盖" onClose={onClose} submit="写入草稿" disabled={!view.data || !name.trim() || taken || !to}
    description="在 AI 规则前插入一份独立的人工规则，不删除原规则。检查顺序和影响后，按普通草稿发布。"
    onSubmit={() => changeDraft((x) => copyAIRule(x, section, rule, name.trim(), decode(to)), '已添加人工覆盖')}>
    <code className="break">{rule}</code>
    <p className="muted break">新层只为以下设备启用：{devices.join('、') || '暂无设备'}。</p>
    {view.error && <Loading error={view.error} />}
    <TextField label="新分类名称" value={name} onChange={setName} hint={taken && '请换一个没用过的名称'} />
    <Choices label="走哪里" options={destinations(c)} value={to} onChange={setTo} />
  </FormDialog>
}
