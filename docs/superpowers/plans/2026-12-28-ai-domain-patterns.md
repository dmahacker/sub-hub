# 指定域名下的动态分流与 AI 工作台实现计划

> **面向 AI 代理的工作者：** 必需子技能：使用 subagent-driven-development（推荐）或 executing-plans 逐任务实现此计划。步骤使用复选框（`- [ ]`）语法来跟踪进度。

**目标：** 在已授权的域名范围内提议可覆盖未来节点的规则，并让管理员在设备行配置、按实际影响审核。

**架构：** 用一个受限匹配器驱动路由预览、渲染复核和历史抽样。沿用 AI 专用层及人工审批事务。React 工作台消费相同的发布状态和模拟证据，状态决定可用操作。

**技术栈：** Go 1.27、Mihomo、SQLite、React、TypeScript、Vitest、pnpm。

**规格：** [已确认设计](../specs/2026-12-28-ai-domain-patterns-design.md)

## 全局约束

- 不改线上配置、不自动迁移已有提案。仅本地合成数据。执行前 `cd /home/dma/Project/sub-hub/.worktree/ai-domain-patterns && export GOTMPDIR=/var/tmp`，每个独立 shell 重设；基线 `go test ./...`、前端 101 测试、typecheck 通过。
- 所有动态操作只允许单条，使用独立审批通道；`manual_*` 保持原边界。原精确操作、历史提案、手写操作及备份继续兼容。MCP 不获得发布权。
- 样本只用作证据，不决定规则范围或安全性。任何受影响设备失败则整体拒绝。仅执行规范子集的线性匹配。
- 保留诊断、提案、策略、接入与授权四个页签，用产品交互而非说明文字引导。主路径不新增解释段落，普通操作不需离开当前页找设置。沿用当前视觉样式和组件。

## 审查重点（Review Focus）

- 相似后缀、恶意分支、异常复杂正则不能扩大域名范围或触发高代价回溯（1）。
- 采集里从未出现的拦截目标、刷新后改变的锚点、另一台未授权设备应阻止跨越和部分发布（2）。
- 不同实例的重复主机、旧版本和未知行不可被错误累计为确定的线路变化（3）。
- 旧前端、撤销授权、重复审批、迟到的预览响应不能发布错误提案（4、6）。
- 只读令牌、整实例统计、其他来源的授权以及草稿启用不能误报已能提交；不能覆盖其他人的编辑（5）。

## Task 1: 统一动态匹配语法

**文件：** 新增 `internal/routing/pattern.go`、`internal/routing/pattern_test.go`，修改 `internal/routing/preview.go` 的 Change、`go.mod` 中已有 x/net 的直接依赖标记。

- [ ] 写 `TestPatternBoundaries`：设计中的 rr7、rr2、rr9 命中，sn-oji、追加后缀、根域不命中；后缀包含根，关键词不查父域。`TestPatternGrammar` 拒绝公共后缀、IP、空匹配、分支逃逸、相邻含混重复、嵌套、逗号、控制字符、超过 128 字节输入；`TestPatternRoundTrip` 比较受控渲染、恢复及实际 Mihomo 解析匹配。
- [ ] 运行 `go test ./internal/routing -run TestPattern`，先确认缺失接口或错误匹配导致失败。
- [ ] `Change` 加 `Match, Pattern string`（JSON `match,pattern,omitempty` 分设字段）；`ParsePattern(c Change) (Pattern,error)`、`(Pattern).Matches(host string) bool`、`(Pattern).Rule() rules.Rule` 与 `patternFromRule(r rules.Rule) (Pattern,error)`。用 x/net/publicsuffix 排除公共后缀，父域小写，模式限制小写 ASCII。仅允许不重叠的单字符重复、无重复的固定分支和规范字符类；关键词为字母数字、连字符组成的非空字面串。服务端加首尾与转义父域，关键词与正则用可区分的规范包裹，恢复时重编译并比对。第三方正则仍不执行。精确规则不走新解析器。
- [ ] 重跑上述命令及 `go test ./internal/rules ./internal/render`，均通过。
- [ ] 提交 `feat: define bounded parent-scoped domain matchers`。

## Task 2: 规则编译、冲突与刷新

**文件：** 修改 `internal/routing/{preview,compile,inspect,admin,view}.go`，新增 `internal/routing/{dynamic,dynamic_test}.go`，扩展 `internal/service/{ai,history}_test.go`。保持 `internal/service/generate.go` 中 CheckExceptions 的最终复核入口。

- [ ] 写 `TestDynamicLifecycle` 覆盖新建、改向、同向拒绝、删除、旧精确 ID、混批拒绝及隐藏第三方规则；`TestDynamicSafety` 验证前置精确保留、同段冲突、未观测拦截、未知拦截、不同锚点、越权、无锚点、共享设备原线路不同；`TestDynamicRefresh` 验证刷新、恢复、清空及伪造表示。断言失败时无部分结果和输入修改。
- [ ] 运行 `go test ./internal/routing ./internal/service -run Dynamic` 观察动态预览或刷新未获支持。
- [ ] `checkChanges` 拒绝多余字段和任何混批。动态身份由规范类型、父域、模式组成，稳定 ID 复用 ref。`dynamicAnchor(s snapshot,p Pattern) (string,error)` 定位首个覆盖父域的非 AI 显式后缀段，逐设备比对来源和段 ID。编译只在共享 AI 层锚点前插入，更新/删除核对受控身份。动态 `Manual=true`；`isolated`、`CheckExceptions` 共用实际段、类别、顺序和边界检查。可能相交的拦截拒绝，前置未知保持不确定；冲突明细限额，超限不静默省略。旧精确例外与新规则共存也要验证旧安全条件。
- [ ] 仅为通过身份和隔离校验的 AI 规则启用确定匹配与规范参数展示。`Result` 保留不序列化的前后快照，提供 `DynamicPattern() (Pattern,bool)` 和 `RouteFor(device,domain string) (Route,bool)`；增加 `Route.Shadowed`，按段是否首命中判断，不能只比较线路。静态差异独立于样本。管理员看实际规则和位置，MCP 仅得脱敏引用。
- [ ] `routing.Result.Conflicts []Conflict` 用 `kind,device,rule,line,detail` 字符串承载优先级信息，从现有警告生成处输出，管理员原文与 MCP 脱敏分开，禁止解析自然语言来判断风险。
- [ ] `go test ./internal/routing ./internal/service ./internal/render` 全绿后提交 `feat: validate dynamic AI exceptions through subscription refresh`。

## Task 3a: 授权采样

**文件：** `internal/stats/ai.go` 和 `internal/stats/ai_test.go`。

- [ ] 先写 TestAISamplesUnderDomain 验证授权隔离、相似后缀、根和深层子域、未知域、截断、恶意参数和原有精确接口不变。运行 `go test ./internal/stats -run UnderDomain` 验证红灯。
- [ ] 提取共用采样查询，实现 `(*DB).AISamplesUnderDomain(ctx context.Context,scope AIScope,from,to time.Time,domain string) (AISampleResult,error)`，参数化精确父域或点边界子域及未知域，沿用 aiRead 授权、时间和上限。不要执行用户正则。
- [ ] `go test ./internal/stats` 通过后提交 `feat: sample authorized traffic under a domain boundary`。

## Task 3: 模拟与效果证据（复用 3a 的采样接口）

**文件：** 修改 `internal/stats/ai.go`、`internal/evidence/{samples,preview,effect,targets}.go`，扩展 `internal/stats/ai_test.go`、`internal/evidence/{preview,effect}_test.go`。

- [ ] 写 `TestAISamplesUnderDomain`、`TestDynamicPreview`、`TestDynamicEffect`：授权隔离、相似后缀、前置遮挡、无采集、跨实例去重、旧版本、未知字节、截断及发布后新节点。无样本不得造父域伪记录。
- [ ] `go test ./internal/stats ./internal/evidence -run 'UnderDomain|Dynamic'` 确认失败。
- [ ] 提取共用采样查询；`(*DB).AISamplesUnderDomain(ctx context.Context,scope AIScope,from,to time.Time,domain string) (AISampleResult,error)` 参数化精确父域或点边界子域及未知域，沿用 aiRead 授权、时间和上限。内存用 `Pattern.Matches` 过滤，按实例/设备归因，截断时不称全量。`evidence.Preview` 按实际设备主机调用 RouteFor，增加 `matchedDomains`（去重主机数量）、逐行 `shadowed` 与 `conflicts`（任务 2），继续返回 warnings、coverage、truncated、unknownBytes；顺序确定以便审批重算。无采集保留静态 diff。
- [ ] 增加 `EffectForPattern(ctx context.Context, db *stats.DB, st *store.Store, scope stats.AIScope, now time.Time, version int64, pattern routing.Pattern) (any,error)`，与 Effect 共用窗口和验证代码，目标为受影响设备在两窗内模式命中主机的并集，保留交付及来源验证，不改变旧精确路径。运行 `go test ./internal/stats ./internal/evidence` 通过。
- [ ] 提交 `feat: sample scoped dynamic routes and compare observed effects`。

## Task 4: 共用工具与审批

**文件：** 修改 `internal/httpapi/{ai,ai_tools,ai_review}.go`、`internal/aitrace/trace.go`，新增 `internal/httpapi/ai_dynamic_test.go`，扩展 `internal/httpapi/ai_mcp_errors_test.go`；更新 `README.md` 的 MCP 契约。

- [ ] 写 `TestAIDynamicProposalFlow` 经实际 MCP schema、模拟、提交、管理预览、独立确认、生成、效果查询；`TestAIDynamicGuard` 检查只读、未确认策略、过期授权、缓存漂移、缺确认、错审批入口、同凭据重试和不泄露越权设备。旧精确流不带新字段。
- [ ] `go test ./internal/httpapi -run AIDynamic` 确认失败。
- [ ] 共享 schema、内置系统提示和安全错误码支持 match/pattern；保存规范变化，沿用已有 `Submit`、`Guard`、`Receipt`。`approvalRequest.ConfirmDynamic bool` 对应 `confirmDynamic`，仅动态发布要求为真且 `approve-manual`，未确认不能产生新发布。按原时间与 stamp 重算，`effect` 分派到 EffectForPattern，新增响应字段纳入预览凭据。无额外工具，无新凭证记录。
- [ ] `go test ./internal/httpapi ./internal/assistant ./internal/aitrace ./internal/airuntime` 通过，核对工具错误脱敏和旧提案。
- [ ] 提交 `feat: expose scoped patterns to AI tools with explicit review`。

## Task 5: 工作台来源、设备、策略

**文件：** 修改 `internal/httpapi/{ai,ai_test}.go`，`web/src/lib/{ai,ai.test,ai-api}.ts`，`web/src/pages/{ai,ai-access,ai.test}.tsx` 和 `web/src/pages/ai.css`，新增 `web/src/pages/ai-readiness.tsx`、`web/src/lib/ai-readiness.ts`。

- [ ] 写 `TestAIStatePublishedMembership` 和 Vitest 用例：只有 MCP、无来源、只读与写令牌分开、整实例不等于设备授权、共享覆盖不足、草稿与已发布不同、未知状态禁写、缺项排序、多余线路、草案覆盖确认。复用 SSR 测首屏结构，交互在任务 6 浏览器验证。
- [ ] `go test ./internal/httpapi -run PublishedMembership` 和 `pnpm --dir web test src/lib/ai.test.ts src/pages/ai.test.tsx` 各确认红灯。
- [ ] 管理端 `devices[].ai` 取自已发布绑定，前端未知时保守处理。`readiness(data,sourceId,draft)` 按单个来源推导能力、共享阻塞和待发布状态；在设备行内使用现有创建层或设备编辑流程，仅改绑定，检查版本与 dirty。未接入显示两个入口，MCP-only 不主推内置对话。深链仍可看原分析。
- [ ] 抽取可在页签和原地面板复用的接入与策略表单，按开关收起关联控件；缺项优先并聚焦，载入草案对比未保存内容，保留密钥防泄露、撤销、清空和发布确认。窄屏折为卡片，状态不用颜色单独表达。
- [ ] 重跑上述命令和 `pnpm --dir web typecheck`，再提交 `feat: make AI access and device readiness actionable in place`。

## Task 6: 按影响审核和回归

**文件：** 修改 `web/src/lib/{ai,ai.test}.ts`、`web/src/pages/{ai-review,ai-review.test,ai}.tsx`、`web/src/pages/ai.css`；新增 `web/src/lib/ai-review.ts` 处理分组和请求代次。

- [ ] 写 Vitest 断言动态确认载荷、精确旧载荷、单组无全选、多组仍需选择、过期返回不可审批、无样本不展示假去向、混合去向分行、重复警告详情可查、未来节点范围与截断始终可见。
- [ ] `pnpm --dir web test src/lib/ai.test.ts src/pages/ai-review.test.tsx` 观察失败。
- [ ] 更新 Change、Preview、approval。单组待审仅在打开时自动预览，按提案、选择和 previewKey 绑定请求代次，失败重试；多组显式预览。按设备与前后线路分组；聚合结构化冲突，旧警告保留原文，范围、风险、未知与阻塞常显。确认显示实际差异、设备，动态勾选后才传 `confirmDynamic:true`。历史记录和深链同样区分动态与手写操作。
- [ ] 重跑目标测试，再 `GOTMPDIR=/var/tmp make test && make web && git diff --check`。本地 Chromium 配合合成 API 在桌面和 390px 宽度走未接入、MCP-only、缺策略、启停草稿、慢响应切换提案、撤销、动态核对与重复点击；验证无横向溢出、键盘焦点、发布请求仅一次且不触达线上。
- [ ] 提交 `feat: review AI routing by scope, devices and destination changes`；核对 `git status --short`，不提交构建产物。全分支独立审查，修复后重新验证。
