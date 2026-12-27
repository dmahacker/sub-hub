# 原生分钟统计实现计划

> **面向 AI 代理的工作者：** 必需子技能：使用 subagent-driven-development（推荐）或 executing-plans 逐任务实现此计划。步骤使用复选框（`- [ ]`）语法来跟踪进度。

**目标：** 先部署向后兼容的分钟读取，再切换 gate，用户自行通过受保护设置录入实例。
**架构：** 显式 mode 路由两条互斥采集路径，共享 Manager 生命周期、SQLite 原子提交、查询和页面。后端文件均相对 internal/stats，除非另注明。
**技术栈：** Go、SQLite、React、TypeScript、Dokploy、OpenWrt procd。
**规格：** docs/superpowers/specs/2026-12-27-native-stats-design.md

## 全局约束

所有任务先写失败测试再实现、自测、提交。子任务只允许本机合成数据，禁止接触真实设备、凭据、线上服务或推送。任务 1–4 并行，独立工作树。以下字段名固定：

```go
// 任务1 创建 native_types.go（任务2/3隔离测试临时复制同一文件，不重复提交）
type nativeCursor struct { Process string; After, Latest uint64; To time.Time }
type nativePage struct { Process, Gap string; More bool; Minutes []nativeMinute; Next nativeCursor }
type nativeMinute struct { Seq uint64; From, To time.Time; CoveredMs, Upload, Download int64; Gap string; Rows []nativeRow }
type nativeRow struct { Labels nativeLabels; Observed uint64; Reason string; Upload, Download int64 }
type nativeLabels struct { Origin uint64; Marker, SourceIP, Host, Rule, RulePayload, TerminalType string; Chain, GroupTypes []string }
```

## 审查重点

- 非法空页、同进程 latest 倒退、缺字段要拒绝，不能吞游标（1）。
- 旧库升级后旧实例仍 snapshot，清空或重启不复活历史（2/5）。
- 同 epoch 部分覆写、旧连接跨代不能污染已核验配置筛选与时间线（3）。
- 兼容更新及换密钥失败保留原运行实例、模式、断点，不启动双采（4/5）。
- 线上回滚脱离当前 SSH，原包哈希和进程依赖实测（6）。

### 任务 1：协议和只读客户端
- [ ] native_client_test.go：TestNativeClient* 覆盖 v1、空窗、两页、超限、401/404/非法、时钟/缺口、溢出、安全；先跑 `go test ./internal/stats -run NativeClient` 见红。
- [ ] native_types.go、native_client.go：`func (c *Client) Minutes(ctx context.Context, cur nativeCursor) (nativePage,error)` 按补丁与 probe.py 严格校验后填 Next（时间同进程连续性跨页）；复用传输策略和错误，新增 ErrInvalidPage。禁止空密钥。
- [ ] 同命令加 -race 通过，提交。

### 任务 2：存储和模式迁移
- [ ] native_store_test.go：TestNativeStore* 覆盖旧库、事务回滚、重放、clear/delete、停启、切换、改名、断点；`go test ./internal/stats -run NativeStore` 先红。
- [ ] store.go、instances.go、native_store.go：Instance.Mode string `json:"mode"`，ModeNative="native"、ModeSnapshot="snapshot"。新增 DB.CreateInstanceMode/UpdateInstanceMode（原签名末尾加 mode string，旧方法保留），`DB.NativeState(ctx context.Context,id string) (nativeState,error)`，`type nativeState struct { Cursor nativeCursor; Since time.Time; Gap string; GapAt time.Time }`。`DB.CommitNative(ctx context.Context,b Batch,previous,next nativeState) error` 在 Commit 同事务 CAS 断点，即使空页也允许推进。归属原有表结构不变；Since 为激活/清空时间，LastCommit 和 Sequence 兼容。
- [ ] 同命令加 -race 通过，提交。

### 任务 3：归属映射
- [ ] native_attribution_test.go：TestNativeAttribution* 覆盖 A→B→A、同代部分不符、来源与观测、溢出/不安全、覆盖、真实查询筛选，`go test ./internal/stats -run NativeAttribution` 先红。
- [ ] native_attribution.go：`func nativeBatch(instanceID string, page nativePage, lookup Lookup) (Batch, Segment)`，输入已按 Since 过滤；第二返回为最近观测身份（无证据零值或 unknown），已核验状态 path。保持历史段时间不被旧连接扩展，必要时改 store.go 的独立片段或 query.go 并说明。每页有界查找，沿用标签清理和筛选。
- [ ] 同命令加 -race 通过，提交。

### 任务 4：控制台和文档
- [ ] web/src/lib/stats.test.ts 增加 mode 构造/编辑/提示/状态及原生缺口显示测试，先红。
- [ ] web/src/{lib/stats.ts,pages/settings.tsx,pages/stats.tsx} 及必要类型、README.md：请求 test/create/update 可传 mode=native|snapshot，列表增加 mode, lastSealedAt?:string|null, lastGap?:string, lastGapAt?:string|null；status 新增 invalid_page，identity.state 新增 path；错误使用既有不兼容或非法数据提示。旧响应无 mode 按 snapshot，新建默认 native，需非空密钥，可沿用已存；文案见设计。
- [ ] 在 web 按现有脚本跑类型、测试、构建，通过后提交。

### 任务 5：Manager 与 HTTP 联调
- [ ] manager_test.go、internal/httpapi/stats_test.go 和 native_collector_test.go：模拟 HTTP /traffic/minutes+真实 SQLite 校验互斥、重启补采、错误重试、模式切换与禁用、断点边界，先红。
- [ ] manager.go、collector.go、native_collector.go、status.go、internal/httpapi/stats.go 和 API 接口：保留旧请求行为，引入 mode，使用任务1–4接口。依据规格处理启停、限时冲刷、每60秒、6页上限、CAS、跳过 From 早于 Since 的桶和脱敏缺口提示。`go test -race ./...` 通过后提交。
- [ ] 真实补丁回环、make test/build、分支审查与复验。

### 任务 6：发布及切换（仅主会话）
- [ ] 按设计验收顺序核实主分支、推送、Actions、受保护备份与 Dokploy 部署；核实 revision、页面、鉴权与卷。
- [ ] 复查 gate 和恢复能力；预检、限时看门狗、原子切换及健康验证；失败按规格回滚。未配置实例不得声称已持续入库。
