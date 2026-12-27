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

脚本先检查 `patches/` 中恰好有 `0001-ledger.patch`、`0002-trackers.patch`、`0003-epochs.patch`、`0004-route.patch` 四份 `.patch` 文件，缺少或多出均中止。随后在新的临时目录克隆 [Mihomo v1.19.19](https://github.com/MetaCubeX/mihomo/tree/11000dccd77625ce31a54ccbeb053a539c5a5631)，核对 `HEAD` 必须为 `11000dccd77625ce31a54ccbeb053a539c5a5631`，构建原版，再从 `0001-` 开始按连续编号逐份 `git apply --check`、`git apply`，构建实验版。任一步失败即退出，临时源码自动清理。成功时写入 `OUT/original`、`OUT/patched`；未指定 `OUT` 时在 `$W` 内新建输出目录。两版均用 `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags with_gvisor -trimpath`，仅 `-ldflags -X` 的 `constant.Version` 值分别为 `v1.19.19`、`v1.19.19-minute-stats`。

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

`verify` 在二进制旁新建临时目录，以随机密钥、`MIHOMO_MINUTE_STATS=1` 和合成配置启动子进程。控制器、静态 TCP/UDP 隧道及目标都在 `127.0.0.1`，不启用 TUN、DNS、订阅或地理数据更新。`/version` 匹配后还要等到零载荷 TCP 连接被目标接受，再取基线。探测最多尝试 20 次：除了连接被拒绝，上游也可能已监听但尚未进入 `Running`，接受后直接关闭；仅在客户端读到 EOF 且重试等待期间目标没有待接连接时才重试这种情况。若转发超时、EOF 与目标到达冲突或收到意外数据则中止，以免迟到的连接错配下一个客户端。正常退出或校验抛错时回收子进程并删除临时目录。运行不会连接现有控制器。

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

启用统计后，进程内 tracker 标签池最多保留 **4,096 个不同的建连标签键**（含活跃和空闲槽），不是连接数上限，也不同于每分钟 1,024 组的额度。相同键共享槽；每个 tracker 在 `Close` 时只释放一次引用，最后一个引用释放后槽进入空闲队列，不立即删除。池满且需要新键时复用最早空闲的槽并更新槽代号；全部被占用时，新键对应的 tracker 计入 `overflow`。关闭后的迟到计数若槽未被替换仍可用原键，若槽已换代则计入 `overflow`，不会归给新占用者。

一次真实回环输出如下。行和 = 封账分钟和 = 全局增量 = 合成负载，上传 146 B、下载 172 B，无缺口。`minuteRequests` 只计分钟接口；代号仅在本次进程内有效。这不是 WAN 线速、节点账单或性能验收。

```json
{"minuteRequests": 3, "gaps": [], "epochs": {"A1": 1, "B": 2, "A2": 3}, "upload": 146, "download": 172, "groups": [5, 1]}
```

## 串行对照与判定

仍在 `lab/mihomo-minutes`，Linux 需要 `/proc`、Go 1.23.12 工具链缓存和足够的 CPU、文件描述符。负载很高，请在隔离的本地测试机上单独运行，预留约 25 分钟，不与测试、构建或别的基准并行：

```bash
python3 probe.py bench --original "$OUT/original" --patched "$OUT/patched"
```

- 按 `original → snapshot → patched`、`snapshot → patched → original`、`patched → original → snapshot` 串行，逐轮新起进程。每轮相同的 32 条双向 TCP 长连接，持续写 122 秒，覆盖至少一个完整 UTC 分钟。开始前若当前分钟已过 45 秒，等到下一分钟，给尾量封账留余地。
- 临时编译标准库助手 `load.go`（离线、独立 Go 模块），只继承预先配对的回环套接字，不自行拨号。每方向反复写 256 KiB，独立读取至 EOF，逐流核对实际读写字节且非零。Python 只做控制和核账。无采样、每 2 秒快照、每 60 秒分钟接口分别在负载期读 0、61、3 次，后两组均在第 1 秒首次读取。每次快照必须包含 32 条双向都有字节的连接。
- 逐轮输出 JSON。`seconds` 包含排空时间；`MiBps` 是实际读到的双向字节之和除以 2²⁰ 和秒数。`cpuSeconds` 是发起负载前至助手退出后 Mihomo 的 `/proc/PID/stat` 用户态与内核态 CPU 时间增量；`peakKiB` 为当时该进程自启动以来的 `VmHWM`。`bodyBytes` 只计负载期 GET 的 HTTP 响应正文，不含请求行、头部、传输帧、启动与静止核账。
- 停流后额外查一次全局累计，补丁组在第 181 秒再按游标封尾；这些不计入上述指标。仅在实际读取量与新进程全局累计逐方向相等、补丁分钟无缺口/无溢出且总数与归属检查通过后记录 `correct=true`。同轮所有活跃分钟必须只有一个 `ProbeTCP` 组，`origin` 和 `observed` 始终等于同一非零代号，出站类型为 Direct、规则为 Network（忽略大小写）。任一异常中止，不拿残缺样本判通过。
- `withinLimits` **只判定本次对照**：每组至少 3 个正确样本，补丁吞吐中位数 ≥ 无采样原版的 95%，且两组最大峰值 RSS 之差 ≤ 32 MiB，否则返回非零。还须单独验证 `verify`、定向 race 和下述高基数结果。任意项缺失或超标均停止在本地；具体测量、限制和结论见 [results.md](results.md)。

**结果版本：** `results.md` 的九轮对照和高基数表来自 `8feef6f` 的原测试脚本。后续修订未改变负载与性能计量路径，但加强了启动探测、基准归属核对和下述键集合检查。未重跑九轮，不能将原样本视为已通过新增的跨分钟代号与出站、规则断言。

## 定向 race 与高基数保留窗

从 sub-hub 工作树根目录执行。为便于加 overlay，另开一个固定版本的临时上游 clone，**不要修改** `replay.sh` 的清理逻辑。下列 `-vet=off` 仅针对 overlay：Go 1.23 的 vet 不能打开上游树中实际不存在的虚拟文件。

```bash
set -e
W="$PWD/.superpowers/sdd/2026-12-27-mihomo-minute-stats"
LAB="$PWD/lab/mihomo-minutes"
SRC=$(mktemp -d "$W/test.XXXXXXXX")
git clone --depth 1 --branch v1.19.19 https://github.com/MetaCubeX/mihomo.git "$SRC/core"
(
  cd "$SRC/core"
  test "$(git rev-parse HEAD)" = 11000dccd77625ce31a54ccbeb053a539c5a5631
  for patch in "$LAB"/patches/*.patch; do git apply --check "$patch"; git apply "$patch"; done
  export GOTOOLCHAIN=go1.23.12 GOEXPERIMENT='' GOWORK=off
  go test -race -tags with_gvisor ./tunnel/statistic ./hub/route ./tunnel ./hub/executor -run TestMinute -count=1
  MIHOMO_MINUTE_STATS=1 go test -race -tags with_gvisor ./tunnel/statistic ./hub/route -run TestMinute -count=1
  python3 -c 'import json,sys; print(json.dumps({"Replace":{"tunnel/statistic/retention_test.go":sys.argv[1]}}))' \
    "$LAB/retention_test.go" > ../overlay.json
  go test -vet=off -overlay ../overlay.json -tags with_gvisor,minute_lab ./tunnel/statistic -run '^TestMinuteRetentionLoad$' -v -count=1
)
```

`retention_test.go` 只通过 overlay 进入上游测试，不进入任一内核二进制。可控钟连续写 101 分钟，每分钟 4,096 个互不复用的 1,016 B JSON 键，逐分钟核对普通组恰好是该分钟按顺序写入的前 1,024 个不同键，并检查各组和单个 `overflow` 的方向计数。每 10 个已封账分钟、当前桶也压满时，记录一次强制 GC 后的活堆与测试进程 RSS；结合多窗数值观察是否继续随窗口增长，不能拿低基数回环的 RSS 替代。
