# AI 分流实现计划

> **面向 AI 代理的工作者：** 必需子技能：使用 subagent-driven-development（推荐）或 executing-plans 逐任务实现此计划。步骤使用复选框（`- [ ]`）语法来跟踪进度。

**目标：** 完成统一版本、MCP 审批工具、内置分析三阶段。
**架构：** Go 服务负责配置、工具、审批和执行，Web 只消费受保护 API。统计库不持有 AI 配置。
**技术栈：** Go、SQLite、React/TS、pnpm。
**规格：** docs/superpowers/specs/2026-12-28-ai-routing-design.md

## 全局约束

不接触线上、真实密钥或用户数据。使用临时文件夹合成数据；Go 标准库为主，只有 internal/core 引用 mihomo。先写失败测试并运行，再实现、复测和提交所负责文件；保持旧 API 兼容。各任务并行独立文件，交接以下契约，不编辑他人文件。

## 审查重点（Review Focus）

同字段后续编辑必须保留；人工规则不被越过；范围为空不代表全部；模型与 MCP 都无审批权限；过期预览及重复确认不可多发。

### Task 1: 版本基础

- [ ] 测试 `internal/{store,service,httpapi}` 历史兼容、重复和移动 diff、同字段冲突、单次撤销不相关改动保留、脏草稿、过期与重复发布；Web 比较交互。先运行 `go test ./internal/{store,service,httpapi}` 验证缺行为。
- [ ] 负责上述三包中 history 相关文件、store.go、config.go、web/src/pages/settings.tsx 及新建 history 组件与测试；完整实现规格阶段一，注册 HTTP 路由交给主控（报告需要加的路由），不要改 httpapi.go、app.tsx。提供给提案审批的接口见共享契约。
- [ ] 同命令及 web pnpm typecheck/test 通过后提交 `feat: unify version history and guarded publication`。

### Task 2: 规则安全和模拟

- [ ] 在 `internal/routing/*_test.go` 覆盖精确域名、人工层保护、共享层、拦截和不确定前置、后续规则遮挡；运行 `go test ./internal/routing` 红灯。
- [ ] 仅创建 `internal/routing`，按契约与规格实现操作编译、按设备解析与安全检查、预览、授权范围限制、暴露安全的线路/规则视图、解释命中。使用传入 resolve 回调，不改 service。
- [ ] 同命令绿灯后提交 `feat: constrain and simulate routing changes`。

### Task 3: 统计授权与效果

- [ ] 在 `internal/stats/ai_test.go` 覆盖不同订阅设备、未归因、相邻时间窗、越权、IP、覆盖率；`go test ./internal/stats -run AI` 验证红灯。
- [ ] 限 `internal/stats/ai*.go`，实现契约中的安全聚合、按设备的历史域名样本和效果追踪。切勿按名称猜归属，含范围限制、截断和脱敏。
- [ ] 同命令及 stats 全测通过后提交 `feat: scope traffic analysis by confirmed devices`。

### Task 4: 模型与 MCP 协议

- [ ] `internal/airuntime/*_test.go` 本地 fake model、越权和无效工具、重定向、取消、超时、MCP 初始化及工具调用，`go test ./internal/airuntime` 验证缺失。
- [ ] 仅创建 `internal/airuntime`，按契约实现 OpenAI Compatible 工具循环及模型列表/测试、MCP Streamable HTTP stateless JSON 传输。外部 trusted proxy 与权限鉴别由主控处理。无外部依赖。
- [ ] 同命令通过后提交 `feat: add bounded chat and MCP transports`。

### Task 5: Web 工作台

- [ ] web/src/lib/ai.test.ts 覆盖部分选择、手工二次确认、失效预览和敏感设置；`cd web && pnpm test` 验证缺行为。
- [ ] 负责 web 下除 settings/history 文件外所有 AI 工作台 UI、应用接入、编辑器 AI 层保护；遵循共享契约与规格。覆盖策略、提案、审批、授权、定时对话、MCP、反馈、效果。与现有样式一致。
- [ ] pnpm typecheck/test/build 通过后提交 `feat: add AI routing workspace`。

### Task 6: 状态与后台调度

- [ ] `internal/assistant/*_test.go` 和 `internal/store/assistant*.go` 测试令牌摘要撤销、清空过期、同一运行去重、失败和重启、取消与并发；`go test ./internal/assistant` 验证缺失。
- [ ] 负责上述新文件及 `internal/assistant` 包：SQLite 持久化、设置、令牌、策略、提案记录与反馈、调度和对话记录。按契约实现，对外公布公开接口。发布事务回调见共享契约。不要依赖其他新包。
- [ ] 同命令和 store 测试通过后提交 `feat: persist scoped AI workflows and schedule runs`。

### Task 7: 集成分析、审批与管理接口

- [ ] `internal/httpapi/ai_test.go` 覆盖假模型闭环、工具白名单、鉴权、过期和重复提交；`go test ./internal/httpapi -run AI` 红灯。
- [ ] 在 `internal/httpapi/ai*.go`、httpapi.go、cmd/subhub/main.go、internal/service/ai.go 集成共享工具、提案预览和审批、作用域、清空与启动任务；按契约和实际前端联调，更新 README。
- [ ] 运行 `make test && make build` 和定向 race，审查后提交。
