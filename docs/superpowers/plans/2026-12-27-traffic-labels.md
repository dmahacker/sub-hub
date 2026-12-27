# 流量分组标签实现计划

> **面向 AI 代理的工作者：** 使用 executing-plans 逐任务实现，按复选框跟踪进度。

**目标：** 历史流量中的直连和自建代理可分别查看、筛选。
**架构：** 查询侧按出站解释标签，React 明细按特殊键展示色点。
**技术栈：** Go、SQLite、React、Vitest。

### 任务 1：区分特殊流量标签

- [ ] 在 `internal/stats/query_test.go` 写历史分组、独立与组合筛选、同名及旧键测试；`web/src/lib/stats.test.ts` 覆盖特殊行与普通同名行。
- [ ] 运行 `go test ./internal/stats -run TestQueryTrafficLabels` 和 `cd web && pnpm test src/lib/stats.test.ts`，确认旧实现不能区分。
- [ ] 修改 `internal/stats/query.go` 的分组与筛选映射，`web/src/pages/stats.tsx` 复用 Dot。复跑目标测试，预期全部通过。
- [ ] 执行 `make test && make build`，审查并提交。
