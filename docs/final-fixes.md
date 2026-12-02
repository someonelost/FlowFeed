# 最终审查修复记录

> 历史阶段记录：本文涉及的 `web/*.js` 页面实现和 Node 测试属于 Vue 迁移前快照，旧文件已移除。当前正式源码为 `frontend/`，构建入口为 `web/dist/`；最新能力与验收边界见 [Vue 升级说明](vue3-product-upgrade.md) 和 [验证记录](verification.md)。

本轮仅处理 `docs/final-review.md` 的四项发现。没有下载、提交代码、重置应用数据或消费进度。

## 1. 死信重放保留原副本

`cmd/replay` 改为调用 `messaging.ReplayDead`。恢复逻辑开启 mandatory，接收 basic.return，并等待 publisher confirm；只有成功路由并确认后才 ACK 原死信。失败时 NACK/requeue 原副本，返回错误。保留消息正文、事件 ID、时间和其他头字段，仅把任务重试次数重置为零。

新增真实 RabbitMQ 回归 `TestReplayUnroutableRetainsDeadMessageIntegration`：独立队列投递原死信，删除目标队列，再重放；验证返回 unroutable 错误、原副本仍在。之后重建目标，验证成功重放、原副本已 ACK、正文与 ID 不变、重试次数归零。测试只清理自己的唯一前缀队列。

## 2. 行为请求采用显式稳定时间

选择最小且明确的接口契约：`occurred_at` 必须为正的 UTC 毫秒时间，仍受近一小时和未来一分钟的窗口校验。省略、零或负值返回无效输入，不再由服务端补入每次不同的时间。浏览器与真实冒烟客户端原本均显式传时间，不需要改变调用方式。

OpenAPI required 与 minimum、架构文档同步更新。回归测试先在修复前执行，确实失败于“零时间请求被接受”；修复后通过。时钟前进后，同一事件、相同显式时间两次传给仓储的载荷保持相同。数据库现有载荷冲突检查继续保留。

## 3. 导航请求代次隔离

Reset 导航可取消前一请求并立即发出新请求，不受旧 busy 状态拦截。每个请求捕获 mode 和 generation；渲染列表、游标、错误及恢复按钮状态前均核对代次，旧响应即使忽略 AbortSignal 返回，也不会覆盖新模式。

新增无依赖 Node 测试 `web/app_test.js`，直接从实际 app.js 取 load 实现，使用延迟 API 响应验证：新热榜响应先完成、旧发现流后完成时只保留热榜及其游标；旧错误不会显示或提前清除新请求 busy 状态；下一页只携带当前热榜游标。

## 4. 环境加载顺序

API、Worker、Consumer 均先执行 `platform.Load()`，再读调试/指标环境并启动对应监听。每个入口新增真实执行 run 的测试，在临时工作目录写 `.env`，放入明确无效的调试/指标地址，验证返回该地址的校验错误而非更晚的数据库错误。测试不修改实际 `.env` 或运行中的进程。

## 实际验证

```powershell
$env:GOPROXY='off'
$env:GOTOOLCHAIN='local'
$env:FLOWFEED_TEST_RABBIT='amqp://flowfeed:flowfeed_dev@127.0.0.1:5672/'
go test ./internal/core ./internal/httpapi ./internal/platform ./internal/messaging ./cmd/api ./cmd/worker ./cmd/consumer ./cmd/replay -count=1
go vet ./internal/core ./internal/httpapi ./internal/platform ./internal/messaging ./cmd/api ./cmd/worker ./cmd/consumer ./cmd/replay
node --test web/app_test.js
node --check web/app.js
```

全部通过，Node 两项竞态回归通过。RabbitMQ 相关真实集成测试已执行；Kafka 环境变量未在此轮设置，相关集成明确跳过，不作为此轮新增 Kafka 验证证据。完整容器重建、全量 race 与最终端到端回归由主 agent 集成后执行。

旧 `internal/core/REPORT.md` 是初版历史报告，其中“零时间补服务时间”不再适用于最终契约；以当前源码、OpenAPI 和本修复记录为准。
