import { useState, type ReactNode } from 'react'
import { Link } from 'react-router'
import { api, queries, refresh, useAction, useHistory } from '../lib/data'
import { ago, fullTime } from '../lib/format'
import { toast } from '../lib/toast'
import type { Version } from '../lib/types'
import { Button, FormDialog, PageHeader, TextField } from '../ui'

export function Block({ title, hint, children }: { title: string; hint?: ReactNode; children: ReactNode }) {
  return (
    <section className="block">
      <div><h2>{title}</h2>{hint && <p>{hint}</p>}</div>
      <div className="stack" style={{ justifyItems: 'start' }}>{children}</div>
    </section>
  )
}

export function SettingsPage() {
  return (
    <>
      <PageHeader title="设置" />
      <Password />
      <Block title="流量采集" hint="连接 Mihomo 控制器，选择原生分钟统计或连接快照。统计库会保存控制器密钥、域名和设备 IP。">
        <Link className="button" to="/settings/collectors">管理采集实例</Link>
      </Block>
      <Block title="备份" hint="里面有机场链接和节点密码，请妥善保管。不含流量统计和控制器密钥。">
        <a className="button" href="/api/backup" download>下载备份</a>
      </Block>
      <History />
      <Block title="高级" hint="测速、下载代理、国家和地区数据。">
        <Link className="button" to="/settings/advanced">打开高级设置</Link>
      </Block>
    </>
  )
}

function History() {
  const history = useHistory()
  const [chosen, setChosen] = useState<Version | null>(null)
  const [rollback] = useAction(async () => {
    await api('POST', `/history/${chosen?.version}`)
    await queries.invalidateQueries({ queryKey: ['draft'] })
    refresh()
    toast({ text: '已恢复并重新发布' })
  })
  return (
    <Block title="发布历史" hint="改坏了可以退回以前的配置。保留最近 20 次，机场的节点不受影响。">
      {history.data?.length ? (
        <ul className="pairs scroll" style={{ width: '100%' }}>
          {history.data.map((v, i) => (
            <li key={v.version}>
              <span title={fullTime(v.at)}>{ago(v.at)}</span><span className="muted">第 {v.version} 次</span>
              {i === 0 ? <span className="tag accent">正在使用</span> : <Button kind="quiet" onClick={() => setChosen(v)}>恢复</Button>}
            </li>
          ))}
        </ul>
      ) : <p className="muted">还没有发布过。</p>}
      {chosen && <FormDialog title={`恢复到第 ${chosen.version} 次发布？`} submit="恢复并发布" onClose={() => setChosen(null)} onSubmit={rollback} description="会立即影响所有设备的订阅，未发布的改动会丢失。" />}
    </Block>
  )
}

function Password() {
  const [current, setCurrent] = useState('')
  const [next, setNext] = useState('')
  const [save, busy] = useAction(async () => {
    await api('POST', '/password', { current, next })
    setCurrent('')
    setNext('')
    toast({ text: '密码已修改，其他地方的登录已失效' })
  })
  return (
    <Block title="修改密码">
      <form className="stack" style={{ width: '100%', justifyItems: 'start' }} onSubmit={(e) => { e.preventDefault(); void save() }}>
        <div className="fields" style={{ width: '100%' }}>
          <TextField label="当前密码" type="password" autoComplete="current-password" required value={current} onChange={setCurrent} />
          <TextField label="新密码" type="password" autoComplete="new-password" required minLength={10} value={next} onChange={setNext} hint="至少 10 个字符。" />
        </div>
        <Button type="submit" busy={busy}>修改</Button>
      </form>
    </Block>
  )
}
