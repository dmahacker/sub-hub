import { useState, type ReactNode } from 'react'
import { Link } from 'react-router'
import { api, useAction } from '../lib/data'
import { toast } from '../lib/toast'
import { Button, PageHeader, TextField } from '../ui'
import { History } from './history'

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
      <Block title="备份" hint="含机场链接、节点密码、模型配置与密钥、提案域名和分析摘要，请妥善保管。不含流量统计和控制器密钥。">
        <a className="button" href="/api/backup" download>下载备份</a>
      </Block>
      <Block title="发布历史" hint="保留最近 20 版。撤销只恢复一次发布涉及的内容；整版回滚恢复整个配置。两者都会生成新版本。">
        <History />
      </Block>
      <Block title="高级" hint="测速、下载代理、国家和地区数据。">
        <Link className="button" to="/settings/advanced">打开高级设置</Link>
      </Block>
    </>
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
