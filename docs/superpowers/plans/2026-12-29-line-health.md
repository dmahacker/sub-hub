# 线路健康检查实现计划

> **面向 AI 代理的工作者：** 使用 executing-plans 逐任务实现此计划。

**目标：** 每条自动或备用线路可套用和调整健康检查参数。

**架构：** Line 上可选 health 完整快照，经 Build 传给父组和子组。前端按值识别预设，服务端校验并生成 YAML。

**技术栈：** Go、React、TypeScript、Vitest。

**规格：** [线路健康检查](../specs/2026-12-29-line-health-design.md)

## 全局约束

保持全局默认、老订阅和手动组行为；只测试合成配置，不操作线上。

## 审查重点（Review Focus）

旧配置不增字段；lazy=false 不被省略；备用子组不漏配置；无效输入无法发布；恢复全局不残留覆盖。

### Task 1: 服务端
- [ ] internal/{service/config,render/render}_test.go：验证上述前四点，运行 `go test ./internal/service ./internal/render` 观察未支持覆盖。
- [ ] internal/model/model.go、service/config.go、service/history_diff.go、render/{render,mihomo}.go：增加 Line.Health，复用全局 URL/间隔/容差校验；输出 timeout、max-failed-times、lazy、expected-status。复跑测试并提交。

### Task 2: 线路编辑
- [ ] web/src/pages/line-health.test.tsx 覆盖预设值、手动隐藏及恢复继承，`pnpm --dir web test` 验证失败。
- [ ] web/src/lib/types.ts、pages/{line-health,lines}.tsx 实现预设、说明和微调，保持表单可编辑。复跑测试并提交。
- [ ] `pnpm --dir web build`、`go test ./...`、`git diff --check`，检查最终订阅与 UI，审查分支。
