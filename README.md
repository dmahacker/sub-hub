# sub-hub

自己部署、单用户使用的 mihomo（Clash）订阅聚合服务。

- 可以添加多个机场，也可以添加自己的单个节点（分享链接或 Clash 格式）。机场的节点缓存在服务器上，手动或定时更新。设备拉取订阅时只读缓存，不会去连机场。
- 把机场组合成“线路”，在页面上拖动分类，决定什么流量走哪条线路。常见服务可以直接选，网站粘贴网址即可。
- 以 ACL4SSR 格式的规则库为基础，自己的改动单独保存，规则库更新后仍然有效。需要时可以叠加多层。
- 每台设备一个固定的订阅链接，以后改机场和分流都不用换。
- 可选：从 Mihomo 控制器只读采集流量，在“统计”里按时间、设备 IP、域名和实际线路等交叉查询。

它不运行代理，流量不经过它。

## 安装

需要 Go 1.27、Node.js 24 和 pnpm：

```sh
make build            # 得到 bin/subhub
make build-all        # 同时编译 amd64 和 arm64
```

第一次使用前先设置账号，再启动：

```sh
./bin/subhub set-password -data ./data
./bin/subhub serve -data ./data -listen 0.0.0.0:8080
```

默认只监听 `127.0.0.1:8080`。忘记密码时重新运行 `set-password`。

### Docker

main 分支每次更新都会构建镜像 `ghcr.io/dmahacker/sub-hub:latest`（amd64 和 arm64）。

```sh
docker run --rm -it -v subhub:/data ghcr.io/dmahacker/sub-hub set-password
docker run -d --name subhub --restart unless-stopped -p 127.0.0.1:8080:8080 -v subhub:/data ghcr.io/dmahacker/sub-hub
```

这样只有本机能访问，适合再接一个反向代理。只在家里局域网用时，把 `127.0.0.1:` 去掉即可。直接挂载宿主目录时，先把目录属主改成 1000。

## 放到公网

服务本身只提供 HTTP。放到公网时必须在前面加一个提供 HTTPS 的反向代理，保留原始的 `Host`，并把代理的地址告诉 sub-hub。以 Caddy 为例：

```
hub.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

```sh
./bin/subhub serve -data ./data -trusted-proxies 127.0.0.1
```

只有来自 `-trusted-proxies` 的 `X-Forwarded-For` 和 `X-Forwarded-Proto` 会被采用。用 Docker 时，容器看到的是 Docker 网桥的地址，例如加上 `-e SUBHUB_TRUSTED_PROXIES=172.16.0.0/12`。不设置时，登录限制会把所有访问者当成同一个地址。

## 流量统计（可选）

默认不采集。在“设置 › 流量采集”添加实例，填写名称、控制器地址（如 `wss://router.example:9090`）和密钥，测试成功后保存并启用。测试只读一帧，不入库。一个实例对应一个控制器，不用绑定订阅设备。换地址请新建实例；停用保留历史，清空只删历史，删除实例也会删除密钥。

- **权限与网络**：让 sub-hub 服务器能只读访问控制器的 `/connections`（WebSocket）、`/proxies` 和 `/rules`（GET）。不需要把控制器开放到公网。优先用证书可信的 `wss://`；`ws://` 不加密，密钥和访问记录可能被截获，仅用于可信局域网。请让服务器和控制器同步系统时间，时钟偏差和网络延迟会降低归因率。
- **怎么看用量**：约每 2 秒读取完整活跃连接列表，连接多时需要更多内网带宽。总量取全局计数差，归因取连接增量；两次采样之间结束的短连接、关闭前的尾量和计数冲突都可能留下未归因量。代理、直连与未归因之和是观测总量，不是 WAN 总量、机场账单或套餐余量。直连只包括经过 Mihomo 的 DIRECT，级联实例相加可能重复。
- **怎么看缺口**：首帧仅建立基线，断采、重连或计数回退不跨缺口补算。约每 10 秒写入已确认的数据，最近一段可能还在等待核验。覆盖率按所选实例和时间内已流逝的秒数计算，停用和未开启时段也算缺失，不代表故障率。趋势空白不是零流量。查询按浏览器本地时间，含开始、不含结束，最长 35 天。
- **识别运行中的订阅**：新成品带隐藏的 `subhub-meta-…` 策略组，标记不含密钥，不用于分流。它只是识别线索，不证明内容未经修改。升级前的旧订阅、标记丢失或无法核验的配置只能做基础统计，不按名称猜测机场和线路。客户端需自行更新订阅；sub-hub 不会控制拉取、重启或选路。Nikki 等客户端的覆写行为仍需在实际环境核对。
- **配置与运行段**：约每 15 秒检查身份，规则定期复核。时间轴记录检测边界，快速切换（如 A → B → A）可能漏掉，覆写也可能延后发现。按运行段看当时发生的流量；已确认的跨段长连接仍按原归属段和配置统计。同一配置多次运行可合并查看，不能把几个视角相加。

## 备份与恢复

数据库里有机场链接、节点密码和设备链接，都是明文，请妥善保管备份。

```sh
./bin/subhub backup -data ./data subhub-backup.db
```

也可以在设置页下载。恢复时停止服务，删除数据目录里的 `subhub.db`、`subhub.db-wal` 和 `subhub.db-shm`，把备份改名为 `subhub.db` 放进去，再启动。

上述命令和页面只备份 `subhub.db`（含订阅成品识别信息），不含流量或控制器密钥。数据目录下的 `traffic.db` 独立保存控制器设置、密钥、分钟聚合、设备 IP 与域名等敏感数据，不保存原始连接快照。默认滚动保留 35 天，每日分批清理过期统计。

如需备份统计，请先停服，单独妥善保存 `traffic.db` 及同名的 `-wal`、`-shm` 文件（如有）。恢复也须停服，整套替换，不要混用不同时间的文件。恢复后先核对控制器地址和密钥再允许连接；不要让多个进程共用一个采集库。

## 覆盖文件

规则层在“流量 › 我的规则”里管理，可以写成文件，通过链接订阅或导入。在页面上编辑的层也能导出成这种格式。

```yaml
version: 1
categories:
  - {op: add, name: 公司, target: direct}         # direct、reject、default 或 line:线路名
  - {op: set, name: 💬 Ai平台, target: line:高质量}
  - {op: disable, name: 📺 巴哈姆特}
sections:
  - op: add
    id: company                                   # 自己起的标识
    category: 公司
    rules: ["DOMAIN-SUFFIX,corp.example.com"]     # 或 url: https://…/x.list
    before: https://…/LocalAreaNetwork.list#1     # 或 after；都不写则放在兜底规则之前
  - {op: move, id: "https://…/AI.list#1", before: "https://…/Bing.list#1"}
  - {op: disable, id: "https://…/BanAD.list#1"}
rules:
  - {op: add, section: company, position: start, rule: "DOMAIN,vpn.example.com"}
  - {op: remove, section: "https://…/ProxyGFWlist.list#1", rule: "DOMAIN-KEYWORD,github"}
```

规则库里的规则段用“文件链接#第几次出现”表示。

## 开发

```sh
make test
go run ./cmd/subhub serve        # 后端
cd web && pnpm dev               # 前端，接口转发到 127.0.0.1:8080
```

设计文档在 `docs/superpowers/specs/`。只有 `internal/core` 可以引用 mihomo。

## 许可

本项目以 [GPL-3.0](LICENSE) 发布，因为它链接了同为 GPL-3.0 的 [mihomo](https://github.com/MetaCubeX/mihomo) v1.19.35。

页面上可选的服务，域名来自 [blackmatrix7/ios_rule_script](https://github.com/blackmatrix7/ios_rule_script)，由服务器在使用时下载，不随程序分发。

`internal/rules/testdata/acl4ssr` 是 [ACL4SSR](https://github.com/ACL4SSR/ACL4SSR) 的原始文件，仅用于测试，许可见该目录下的 `LICENCE`。

界面使用的 [Barlow](https://github.com/jpt/barlow) 字体随程序一起分发，许可为 SIL OFL 1.1。
