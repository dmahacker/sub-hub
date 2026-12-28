# AI 运行详情实现计划

> 面向 AI 代理的工作者：使用 subagent-driven-development，按任务先写失败测试再实现并提交。

**目标：** 能区分模型和工具失败并允许有界纠错、用户手动重跑。
**架构：** Go 同步回调逐步更新 SQLite 的 Run JSON，Web 使用已有轮询，诊断只含白名单摘要。控制器负责跨包连接和发布。
**技术栈：** Go、SQLite、React、Vitest。
**规格：** docs/superpowers/specs/2026-12-28-ai-run-trace-design.md

## 全局约束与契约
- 仅本地合成数据测试；各任务只改自己目录。追加可复核的测试结果。不记录/展示任何原始错误、参数、工具内容、上游响应、设备或自由文本作为步骤。模型调用输入只记录消息数/字节等摘要，工具输入可有白名单 groupBy、limit、筛选数量，输出有条数/大小等。
- 任务1 提供 internal/aitrace 包：Step { Index int, Kind string (model/tool), Name string (model 或 7 个工具白名单), Status string (running/completed/failed/recoverable), At time.Time, DurationMs int64, Input, Output, Error string, PromptTokens, CompletionTokens, TotalTokens int64 }，JSON 小驼峰，Index 从1开始。func Public(err error) string 只认可本包受控错误，未知为空；func New(code string) error 基于固定代码映射，不能传任意文本；支持 limit, query, params, large, policy, permission, tool, storage, busy，前5项是可恢复。模型 HTTP 状态码受控保留。airuntime.ChatTraced 和 Chat 参数相同，末尾追加 report func(aitrace.Step) error；Chat 兼容旧调用。report 同步，先 running 再终态；回调失败终止。总计最多24工具/25模型，最多3次可恢复错误反馈，未授权、取消、写入异常不可恢复；MCP 不改语义。
- 任务2 由控制器实现：assistant.Run 增加 steps?:Step[]、durationMs?:number、proposal?:string 已有；assistant.Manager.Report(a Access, step aitrace.Step) error 在当前有效 run 内同步替换，不打乱证据。HTTP 调用 ChatTraced。沿用 POST /api/ai/run {kind,prompt,previous?,proposal?} 新建同类任务。旧状态兼容。
- 任务3 Web 仅改 web/src，按上述 JSON 接入。展示中文过程、摘要/可展开详情、运行中进度、用量、重跑确认（当前权限、模型和费用），不伪造缺失数据。无需改后端 API。

## 审查重点与测试
### 任务 1：internal/airuntime + internal/aitrace
- [ ] 用假上游复现限流、超时、非法调用、可恢复反馈与保密性，运行 go test ./internal/airuntime，确认红灯。
- [ ] 实现契约，区分传输、协议、HTTP、超限等，测试 token、次数、超时和未知异常。跑包测试并提交。
### 任务 2：internal/assistant + internal/httpapi
- [ ] 覆盖运行时进度、失败收尾、证据、撤权清理、越权不重试、未确认策略仍可诊断，确认测试失败。
- [ ] 按契约接入并验证，go test -race ./internal/assistant ./internal/httpapi，提交。
### 任务 3：web/src
- [ ] 增加新旧记录、失败与重跑、进度/汇总展示测试，验证红灯。
- [ ] 接入已有轮询，pnpm typecheck && pnpm test && pnpm build，提交。
### 集成
- [ ] 独立审查、make test && make build，通过后合并、备份、推送、部署，验版本，向已授权模型提交一次原问题。不披露真实数据。
