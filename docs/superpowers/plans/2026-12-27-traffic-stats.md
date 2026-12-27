# sub-hub 流量统计实现计划

> **面向 AI 代理的工作者：** 必需子技能：使用 subagent-driven-development（推荐）或 executing-plans 逐任务实现此计划。步骤使用复选框（`- [ ]`）语法来跟踪进度。

**目标：** 在同一个管理界面按时间查询 Mihomo 实际流量，能分清同一控制器反复切换过的订阅、未识别时段和跨版本连接。

**架构：** 成品身份随订阅写入主库。独立采集器将计数差值、运行段和归属结果落入 `traffic.db`；管理 API 为统计页面提供查询，采集失败不影响原服务。

**技术栈：** Go 1.27、chi、modernc SQLite、coder/websocket、React 19、TanStack Query、Vitest。

**规格：** [2026-12-27-traffic-stats-design.md](../specs/2026-12-27-traffic-stats-design.md)，执行前两份都读。

## 全局约束

- 只读运行时 API；不联动修改规则、重载客户端或接入 AI。不在真实路由器切换配置，不采集个人访问记录做 fixture。
- 2 秒快照，10 秒无有效帧断采，1–60 秒抖动退避；15 秒身份检查，5 分钟规则复核；10 秒批量写入已确认数据。UTC 分钟桶，35 天保留；查询 `[from,to)`，最多 100 行/页。
- Mihomo API 参考 v1.19.19；维持仓库依赖，仅 `internal/core` 导入 mihomo。沿用现有管理员登录和发布校验。所有操作在 `feat/traffic-stats` 工作树内。

## 审查重点（Review Focus）

1. 两台设备内容相同、同一设备只刷新节点：不串设备、不漏变更、不产生无意义的 ETag 变动（任务 1）。
2. 旧身份请求晚于新结果到达：不能把旧标签引入新的窗口（任务 3、5）。
3. 切换边界有存量连接和新连接：字节不重复、未知不猜、确认的长连接不改归属（任务 3）。
4. 清空、删除与后台提交并发：旧任务停止后没有数据复活（任务 4、5）。
5. 统计库损坏或鉴权失败：订阅照常下载，不向浏览器或日志输出凭据（任务 5、7）。

## 文件与职责

下列任务各自列出文件，路径相对工作树。新增 `internal/identity` 仅定义成品快照及标识，`internal/stats` 只依赖其只读模型，通过函数查快照，不反向依赖 service；`internal/store` 负责主库，统计库独立。新 Go 文件的测试放在同目录对应 `_test.go`。每次提交前只暂存该任务文件，并检查 `git diff --cached --check`。

### 任务 1：先验证标识可行性，再原子保存成品与快照

文件：`internal/core/marker_test.go`、`internal/identity/output.go`、`internal/render/{render,mihomo}.go`、`internal/service/{generate.go,service_test.go}`、`internal/store/{identity.go,store.go,store_test.go}`。

- [ ] 写 `TestHiddenMarkerRuntime`：在隔离子进程使用临时目录、合成规则和本地控制器，不连任何真实节点。对照加标记前后的选路、GLOBAL 默认项、规则、`/proxies` 返回值；检查隐藏组只含 DIRECT、未被规则引用。记录 GLOBAL 列表差异。另用隔离的 Nikki/v1.19.19 测试环境复核覆写保留性，缺环境明确标为未验证；若改变默认选路或标记不可读，暂停标识发布并报告，不改真实设备。
- [ ] 写 `TestOutputIdentity`：`A1.ID == A2.ID`（同内容重建），`A1.ID != B1.ID`（另一设备），`A1.ID != A3.ID`（仅节点变化）；验证 ETag、旧版本查询、校验失败保留旧成品、标记冲突不发布、快照无凭据和过期清理。
- [ ] 运行 `go test ./internal/{core,store,service} -run 'HiddenMarkerRuntime|OutputIdentity'`，确认缺少标识功能导致失败。
- [ ] 定义 `identity.Output{ID,Device,ContentKey string; GeneratedAt time.Time; ...}`，保存分组角色、关系、节点来源和规范规则标签。新增 `Store.IdentityByContent(device,key string)` 与 `Store.Identity(id string)` 返回 `(identity.Output,error)`。使用未标记渲染字节的摘要作内部键，外部标识用随机 128 位十六进制串，查重后复用。保留前缀，冲突拒绝。使用 `render.IR` 追加标记后再渲染、校验（含缺 GEO 分支）、计算最终 ETag；为 `SaveOutput` 引入事务，同步更新成品、当前指针和快照，旧库升级不假定已有标记，失败保持旧值。清理已替换超过 35 天的非当前快照。
- [ ] 运行 `go test ./internal/{core,render,store,service,httpapi}`，预期通过，确认缓存下载正常。提交 `feat: identify generated subscriptions without exposing credentials`。

### 任务 2：纯内存快照计数与基础维度

文件：`internal/stats/{frame,counter,labels}.go` 及对应测试。

- [ ] 写 `TestDelta`、`TestLabels`：全局 1000→1600，代理 300、直连 200、缺口 100；全局 +10、连接 +12 则该方向仅 10 冲突，另一方向独立。覆盖零流量、长短连接、重复 ID、时间逆跳、单边重置、断采、整数溢出、缺字段和异常 start。验证 host、IPv6、规则白名单、DIRECT、自建、未知链、嵌套代理只算一次。
- [ ] `go test ./internal/stats -run 'Delta|Labels'` 应因缺失计数器失败。
- [ ] 实现 `DecodeFrame(raw []byte, at time.Time) (Frame,error)`、`(*Counter).Push(f Frame) Interval` 和 `Reset()`。区分缺失和零，按规格第 1–4 条先做双方向守恒；`Interval` 含覆盖区间、冲突、带临时连接键的增量，基础标签不借用当前发布配置。维护在场连接集合（含无流量连接）；消失即释放。仅允许合规有限长度标签。
- [ ] 重跑上述测试，验证每方向 `sum(rows)==delta`。提交 `feat: reconcile connection and global traffic deltas`。

### 任务 3：运行版本、切换窗口与连接归属

文件：`internal/stats/{recognize,session}.go` 及对应测试。

- [ ] 写 `TestRecognize`：无、双重、陌生、过期标记和外部同名节点都不能绑定；已知旧版用旧映射；手动选择不报覆写，规则顺序、禁用或成员改变要报；仅服务端发布不切段。覆盖 fallback、默认组、缺失校验和前后标记不同。
- [ ] 写 `TestSessionSequence`：同分钟 A→外部→B→A 生成不同段；A 长连接在 B 再增 7，断言 `observed=B, origin=A, bytes=7`；切换窗首次出现连接不归属 B。覆盖首帧存量、连接键复用、延迟响应、停机降级、规则覆写、清空、未识别→未识别。两视角求和分别等于全局差值。
- [ ] `go test ./internal/stats -run 'Recognize|Session'` 应因缺少归属模块失败。
- [ ] 定义 `Recognize(p ProxyView, r RuleView, lookup Lookup) Observation`，`Lookup` 按标识返回快照和是否当前。对比有序规范规则和组成员，不比较动态状态。`(*Window).Observe(o Observation) Batch`、`Add(i Interval)`、`Drain() Batch` 在单一事件循环运行；用实例世代和递增检查序号拒绝过时结果。检查结果含起止时间，重叠边界不确定时降级。无可靠身份仍记基础标签。按实例、分钟、观测段、连接来源段和维度聚合；确认的活跃连接记住原标签，不存原始帧。未决窗口最多 30 秒，超限降级。全局残差不指派来源。
- [ ] 重跑任务 2、3 测试，预期全绿。提交 `feat: preserve observed sessions and long-lived connection origins`。

### 任务 4：独立统计库和生命周期

文件：`internal/stats/{store,instances,retention}.go` 及对应测试。

- [ ] 写 `TestTrafficStore`：临时目录验证 0600、WAL、重开恢复、同分钟多段、失败回滚和覆盖区间并集；`TestRetention` 验证 35 天边界、长连接仍引用的旧段、孤立标签、清空保留实例、删除清密钥、拒绝旧世代批次。检查库中没有连接 ID、原始帧。确认主库备份不含采集凭据。
- [ ] `go test ./internal/stats -run 'TrafficStore|Retention'` 应因无统计库失败。
- [ ] 实现 `Open(dir string) (*DB,error)`、`(*DB).Commit(ctx context.Context,b Batch) error`、`Purge(ctx context.Context,before time.Time) error`。实例表、运行段、分钟组合、覆盖和冲突同库；批次带唯一顺序号防重放，写事务核对世代。按实例和时间索引，零字节不扩展标签表。清空递增世代，分批清理并保留仍被引用的段摘要。管理接口返回的实例类型不含 secret。
- [ ] 重跑本任务测试，预期通过。提交 `feat: store bounded traffic history separately from subscriptions`。

### 任务 5：只读客户端及后台采集

文件：`go.mod`、必要时 `go.sum`、`internal/stats/{client,manager}.go` 及对应测试。

- [ ] 写 `TestController`、`TestManager`：用本地模拟 HTTP/WS 记录请求，断言固定路径、Authorization、无重定向、超时和超限停止；模拟 401、身份 API 失败而连接可用、断线退避、乱序响应、无浏览器采集、并发启停/清空/删除、落库失败恢复，验证同一实例最多一条采样流、无重复和日志脱敏。
- [ ] `go test ./internal/stats -run 'Controller|Manager'` 应因缺少采集者失败。
- [ ] 将已有 `github.com/coder/websocket` 提升为直接依赖。实现 `(*Client).Stream(ctx context.Context, accept func(Frame) error) error` 与 `Inspect(ctx context.Context,full bool) (ProxyView,RuleView,error)`；由管理器调用任务 3 的 `Recognize`，仅在身份不变且未超过 5 分钟时复用规则校验。只读同源固定 GET，拒绝 URL 用户信息、查询和任意路径，禁代理、禁跳转、校验 TLS。连接帧上限 16 MiB，结构响应 32 MiB，单次 HTTP 超时 5 秒；超限报可见的脱敏错误。测试连接只读一帧。
- [ ] 实现 `NewManager(db *DB,lookup Lookup) *Manager`、`(*Manager).Run(ctx context.Context)`，身份检查与持续收帧分开，合并紧急检查；每实例串行处理事件，按全局约束调度，等待旧任务退出再切换。批次积压受限，写失败停止采集，不跨缺口补差；退出限时提交，按日清理。
- [ ] `go test -race ./internal/stats` 预期通过且无竞争。提交 `feat: collect read-only Mihomo snapshots in the background`。

### 任务 6：按时间和维度查询

文件：`internal/stats/query.go`、`internal/stats/query_test.go`。

- [ ] 写 `TestQuery`：双实例一天半覆盖为 75%，覆盖为空与零流量不同；跨 DST、当前分钟、35 天限制；按来源配置 A 汇总两次 A 及跨 B 的长连接，按观测段 B 只看当时发生量。验证未知项不重复、交叉筛选、同维多选、分页前占比和稳定顺序。
- [ ] `go test ./internal/stats -run Query` 预期缺少查询方法。
- [ ] 实现 `(*DB).Query(ctx context.Context,q Query,now time.Time) (Result,error)`。输入 `from,to,timezone,instances,groupBy,filters,offset,limit`；九维加 `chain,config,originSession,observedSession`，固定枚举，参数化查询。返回 `summary,series,rows,totalRows,coverage,conflicts,sessions,granularity`；筛选前实例级覆盖与总体未归因单列。按 ≤6 小时、≤7 天、更长分别用分钟、小时、当地日粒度；缺失桶显式标注。
- [ ] 在 `query_test.go` 增加 `BenchmarkQuery`：生成 35 天、每分钟 20 个非零组合，计时查询整月按域名分组和按配置筛选。重跑测试并运行 `go test ./internal/stats -bench Query -benchmem`，记录耗时、内存和库大小。提交 `feat: query traffic by time, session and route dimensions`。

### 任务 7：管理 API 和服务集成

文件：`internal/httpapi/{httpapi,stats,stats_test}.go`、`cmd/subhub/{main,main_test}.go`。

- [ ] 写 `TestStatsRoutes`、`TestServeWithoutStats`：无会话及跨站写入拒绝、密钥不回显、重复地址不双采、错误脱敏、无统计库时登录与订阅仍工作、退出等待采集器。模拟身份切换后通过 API 查回正确归属。
- [ ] `go test ./internal/httpapi ./cmd/subhub -run 'Stats|ServeWithout'` 应因新路由不存在失败。
- [ ] `serve` 并行运行原调度器和可选管理器，等待退出再关库；主库查询只提供快照。扩展 `httpapi.Options` 和现有受保护 `routes()`：`GET/POST /api/stats/instances`、`PUT/DELETE /api/stats/instances/{id}`、`POST /api/stats/instances/test`、`POST /api/stats/instances/{id}/clear`、`POST /api/stats/query`（只读，请求体传筛选避免访问日志泄漏）。启用前做连通性检查，地址不可原地更换。返回状态时间和库大小；库不可用仅统计相关端点 503。
- [ ] 运行 `go test ./internal/httpapi ./cmd/subhub ./internal/stats`，预期通过。提交 `feat: expose authenticated statistics and collector settings`。

### 任务 8：设置和统计页面、端到端验收

文件：`web/src/app.tsx`、`web/src/pages/{settings,collectors,stats}.tsx`、`web/src/lib/{stats,stats.test}.ts`、`web/src/styles.css`、`README.md`。

- [ ] Vitest 编写 `stats.test.ts`，用 `expect(...)` 断言本地日历与偏移、配置和运行段不混用、额外筛选保留时间、撤销、分页重置、缺口不画成零、密钥留空不回传旧值。`cd web && pnpm install --frozen-lockfile && pnpm test -- src/lib/stats.test.ts` 预期缺模块失败。
- [ ] 沿用 `api`、TanStack Query 和现有对话框实现设置表单、测试、改密钥、启停和二次确认清空/删除；不显示关联设备下拉框。新增 `/stats` 导航，按规格实现时间选择、卡片、SVG 趋势、时间轴、全部维度及交叉筛选、覆盖提示、离线及空状态、手机布局。当前范围 10 秒刷新，切换查询不展示旧结果。
- [ ] `cd web && pnpm typecheck && pnpm test` 预期通过。用临时数据目录和模拟控制器走一遍登录、测试、启用、A→外部→B→A、跨段连接、断线、历史查询、清空；核对卡片、时间轴、分页和各维合计。记录带宽、统计写入和订阅并发下载表现；不对真实实例写操作。
- [ ] 在 README 说明只读权限、时钟同步、未加密 ws 风险、标记与旧订阅限制、短连接与快速切换、分库备份、35 天清理。运行 `make test && make build && git diff --check`，预期全部退出 0；记录未覆盖的真实客户端兼容性。提交 `feat: manage collectors and explore observed traffic history`。
