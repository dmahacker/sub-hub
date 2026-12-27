# Mihomo 原生分钟统计本地验证实现计划

> **面向 AI 代理的工作者：** 必需子技能：使用 subagent-driven-development（推荐）或 executing-plans 逐任务实现此计划。步骤使用复选框（`- [ ]`）语法来跟踪进度。

**目标：** 用每 60 秒一次的读取，在本机证明原生分钟计数的正确性和资源代价。

**架构：** 在 Mihomo 自身已有全局计数点同步记入有界分钟桶，通过鉴权控制器读取已封账的分钟。独立测试客户端模拟 sub-hub，正式采集器、UI 和实机切换不在本计划内。

**技术栈：** Go、linux/amd64、with_gvisor、git 补丁、Python 3 标准库、Linux /proc。

**规格：** [已确认的本地验证设计](../specs/2026-12-27-mihomo-minute-stats-design.md)。

## 全局约束

- 只在 `.worktree/nikki-minute-stats` 和其下忽略的临时工作目录操作；不访问 gate、home、真实订阅或业务，不上传二进制、不推送。只从公开上游取固定源码及校验过的 Go 依赖，运行时仅允许回环测试流量。不得复用个人配置目录。
- `lab/mihomo-minutes/` 下交付 `replay.sh`、`patches/0001-*.patch` 到 `0004-*.patch`、`probe.py`、`test_probe.py`、`README.md` 和 `results.md`。下文 Go 路径相对临时 Mihomo 工作树。上游固定 v1.19.19 `11000dccd77625ce31a54ccbeb053a539c5a5631`。每个 Go 任务在临时树中提交并用 `git format-patch -1` 导出增量，主项目仅提交补丁及本地工具。补丁按序可独立重放，禁止 vendoring 整个仓库。
- `MIHOMO_MINUTE_STATS=1` 为进程启动时唯一显式开关，默认关闭；不改变上游配置格式、全局计数、原有 API 或转发结果。分钟按 UTC、上传和下载分开。只保存规格允许的聚合字段，不记录请求、URL、密钥和原始连接历史。
- 任务 1 → 2 → 3；4 只依赖 1，可和 2/3 并行（分开临时树，最终按编号重放）；5 的客户端可按下述协议先做模拟测试，二进制验证依赖 1–4；6 最后执行。不得并行跑性能基准。

## 审查重点（Review Focus）

1. 长连接最后一次写与封账并发：旧页不可变，增量只在一个桶出现（任务 1、2）。
2. 初始 peek、快速复制、重复关闭与内部连接：不漏算、不翻倍（任务 2）。
3. A→B→A 发生在同一次读取之间，旧连接及重载中的拨号不能误归新配置（任务 3）。
4. 无密钥的 Unix/pipe 路由、超大标签和慢读者不能泄露历史或拖住转发（任务 1、4）。
5. 进程重启、时钟回拨或分页中途过期不能用旧游标跳过新数据、伪造覆盖或重复导入（任务 1、4、5）。

### 任务 1：有界聚合与可重放构建

**文件：** `replay.sh`、`README.md`、`tunnel/statistic/minutes.go`、`minutes_test.go`（同目录）。

- [ ] 先用干净的固定提交核对 `git rev-parse HEAD`；运行 `go test -tags with_gvisor ./tunnel/statistic ./hub/route -run '^$'` 和 `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags with_gvisor -trimpath -o "$OUT/original" .`，记录工具链及基线。失败先定位构建约束，不能升级上游替代。
- [ ] 写 `TestMinuteSeal`（59 秒写 3 B、下一分钟写 5 B，旧页始终 3 B）、`TestMinuteLimits`（1025 个不同键、1025 B 标签、空分钟、11 分钟淘汰）、`TestMinuteClockJump`（跳进和回拨保留已计字节、缺口可见）、`TestMinuteConcurrent`（并发封账与读写，汇总等于输入）。运行 `go test -tags with_gvisor ./tunnel/statistic -run TestMinute`，先确认缺失符号导致失败。
- [ ] 实现 `NewLedger(now func() time.Time) *Ledger`、`(*Ledger).Add(labels string, observed uint64, up, down int64)`、`(*Ledger).Page(process string, after uint64) (Page, error)`。`Page` 按任务 4 定义；`labels` 为不可变、已校验的 JSON 维度对象（含原代号），连同独立数值 `observed` 组合成键，合计最大 1 KiB。计数点不编码 JSON。分片有界，最多 1,024 个普通组，另设固定溢出及不安全原因行。新分钟在写入及读取时惰性轮换；跨过多个分钟最多构造保留窗，按单调钟和墙钟差识别跳时，序号不倒退，首末残段只报真实覆盖。保留已封账 10 分钟加当前；分页快照不得引用可变行。进程级开关关闭时不建账本。
- [ ] `go test -race -tags with_gvisor ./tunnel/statistic -run TestMinute -count=10` 通过。`replay.sh` 在新临时目录验证上游 SHA，按序 `git apply --check` 后应用每份补丁，使用相同参数构建原版及带版本后缀的实验版，任一失败停止。导出 `0001-ledger.patch`，提交 `feat: bound and seal native minute counters`。

### 任务 2：接入所有全局计数路径

**文件：** `tunnel/statistic/tracker.go`、`minute_labels.go`、`minute_tracker_test.go`。

- [ ] `TestMinuteTrackerParity` 用假连接覆盖 TCP 初始 peek、Read/Write、ReadBuffer/WriteBuffer、UnwrapReader/Writer 和 UDP 初值、ReadFrom、WaitReadFrom、WriteTo；含部分成功伴错误、重复 Close、并发末次读写、`pushToManager=false`。逐方向断言 `rows == sealed totals == manager.Total() 增量`，并检查普通连接未落入兜底。`TestMinuteLabels` 验证 URL、路径、异常域名和敏感链名不导出；合法 DIRECT 不因后续标签异常变代理。运行 `go test -tags with_gvisor ./tunnel/statistic -run 'TestMinute(Tracker|Labels)'` 观察红灯。
- [ ] 在构造时初始化限长的维度句柄，先取得规则及链再计初值；复用 `internal/stats/labels.go` 校验语义而非依赖 sub-hub 模块。所有原全局增量在同一分支恰好喂一次账本，Close 不再计数；排除内部 tracker。用有限的活跃标签预算和兜底句柄，释放不得破坏晚到写；不在每次读写中序列化、遍历连接或持有配置引用。
- [ ] `go test -race -tags with_gvisor ./tunnel/statistic -run TestMinute -count=10` 通过，检查无上游 API 破坏，导出 `0002-trackers.patch`，提交 `feat: account at Mihomo tracker byte updates`。

### 任务 3：保留建立时与观测时的配置证据

**文件：** `hub/executor/executor.go`、`tunnel/tunnel.go`、`tunnel/statistic/{tracker,minute_epoch,minute_epoch_test}.go`。

- [ ] `TestMinuteEpochABA`：旧 A 连接在 B 生效时传 7 B，断言 `origin=A1, observed=B`；B 新连接、再次加载 A2 产生不同代号。`TestMinuteEpochUncertain`：决策与建连跨重载、无标记、伪标记、动态节点、同名换协议均不得冒认旧来源。先运行 `go test -tags with_gvisor ./tunnel/statistic -run TestMinuteEpoch` 确认失败。
- [ ] `ApplyConfig` 在变更开始和完成时发布不可变代号，未完成的配置不视为稳定；两处 `resolveMetadata` 之前取代号，建 tracker 时复核，保留旧构造入口供内部调用。维度记录 `origin`、`observed`、安全标记、终端类型和实际策略链成员关系；不稳定证据留未知，不保留整张配置表。内核不推断机场；UDP 只报告 tracker 级目标。
- [ ] `go test -race -tags with_gvisor ./tunnel/statistic ./tunnel ./hub/executor -run TestMinute` 通过，导出 `0003-epochs.patch`，提交 `feat: distinguish route origin from observation epoch`。

### 任务 4：鉴权只读分页接口

**文件：** `hub/route/{server,minutes,minutes_test}.go`。

- [ ] `TestMinuteRoute` 覆盖已启用且 Bearer 正确、无/错凭据、无 secret、功能关闭、非 GET、非法游标、原 `/traffic` 和 `/connections`。`TestMinutePaging` 验证 3 分钟分成 2+1，重放相同页不清零、响应不超过 4 MiB，慢读不阻塞记账。先运行 `go test -tags with_gvisor ./hub/route -run TestMinute`，确认未注册路由无法返回有效页。
- [ ] 仅在 `router` 既有认证组且 `secret != ""` 且开关开启时注册 `GET /traffic/minutes`；不接受 Upgrade 或 URL token，设置 `Cache-Control: no-store`。首读无参数，续读 `?process=<id>&after=<seq>`。响应 `Page{version:1, process, earliest, latest, gap, more, minutes}`；每分钟 `{seq, from, to, coveredMs, upload, download, rows}`，UTC RFC3339Nano，行 `{labels, observed, reason, upload, download}`，`labels` 含 `origin,marker,sourceIP,host,rule,rulePayload,chain,terminalType` 及链关系证据。序号从 1 开始，空窗上下界为 0；gap 取空串、`restart`、`expired` 或 `clock`，进程变化与过期从最早可用页开始，未来同进程游标返回 400。每页至多 2 个完整封账桶，按整桶缩页，绝不截断。读端并发及缓冲限额，繁忙显式返回 503。
- [ ] `go test -race -tags with_gvisor ./hub/route ./tunnel/statistic -run TestMinute` 通过，导出 `0004-route.patch`，提交 `feat: expose sealed minutes on authenticated controllers`。

### 任务 5：回环用户流量与补采验证

**文件：** `probe.py`、`test_probe.py`、`README.md`。以下命令在 `lab/mihomo-minutes` 下执行。

- [ ] `python3 -m unittest -v test_probe`：先写 `test_replay_restart_expiry`、`test_failed_page_keeps_cursor`、`test_partial_coverage`，验证去重键 `(process,seq)`，校验两方向总和与行、序号和时间，坏页整体拒绝，断点保持不动。先确认失败。
- [ ] 实现 `probe.py verify --binary PATH` 和模拟读取器。独立临时目录、随机临时密钥、回环控制器及合成 TCP/UDP 目标，不启用 TUN、DNS 劫持、外部订阅或资源下载。用两次相隔 60 秒拉取间已关闭的短连接、跨真实 UTC 分钟的长连接和一次 A→B→A 热加载验证；以静止时全局增量核账，排除未封账部分。补测三分钟离线及过窗、重启和跳钟（允许可控时钟）。任何失败都关闭子进程、清理临时数据，不输出凭据。
- [ ] 在 `lab/mihomo-minutes` 下把 `OUT` 导出为忽略目录内全新的绝对路径，执行 `bash replay.sh`；复跑 unittest 及 `python3 probe.py verify --binary "$OUT/patched"`，报告分方向守恒、明细归属、实际拉取次数和缺口；提交 `test: replay native minutes against loopback traffic`。

### 任务 6：对照测试与判定

**文件：** `probe.py`、`test_probe.py`、`results.md`、`README.md`。

- [ ] `test_thresholds` 先红：同负载原版吞吐 100、实验版 95 允许，94 不允许；额外 RSS 32 MiB 允许，超过或样本不足不允许。缺少正确性证据一律不能判通过。
- [ ] 实现 `python3 probe.py bench --original "$OUT/original" --patched "$OUT/patched"`。同机、同工具链、同连接负载，轮换顺序串行测原版无读取、原版每 2 秒 `/connections` 快照、补丁版每 60 秒读取。每组至少 3 轮，每轮跨完整分钟；报告各轮 CPU 时间、峰值 RSS、吞吐和控制面应用层字节。以无读取原版为参照计算吞吐中位数退化和最大峰值差。另用可控钟压满多个保留窗验证高基数稳定性，不能用低基数结果代替。
- [ ] 重跑 unittest、定向 race、全新重放、verify 和 bench；在 sub-hub 工作树跑 `go test ./...`、`git diff --check`。记录原始数值、命令、环境、未测项和限制；超标或未验证即停在本地。提交 `test: report native minute accounting costs and limits`，独立审查补丁、验证脚本及结论，不执行任何实机切换。
