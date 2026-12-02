# 最终四项修复独立复核

> 历史阶段记录：本文涉及的 `web/*.js` 页面实现和 Node 测试属于 Vue 迁移前快照，旧文件已移除。当前正式源码为 `frontend/`，构建入口为 `web/dist/`；最新能力与验收边界见 [Vue 升级说明](vue3-product-upgrade.md) 和 [验证记录](verification.md)。

复核日期：2026-12-01。范围为 `docs/final-review.md` 的四项发现，以及 `docs/final-fixes.md` 所述修复在当前工作区的实现。基线为 `ea7511d` 加本轮未提交修复；本次只新增本报告，没有修改业务代码、下载依赖、操作应用数据库、重置消费进度或部署服务。

## 结论

四项发现均已关闭。没有发现这些修复引入的、需要阻止本轮交付的相关回归。

| 原发现 | 复核结果与证据 |
| --- | --- |
| 死信重放在目标不可路由时仍 ACK 原副本 | 已关闭。`cmd/replay/main.go` 调用 `messaging.ReplayDead`；`internal/messaging/replay.go:53` 使用 mandatory 发布，等待确认后检查 basic.return，失败路径在第 72 行 NACK/requeue，仅成功路径在第 77 行 ACK。当前所锁定 AMQP 驱动按通道顺序把 return 放入缓冲通知后处理 confirm；单次只处理一条重放，确认不会错配。真实 RabbitMQ 回归已独立通过，覆盖删除目标队列后保留原死信、重建后成功重放、正文与事件 ID 保持及重试次数归零。 |
| 行为请求省略时间后无法稳定重试 | 已关闭。`internal/core/behavior.go:26` 拒绝非正时间，保持既有一小时窗口和一分钟未来偏差校验。显式时间不再被服务端改写；数据库既有 actor 命名空间和载荷冲突校验仍保留。`docs/openapi.yaml` 同步 required/minimum，浏览器与 smoke 客户端显式传时间。`TestBehaviorRequiresStableExplicitTimestamp` 已独立通过，验证零时间两次均拒绝、时钟前进后同一显式时间仍产生相同持久化载荷。 |
| 导航响应乱序造成旧列表与游标覆盖 | 已关闭。`web/app.js:22` 的 reset 会取消旧请求并立即发出新请求；每次请求捕获模式和递增代次，成功渲染、错误展示和 finally 恢复状态均校验代次。两个 Node 回归已独立通过，故意让旧传输忽略取消，覆盖旧成功最后返回、旧失败不能清除新 busy 状态、下一页只携带当前模式游标。 |
| `.env` 加载晚于调试/指标监听配置读取 | 已关闭。API 在 `cmd/api/main.go:28` 加载配置，之后启动 debug；Worker 和 Consumer 在各自第 23 行加载配置，之后读取并启动 metrics。三个入口测试均独立通过：临时 `.env` 的非法监听地址先触发对应错误，没有先落入无效数据库 DSN。 |

## 本次实际验证

在项目根目录执行，禁止 Go 联网，RabbitMQ 测试使用唯一前缀的独立测试队列：

```powershell
$env:GOPROXY='off'
$env:GOTOOLCHAIN='local'
$env:FLOWFEED_TEST_RABBIT='amqp://flowfeed:flowfeed_dev@127.0.0.1:5672/'
go test ./internal/core ./cmd/api ./cmd/worker ./cmd/consumer ./cmd/replay -count=1
go test ./internal/messaging -run '^TestReplayUnroutableRetainsDeadMessageIntegration$' -count=1 -v
node --test web/app_test.js
node --check web/app.js
```

全部通过；RabbitMQ 回归明确执行并 PASS，Node 共 2 项、2 项通过。`cmd/replay` 无入口包测试，其核心恢复逻辑由真实 RabbitMQ 回归覆盖。

本次没有重复全量 MySQL/Redis/Kafka 联调、Linux race、镜像构建或最终容器 smoke；这些由主任务在最终工作区集中执行，证据见 `docs/verification.md`。未将本轮未执行的检查写成通过。
