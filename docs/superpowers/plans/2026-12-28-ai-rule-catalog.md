# AI 已发布规则实现计划

> **面向 AI 代理的工作者：** 使用 executing-plans 逐任务实现。步骤使用复选框跟踪进度。

**目标：** 普通分流管理和 AI 只读规则列表分开，真实匹配仍合并。

**架构：** 以已发布配置为清单，SQLite 在发布事务内独立保存规则名和来源。React 按来源而非字符串前缀区分分类，查询和顺序保留实际规则。

**技术栈：** Go、SQLite、React、Vitest。

**规格：** 用户确认的「AI 分流诊断 → 已发布规则」方案，见下述约束。

## 全局约束
不改规则 ID、订阅、设备挂载、优先级或审批；不长期留存提案正文或统计证据。草稿不是已发布状态。使用域名回退，不用内部键当标题。

## 审查重点（Review Focus）
- 同一模式不同父域不能串联。
- 清除分析仍可查看规则，但不显示失效提案链接。
- 移除、改道、回滚和部分审批不能错配来源。
- 草稿清空不能让已发布列表提前消失。
- 手写同前缀不能被隐藏，保留 AI 匹配优先级、只读和设备开关。

### Task 1: 发布元数据与清单
- [ ] 在 internal/httpapi/ai_test.go 覆盖 set 的可选短名称、部分发布、清除和历史兼容。运行 go test ./internal/httpapi -run TestAICatalog，预期缺少字段而失败。
- [ ] 在 internal/store/history.go 和独立 catalog.go 中按版本保存来源；internal/httpapi/ai_tools.go、ai_review.go、ai.go、internal/routing 提供规则解释与 publishedRules。旧提案按已发布变更补充，缺失取域名。
- [ ] go test ./... 通过后提交后端。

### Task 2: 只读规则页
- [ ] web/src/pages/ai.test.tsx 覆盖展示、无记录、跳转和过滤；pnpm --dir web test 先失败。
- [ ] web/src/lib/ai.ts、pages/ai.tsx、ai-rules.tsx、ai-review.tsx 消费 publishedRules，显示匹配范围、设备、来源、提案依据和效果，允许查找、筛选和定位，不提供修改。
- [ ] pnpm --dir web test 和 build 通过后提交。

### Task 3: 分开管理，统一匹配
- [ ] web/src/pages/ai.test.tsx 固定看板、旧链接、匹配顺序和查询行为，pnpm --dir web test 先失败。
- [ ] 修改 web/src/pages/board.tsx、mine.tsx、traffic.tsx、order.tsx、match.tsx 等展示和入口，更新 README.md。保留安全人工复制入口在人工管理侧。
- [ ] pnpm --dir web test 和 build、go test ./... 通过后提交并独立审查。
