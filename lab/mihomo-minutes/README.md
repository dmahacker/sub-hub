# Mihomo 原生分钟统计：本地实验

只保存补丁，不分发内核或替换设备文件。重放只需 Bash、Git、支持工具链选择的 Go，以及首次拉取公开上游、Go 工具链和校验依赖的网络。不要使用真实配置或订阅。二进制的运行验证只允许隔离目录、合成数据和回环流量。

## 固定版本重放

在 sub-hub 工作树根目录执行：

```bash
W="$PWD/.superpowers/sdd/2026-12-27-mihomo-minute-stats"
mkdir -p "$W"
export OUT="$(mktemp -d "$W/build.XXXXXXXX")"
bash lab/mihomo-minutes/replay.sh
```

脚本在新的临时目录克隆 [Mihomo v1.19.19](https://github.com/MetaCubeX/mihomo/tree/11000dccd77625ce31a54ccbeb053a539c5a5631)，核对 `HEAD` 必须为 `11000dccd77625ce31a54ccbeb053a539c5a5631`，构建原版，再从 `0001-` 开始按连续编号逐份 `git apply --check`、`git apply`，构建实验版。任一步失败即退出，临时源码自动清理。成功时写入 `OUT/original`、`OUT/patched`；未指定 `OUT` 时在 `$W` 内新建输出目录。两版均用 `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags with_gvisor -trimpath`，仅 `-ldflags -X` 的 `constant.Version` 值分别为 `v1.19.19`、`v1.19.19-minute-stats`。

已核对的干净上游基线为 `go version go1.23.12 linux/amd64`。脚本通过 `GOTOOLCHAIN=go1.23.12 GOEXPERIMENT='' GOWORK=off` 固定上游构建环境，不沿用宿主新版 Go 的实验选项。以下命令在无补丁的固定提交上通过（`OUT` 为预先创建的绝对路径）；两包均无测试文件，构建成功。不要在 sub-hub 根模块使用这个旧工具链。

```bash
export GOTOOLCHAIN=go1.23.12 GOEXPERIMENT='' GOWORK=off
go test -tags with_gvisor ./tunnel/statistic ./hub/route -run '^$'
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags with_gvisor -trimpath -o "$OUT/original" .
```

## 0001：分钟账本

仅在进程启动时 `MIHOMO_MINUTE_STATS=1` 创建 `statistic.DefaultLedger`，否则为 `nil`。此补丁只定义账本，不接入流量或注册接口。在已应用补丁的上游目录、沿用上述工具链执行：

```bash
go test -race -tags with_gvisor ./tunnel/statistic -run TestMinute -count=10
```

- 16 个分片按键同步，单个 UTC 分钟合计最多 1,024 个普通组。键为建连时校验好的 JSON 对象字符串（含 `origin`，最多 1,016 B）和计数时 `observed`（8 B）；代号为 `uint64`，0 表示未知。空字符串表示不安全维度，计入 `unsafe`；超长或超组数计入 `overflow`。这两项都不保留原维度，输出 `labels={}`、`observed=0`。
- 读写均可轮换，封账等待在途写入结束，不扫描分组。保留最近 10 个已封账桶及当前桶，长时间无流量按序号跳过已过期部分。读端在锁外复制、排序，每页最多两个已封账桶；重放不会清零。起始残分钟和跳时残段以实际覆盖计算 `coveredMs`。
- 使用 Go `time.Now` 的单调读数比较墙钟进度，差值超过 1 ms 或回到当前桶起点之前视为跳时。保留旧段字节，结束时刻按单调经过时间推算、最多到原分钟边界；以新墙钟另起一段，两段均标记 `gap=clock`，中间不补假零。只能在下次观察时发现跳时，无法重建未观察时段内的精确跳变时刻。重启或过期的页级缺口优先，分钟级标记仍保留。

## 0002–0004：回环验证与模拟补采

在 Linux/amd64 上沿用上面的 `OUT`，从工作树根目录执行（Python 3 标准库，实测 3.14.8）。只使用自己按固定版本重放得到的二进制。实际验证约需 2 至 3 分钟，请勿调整系统时钟。

```bash
cd lab/mihomo-minutes
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest -v test_probe
python3 probe.py verify --binary "$OUT/patched"
```

`verify` 在二进制旁新建临时目录，以随机密钥、`MIHOMO_MINUTE_STATS=1` 和合成配置启动子进程。控制器、静态 TCP/UDP 隧道及目标都在 `127.0.0.1`，不启用 TUN、DNS、订阅或地理数据更新。`/version` 可用后还要等到零载荷 TCP 连接被目标接受，再取基线。正常退出或校验抛错时回收子进程并删除临时目录。运行不会连接现有控制器。

读取器使用控制器的 Bearer 鉴权。首次 `GET /traffic/minutes` 不带参数；后续使用 `?process=<进程 ID>&after=<最后已收序号>`（空窗为 0）。每页最多 2 个完整封账桶、4 MiB；`more=true` 时继续取页。按 `(process, seq)` 去重，验证 UTC 覆盖、顺序、同进程 `latest` 不回退及每桶的分方向行和，再一次性接收整页。坏页或 HTTP 错误不推进该页断点。`restart`、`expired`、`clock` 标示缺口，不填假零。单测使用模拟响应覆盖三分钟离线（2+1 页）、过窗、重启、跳钟和重放；这些不是实机故障注入，断点也不持久化。

### 本地实测：每 60 秒一次分钟读取

两次 `/connections` 分别用于静止时的全局累计基线和终值。分钟接口在约 0、60、120 秒各读取一次，不轮询活跃连接。前两次之间用两次 `PUT /configs` 完成 A→B→A 热加载，短 TCP 和 UDP 客户端均在第二次拉取前关闭。第二次必须已读到首个活跃 UTC 分钟的 103/125 B；之后同一条长 TCP 再传输 43/47 B，等第三次拉取封账后再核账。下表是通过逐行断言核对的结果，单位为 B。

| 活跃分钟 | 连接 / 策略组 | 上传 / 下载 | origin / observed | 原标记 |
| --- | --- | ---: | --- | --- |
| 1 | 长 TCP / ProbeTCP | 11 / 13 | A1 / A1 | A |
| 1 | 同一长 TCP / ProbeTCP | 7 / 17 | A1 / B | A |
| 1 | 短 TCP / ProbeTCP | 19 / 23 | B / B | B |
| 1 | UDP / ProbeUDP | 29 / 31 | B / B | B |
| 1 | 新短 TCP / ProbeTCP | 37 / 41 | A2 / A2 | A |
| 2 | 同一长 TCP / ProbeTCP | 43 / 47 | A1 / A2 | A |

`labels.origin` 为建立时的配置代号，行的 `observed` 为计数时代号，都是无符号整数，0 表示未知。`labels.marker` 是去掉 `subhub-meta-` 的 32 位小写十六进制 ID；A1、A2 共用标记 A，但代号不同。`chain` 是 `["DIRECT", 策略组]`，`terminalType` 为 `Direct`，`groupTypes` 为 `["Selector"]`，与 `chain[1:]` 一一对应并证明各静态组包含前一项。证据不足时不从当前配置倒推来源。

一次真实回环输出如下。行和 = 封账分钟和 = 全局增量 = 合成负载，上传 146 B、下载 172 B，无缺口。`minuteRequests` 只计分钟接口；代号仅在本次进程内有效。这不是 WAN 线速、节点账单或性能验收。

```json
{"minuteRequests": 3, "gaps": [], "epochs": {"A1": 1, "B": 2, "A2": 3}, "upload": 146, "download": 172, "groups": [5, 1]}
```
