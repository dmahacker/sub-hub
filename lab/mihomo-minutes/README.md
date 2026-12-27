# Mihomo 原生分钟统计：本地实验

只保存补丁，不分发内核或替换设备文件。重放只需 Bash、Git、支持工具链选择的 Go，以及首次拉取公开上游、Go 工具链和校验依赖的网络。不要使用真实配置或订阅。二进制的运行验证只允许隔离目录、合成数据和回环流量。

## 固定版本重放

在 sub-hub 工作树根目录执行：

```bash
W="$PWD/.superpowers/sdd/2026-12-27-mihomo-minute-stats"
OUT="$W/build" lab/mihomo-minutes/replay.sh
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
