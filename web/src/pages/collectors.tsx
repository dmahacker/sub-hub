import { useQuery } from '@tanstack/react-query'
import { ArrowLeft, Plus } from 'lucide-react'
import { useState } from 'react'
import { Link } from 'react-router'
import { api, queries, useAction } from '../lib/data'
import { bytes, fullTime } from '../lib/format'
import {
  collectorBodies, collectorMode, collectorRequirements, controllerAddress, identityNames, modeNames, statusNames,
  type CollectorMode, type Collectors, type Instance,
} from '../lib/stats'
import { toast } from '../lib/toast'
import { Button, Checkbox, Dot, FormDialog, Loading, Notice, PageHeader, SelectField, TextField } from '../ui'

const path = '/stats/instances'
const endpoint = (instance: Instance) => `${path}/${encodeURIComponent(instance.id)}`
const time = (at?: string | null) => fullTime(at ?? undefined) || '暂无'

export function useCollectors() {
  return useQuery({ queryKey: ['collectors'], queryFn: () => api<Collectors>('GET', path), refetchInterval: 10000 })
}

async function saved(text: string) {
  queries.removeQueries({ queryKey: ['stats'] })
  await queries.invalidateQueries({ queryKey: ['collectors'] })
  toast({ text })
}

export function CollectorsPage() {
  const list = useCollectors()
  const [adding, setAdding] = useState(false)
  return (
    <>
      <p><Link className="back" to="/settings"><ArrowLeft size={15} aria-hidden />设置</Link></p>
      <PageHeader title="流量采集" actions={list.data && <>
        <Link className="button" to="/stats">查看统计</Link>
        <Button kind="primary" onClick={() => setAdding(true)}><Plus size={16} aria-hidden />添加实例</Button>
      </>}>每个实例对应一个 Mihomo 控制器。只读采集，不会修改路由器或自动切换采集模式。请让两端同步系统时间。</PageHeader>
      <div className="stack">
        {(!list.data || list.error) && <Loading error={list.error} retry={() => void list.refetch()} />}
        {list.data && <>
          {!list.data.instances.length && <Notice>还没有实例。添加控制器并测试成功后即可启用，不需要发布订阅或重启服务。</Notice>}
          {list.data.instances.map(instance => <Collector key={instance.id} instance={instance} />)}
          <section className="stats-panel">
            <h2>统计库 · {bytes(list.data.sizeBytes)}</h2>
            <p className="muted">滚动保留 {list.data.retentionDays} 天。停用保留历史，清空历史不删除设置。</p>
            <p className="muted">traffic.db 含控制器密钥、域名和设备 IP，不在订阅备份中。请停服单独备份，恢复后先核对控制器。</p>
          </section>
        </>}
      </div>
      {adding && <CollectorForm onClose={() => setAdding(false)} />}
    </>
  )
}

function gapReason(gap: string) {
  switch (gap) {
    case 'restart': return '内核重启'
    case 'expired': return '超出补采窗口'
    case 'clock': return '时钟跳变'
    default: return '原因未知'
  }
}

export function NativeTiming({ instance }: { instance: Instance }) {
  if (instance.mode !== 'native') return null
  return <>
    <span>最近封账　{time(instance.lastSealedAt)}</span>
    {instance.lastGap && <span className="warn-text">最近缺口　{gapReason(instance.lastGap)} · {time(instance.lastGapAt)}</span>}
  </>
}

export function CollectorStatus({ instance }: { instance: Instance }) {
  const { status, identity } = instance
  const live = status === 'collecting'
  const mode = collectorMode(instance)
  return (
    <div className="fields collector-status">
      <div>
        <h3 className="inline"><Dot color={live ? 'sage' : instance.enabled ? 'ochre' : 'slate'} />{statusNames[status]} · {modeNames[mode]}</h3>
        <p>最近采样　{time(instance.lastSample)}</p>
        <p>最后入库　{time(instance.lastCommit)}</p>
        {mode === 'native' && <p className="inline"><NativeTiming instance={instance} /></p>}
        {!live && <p>可以查看已入库的历史。</p>}
      </div>
      <div>
        <h3 className="inline">{mode === 'native' ? '最近观测' : live ? '运行中订阅' : '上次识别'}<span className="tag">{identityNames[identity.state]}</span></h3>
        <p>{identity.config ? `sub-hub · ${identity.device} · ${identity.config}` : '无法确认订阅来源'}</p>
        {identity.config && <p>此版生成　{time(identity.generatedAt)}<br />最新成品　{time(identity.latestAt)}</p>}
        <p>检查时间　{time(identity.checkedAt)}</p>
        {mode === 'native' && <p className="hint">只核验观测到的路径，不代表完整配置一致。</p>}
        {identity.responseTooLarge && <Notice kind="warn">订阅识别响应超过 32 MiB 上限。{live && '基础流量仍在采集。'}</Notice>}
      </div>
    </div>
  )
}

function Collector({ instance }: { instance: Instance }) {
  const [dialog, setDialog] = useState<'edit' | 'enable' | 'clear' | 'delete' | null>(null)
  const close = () => setDialog(null)
  const [disable, busy] = useAction(async () => {
    await api('PUT', endpoint(instance), { name: instance.name, enabled: false, mode: collectorMode(instance) })
    await saved('已停用，历史仍可查询')
  })
  const [remove] = useAction(async () => {
    if (dialog === 'clear') await api('POST', `${endpoint(instance)}/clear`)
    else await api('DELETE', endpoint(instance))
    await saved(dialog === 'clear' ? '已清空历史' : '已删除实例')
  })
  return (
    <section className="stats-panel stack break">
      <div className="inline">
        <h2>{instance.name}</h2><span className="muted">{instance.address}</span>
        <span className="tag">{instance.hasSecret ? '已设置密钥' : '未设置密钥'}</span>
        {/^ws:/i.test(instance.address) && <span className="tag warn">连接未加密</span>}
      </div>
      <CollectorStatus instance={instance} />
      <div className="inline">
        <Button busy={busy} onClick={() => instance.enabled ? void disable() : setDialog('enable')}>{instance.enabled ? '停用' : '启用'}</Button>
        <Button disabled={busy} onClick={() => setDialog('edit')}>编辑与测试</Button>
        <span className="grow" />
        <Button kind="quiet" disabled={busy} onClick={() => setDialog('clear')}>清空历史</Button>
        <Button kind="danger" disabled={busy} onClick={() => setDialog('delete')}>删除实例</Button>
      </div>
      {(dialog === 'edit' || dialog === 'enable') && <CollectorForm instance={instance} enable={dialog === 'enable'} onClose={close} />}
      {dialog === 'clear' && <FormDialog danger title="清空历史？" submit="清空历史" onSubmit={remove} onClose={close}
        description={`「${instance.name}」的统计和运行记录将永久删除，实例设置、密钥和启停状态会保留。${instance.mode === 'native' ? '清空后从首个完整分钟开始，不补采之前的流量。' : ''}`} />}
      {dialog === 'delete' && <FormDialog danger title="删除实例？" submit="删除实例" onSubmit={remove} onClose={close}
        description={`将停止采集并永久删除「${instance.name}」的设置、密钥和全部统计记录。此操作无法撤销。`} />}
    </section>
  )
}

export function CollectorForm({ instance, enable, onClose }: { instance?: Instance; enable?: boolean; onClose: () => void }) {
  const [name, setName] = useState(instance?.name ?? '')
  const [address, setAddress] = useState(instance?.address ?? '')
  const [secret, setSecret] = useState('')
  const [mode, setMode] = useState(() => collectorMode(instance))
  const native = mode === 'native'
  const [enabled, setEnabled] = useState(enable || (instance?.enabled ?? true))
  const [testState, setTestState] = useState<'ready' | 'busy' | 'passed'>('ready')
  const [error, setError] = useState('')
  const testing = testState === 'busy'
  const form = { name, address, secret, enabled, mode }
  const bodies = collectorBodies(form, instance?.id)
  const { validSecret, mustTest } = collectorRequirements(form, instance)
  const resetTest = () => {
    setError('')
    setTestState('ready')
  }
  const test = async () => {
    setError('')
    setTestState('busy')
    try {
      await api('POST', `${path}/test`, bodies.test)
      setTestState('passed')
    } catch (err) {
      setError((err as Error).message)
      setTestState('ready')
    }
  }
  const [save, saving] = useAction(async () => {
    if (instance) await api('PUT', endpoint(instance), bodies.save)
    else await api('POST', path, bodies.save)
    await saved(enabled ? '已保存并启用采集' : '已保存，未启用采集')
  })
  const validAddress = !!instance || controllerAddress(address)
  const valid = validAddress && validSecret
  const testHint = native ? '只读分钟接口，不入库。' : '只读一帧，不入库。'
  return (
    <FormDialog title={!instance ? '添加实例' : enable ? '启用采集' : '编辑实例'} onClose={onClose} onSubmit={save}
      disabled={!name.trim() || !valid || testing || (mustTest && testState !== 'passed')} submit={mustTest && enabled ? '保存并启用' : '保存'}>
      <TextField label="实例名称" required value={name} onChange={setName} placeholder="家庭路由器" />
      <SelectField label="采集模式" value={mode} disabled={testing || saving}
        options={[{ value: 'native', label: '原生分钟统计（推荐）' }, { value: 'snapshot', label: '连接快照（兼容）' }]}
        onChange={v => { setMode(v as CollectorMode); resetTest() }}
        hint={native
          ? '需支持分钟接口的内核。每 60 秒读取已结束的分钟，最多补采最近 10 个已结束分钟。启用、切入或清空后，从首个完整分钟开始统计。'
          : '适用于不支持分钟接口的内核。约每 2 秒读取活跃连接，短连接可能无法归因，断采不补记。'} />
      <TextField label="控制器地址" type="url" required value={address} readOnly={!!instance} disabled={testing}
        onChange={v => { setAddress(v); resetTest() }} placeholder="wss://router.example:9090"
        hint={instance ? '地址不可修改，更换控制器请新建实例。' : '只填 ws:// 或 wss:// 加主机和端口，不含路径或密钥。'} />
      {address && !validAddress && <p className="error-text">地址需包含协议、主机和有效端口，例如 wss://router.example:9090。</p>}
      {/^ws:/i.test(address.trim()) && <Notice kind="warn">ws 不加密，密钥和访问记录可能被截获。仅在可信局域网使用，优先选 wss。</Notice>}
      <TextField label={instance?.hasSecret ? '新密钥' : '密钥'} type="password" autoComplete="new-password" value={secret} disabled={testing || saving}
        required={native && !instance?.hasSecret} onChange={v => { setSecret(v); resetTest() }}
        hint={instance?.hasSecret ? '留空沿用服务器保存的密钥。' : native ? '原生分钟统计的控制器密钥必填。' : '控制器未设置密钥时留空。'} />
      {secret && !validSecret && <p className="error-text">密钥不能只包含空格。</p>}
      <Checkbox checked={enabled} onChange={setEnabled}>启用采集</Checkbox>
      <div className="inline">
        <Button busy={testing} disabled={!valid || saving} onClick={() => void test()}>测试连接</Button>
        <span className="muted" role="status">{testState === 'passed' ? '测试成功。' : mustTest && (enabled ? '启用前请先测试连接。' : '切换模式前请先测试连接。')}{testHint}</span>
      </div>
      {error && <div role="alert"><Notice kind="error">{error}</Notice></div>}
    </FormDialog>
  )
}
