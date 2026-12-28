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

默认不采集。在登录后的“设置 › 流量采集”添加实例，选择采集模式，填写名称、控制器地址（如 `wss://router.example:9090`）和密钥。启用或切换模式前先测试连接，测试只读、不入库。每个实例只用一种模式，不会自动回退。已有实例继续使用连接快照，除非手动切换。

- **原生分钟统计（推荐）**：需要支持并启用分钟接口的内核和非空密钥。每 60 秒只读 `GET /traffic/minutes`，不轮询连接和配置。短暂断连或 sub-hub 重启后，最多补采最近 10 个已结束分钟。内核重启、超出补采窗口或时钟跳变可能留下缺口，可查看最近封账时间和缺口原因。启用或切换到原生后，从首个完整分钟开始统计，不回填此前流量。清空后首次成功同步前已封账的分钟不补采，包括清空后离线期间已封账的分钟。
- **连接快照（兼容）**：适用于不支持分钟接口的内核。通过 `/connections`（WebSocket）约每 2 秒读取完整活跃连接列表，通过 `/proxies` 和 `/rules`（GET）核验配置。连接越多，内网带宽开销越大。首帧仅建立基线，断采、重连或计数回退不跨缺口补算。总量取全局计数差，归因取连接增量；短连接、关闭前的尾量和计数冲突可能留下未归因量。
- **权限与隐私**：只需让 sub-hub 服务器能访问所选模式的接口，不要把控制器开放到公网。两端请同步系统时间。优先用证书可信的 `wss://`（原生模式对应 HTTPS）；`ws://` 不加密，密钥和访问记录可能被截获，仅用于可信局域网。密钥只在设置页填写，编辑时留空沿用已存密钥。统计库含密钥、设备 IP 和域名，不在订阅备份中。
- **实例与历史**：一个实例对应一个控制器，不用绑定订阅设备。换地址请新建实例；停用保留历史，清空只删历史，删除实例也会删除密钥。查询按浏览器本地时间，含开始、不含结束，最长 35 天。
- **用量与缺口**：代理、直连与未归因之和是观测总量，不是 WAN 总量、机场账单或套餐余量。直连只包括经过 Mihomo 的 DIRECT，级联实例相加可能重复。未归因是已记录但无法确定出站的流量；趋势空白表示没有覆盖，不是零流量。覆盖率按所选实例和时间内已流逝的秒数计算，停用和未开启时段也算缺失，不代表故障率。
- **订阅识别**：新成品带隐藏的 `subhub-meta-…` 策略组，标记不含密钥，不用于分流。原生模式的“路径已核验”只确认观测到的路径，不代表完整配置一致或没有覆写。旧订阅、标记丢失或无法核验的路径只能做基础统计，不按名称猜测机场和线路。客户端需自行更新订阅；sub-hub 不会控制拉取、重启或选路。
- **配置与运行段**：原生时间轴只记录有流量证据的分钟，同一分钟可有多个运行段。快照约每 15 秒检查身份，快速切换可能漏掉，覆写也可能延后发现。两者都不是精确切换时刻。按运行段看当时发生的流量；已确认的跨段长连接仍按原归属段和配置统计。同一配置多次运行可合并查看，不能把几个视角相加。

## 版本历史与 AI 分流（可选）

在设置里可以比较最近 20 个配置版本。**单次撤销**尝试只反向应用目标版本相对父版的改动，父版过期或后续编辑冲突时不能强行覆盖。**整版回滚**用旧配置再发布一版。两者都不会回滚机场缓存、上游文件、统计或密钥。先处理未发布的草稿，再确认撤销、回滚或 AI 提案。

1. 先发布能正常使用的配置。在 AI 工作台选择使用 AI 层的设备，创建后按普通草稿发布。AI 层不可直接编辑，可从设备取消勾选。共享层的变更会影响所有启用它的订阅设备。
2. 内置模型与 MCP 默认均关闭，可以只启用一种。内置模型填写 OpenAI Compatible API 前缀（例如 `https://model.example/v1`），选支持 Chat Completions 工具调用的模型。按需选择统计实例、订阅设备和回看天数（默认 7，最多 35）。整实例授权会包含无法归属到设备的流量。模型和外部客户端能看到完整域名与策略，请勿在名称、策略或对话中填写密钥。
3. 请 AI 推断策略，核对全局要求与每条线路的用途后确认；也可手写。通过对话、手动分析或指定时区的定时任务生成待审提案。没有流量时只能做静态分析。拒绝反馈不会自动成为长期策略。

   「AI 分流诊断 → 已发布规则」按当前发布版本列出专用层的规则、匹配范围、线路和启用设备，可搜索、筛选并查看仍保留的原提案与效果。普通看板不显示 AI 分类；网站查询、匹配顺序仍包含 AI 规则，可在匹配顺序展开非后缀规则，复制为独立人工覆盖。设备启停仍在设备管理中操作。
4. 核对原始规则 Diff、可能影响的设备与历史流量模拟，选择要接受的变更再发布。手写规则和动态域名规则需单独批准，动态规则还要明确确认未来主机范围。不自动调整节点、兜底或拦截。未核验、依赖 IP/GEO 等条件的匹配不能当作确定节省量。配置或缓存变化后需重新预览。**模型、定时任务和 MCP 都不能自行批准或发布。**

运行中可在诊断卡片展开「运行步骤」，查看模型与工具的状态、耗时、脱敏摘要及服务商报告的 Token 用量。历史任务没有记录的步骤和用量无法补回。内置分析每次最多调用 24 次工具；参数错误等可纠正问题最多反馈给模型 3 次，不自动重放写操作。失败后可确认「重新运行」，使用当前模型和授权新建任务，可能产生额外费用。旧的关联对话或提案超出授权时，请改为发起新分析。
5. 发布不等于客户端已采用。查看生成状态、拉取和后续实际路径；没有足够证据时效果仍待观察。

外部 Agent 使用 Streamable HTTP 接入 `https://hub.example.com/mcp`，在 AI 工作台创建独立令牌，选择只读或允许提案，并限定范围。客户端设置 `Authorization: Bearer <令牌>`，不用网页登录凭据。令牌只显示一次，丢失请撤销重建。远程必须使用 HTTPS，并按上文配置可信反向代理；本机回环直连允许 HTTP。工具包括 `get_routing`、`query_traffic`、`explain_route`、`list_versions`、`simulate_changes`，有提交权限时另有 `suggest_policy`、`propose_changes`。

外部 Agent 先用 `get_routing` 检查已发布配置和设备授权，再调用 `simulate_changes`。`propose_changes` 使用相同的 `changes` 数组，另必填 `title`、`reason`、`risk`。AI 层的 `set` 需要 `domain` 和 `line`（已有线路 ID 或 `direct`），`remove` 使用原匹配条件，不传 `line`。省略 `match` 和 `pattern` 仍是精确域名；`manual_*` 不接受这两个字段。

动态变更每次只传一项，`domain` 是明确的 ASCII 父域（可用 punycode，不能是裸公共后缀）。`match: "suffix"` 包括父域和所有子域，不传 `pattern`。`match: "keyword"` 或 `"regex"` 必须提供 `pattern`，只匹配父域左侧的完整相对主机名，不含父域本身。关键词是小写字母、数字、连字符组成的字面子串；受限正则做全匹配，支持转义点、简单字符类、单字符重复及固定字面分支，不写锚点或父域。示例模拟参数：

```json
{"changes":[{"action":"set","match":"regex","domain":"xn--ngstr-lra8j.com","pattern":"r+[0-9]+(---|\\.)sn-2x3[a-z0-9-]*","line":"direct"}]}
```

改向和删除要复用同一 `match`、规范化父域和模式；换范围是另一条规则。`matchedDomains` 仅表示样本中观测到的不同匹配主机数；看 `truncated`、`shadowed`、`uncertain` 和 `conflicts` 核对截断、遮挡、不确定性与优先级。没有样本时仍可核对静态差异。动态提案返回 `manual: true`；只有管理端可凭预览 `stamp` 走 `approve-manual` 并传 `confirmDynamic: true` 发布，原精确及手写审批无需此字段。

`set` 可为每项变更提供 `name`（如 `Google Play 下载`，最多 40 个字符）。名称经审批后随规则及版本来源保留，不会因清除分析而删除，请勿包含凭据或流量证据。未命名的旧规则优先显示可用的提案标题，否则显示域名。历史版本不完整时不推测来源或原线路。

模拟或提交失败时，查看 MCP `isError: true` 返回的文本前缀：

- `AI_LAYER_DISABLED`：`set` / `remove` 需要目标设备 `ai: true`。请为设备启用 AI 专用层并发布草稿，令牌须覆盖该层所有设备。
- `MANUAL_CHANGE_REQUIRES_SINGLE`：人工规则和覆盖人工规则的精确域名例外都要逐条模拟、提交、审批。每次 `changes` 只传一项。
- `INVALID_DYNAMIC_PATTERN`：检查父域、匹配类型和模式，动态匹配仅适用于 `set` / `remove`。
- `DYNAMIC_CHANGE_REQUIRES_SINGLE`：动态变更不能混批，须单条模拟、提交和审批。
- `DYNAMIC_CHANGE_UNAVAILABLE`：检查共享授权、Mihomo 输出、目标线路及规则身份。所有启用设备都须有同一非 AI 来源、同一段的显式线路或直连 `DOMAIN-SUFFIX` 覆盖该父域，不能跨越潜在拦截。
- `POLICY_NOT_CONFIRMED`：策略未确认（`policy.version` 为 0）或已不适用。请在 AI 工作台确认覆盖当前全部线路的策略，再提交提案。模拟不要求确认策略。
## 备份与恢复

数据库里有明文机场链接、节点密码、设备链接和已保存的模型 API Key。配置备份还可能包含策略、对话及提案中的域名和分析摘要；请妥善保管。分析记录默认保留 35 天。清除本地分析不会删除已发布的规则、已有备份或已经发给模型的数据。恢复旧备份后请重新核对 MCP 令牌、定时任务和授权范围。

```sh
./bin/subhub backup -data ./data subhub-backup.db
```

也可以在设置页下载。恢复时停止服务，删除数据目录里的 `subhub.db`、`subhub.db-wal` 和 `subhub.db-shm`，把备份改名为 `subhub.db` 放进去，再启动。

上述命令和页面只备份 `subhub.db`（含订阅成品识别信息与 AI 记录），不含统计库及控制器密钥。数据目录下的 `traffic.db` 独立保存控制器设置、密钥、分钟聚合、设备 IP 与域名等敏感数据，不保存原始连接快照。默认滚动保留 35 天，每日分批清理过期统计。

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
