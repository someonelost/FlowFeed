# 完整实现独立审查

> 历史阶段记录：本文涉及的 `web/*.js` 页面实现和 Node 测试属于 Vue 迁移前快照，旧文件已移除。当前正式源码为 `frontend/`，构建入口为 `web/dist/`；最新能力与验收边界见 [Vue 升级说明](vue3-product-upgrade.md) 和 [验证记录](verification.md)。

范围：本轮新增 B 项目的完整代码、共享契约、设计、部署和各模块复核报告。审查只读生产代码；本报告是本 agent 的唯一文件修改。没有下载、修改业务数据、重置消费进度或执行部署。审查基线为 `ea7511d` 及随后工作区内的 telemetry/debug 改动。

## 结论

业务核心和跨模块契约总体一致：资源 ID/actor 参数顺序已经统一；写操作的状态迁移和 Outbox 同事务；计数、通知、行为分别做事务内幂等；当前可见性检查不依赖旧卡片缓存；关注流有生产仓库的选择性拉取与 sticky 路由；热榜使用固定快照，分页跳过已删除作品；持久化和单机部署边界有明确说明。

在最终交付前，建议处理下面两项正确性问题。其余两项属于较小的演示/配置问题，也给出明确触发条件。

## Important：死信重放可能丢掉唯一消息副本

位置：`cmd/replay/main.go:42`、`cmd/replay/main.go:58`。

触发：重放时目标 `flowfeed.tasks.v1` 已不存在，例如维护误删队列或拓扑重建尚未完成。代码以 `mandatory=false` 向默认交换机发布，只等待 publisher confirm。RabbitMQ 会确认不可路由发布，随后 replay ACK 原 DLQ 消息，导致新任务未入队、旧副本也被移除。生产 `RabbitPublisher` 已实现 mandatory/basic.return 识别，但恢复工具没有复用该保证。

最小修复：复用生产的确认发布逻辑，或在 replay 中开启 mandatory、注册并检查 basic.return，只有成功路由并确认后才 ACK DLQ。不可路由时 NACK/requeue 原消息。回归测试应移除独立测试目标队列，证明 DLQ 原副本仍保留。

## Important：允许省略时间的行为请求不能按事件 ID 稳定重试

位置：`internal/core/behavior.go:23` 到 `internal/core/behavior.go:25`，以及 `internal/storage/mysql/consumers.go` 的载荷哈希比较。

触发：客户端按 OpenAPI 合法请求 `{"id":"stable-id","video_id":1,"kind":"view"}`，省略/传零 occurred_at。首次调用补入时刻 T1，稍后完全相同的请求补入 T2；数据库幂等哈希包含该时间，因此第二次返回 409，而不是相同请求成功。响应的 server_time 是另一处重新取值，并不能让客户端取得第一次准确的有效事件时间。明确“建议始终传稳定时间”不能改变目前接口允许省略时间的行为。

最小修复可二选一：要求正的显式 occurred_at，并更新验证、schema、文档及测试；或以原请求身份计算幂等键/载荷身份，仅首次请求选择并持久化服务端时间，之后复用。需要测试相同外部 ID、零时间、前进的服务端时钟仍能得到预期的重试结果；变更真实业务字段仍须返回冲突。

## Minor：导航快速切换会显示旧列表并混用游标

位置：`web/app.js:20`、`web/app.js:22`。

触发：发现流正在请求时切换热榜。导航先更新 `state.mode` 和标题，但 `load(true)` 因 busy 立即返回；原发现流响应仍被渲染在热榜标题下，且把发现游标写回 state。后续“加载更多”把旧游标传给新接口，可能得到 400。慢网络更容易复现。

修复建议：捕获每次请求的模式和代次，切换时取消旧请求或丢弃旧代次响应，并保证最新 reset 请求实际发出。也可在请求期间暂时禁用导航，但要保持交互反馈。

## Minor：配置文件中的调试/指标地址读取顺序错误

位置：`cmd/api/main.go:28`、`cmd/worker/main.go:24`、`cmd/consumer/main.go:24`。

三个入口均先读取 DEBUG_ADDR 或 METRICS_ADDR，后执行会加载 `.env` 的 `platform.Load()`。因此 `.env.example` 中建议的 DEBUG_ADDR 配置和原生进程自定义 METRICS_ADDR 不生效；由外部环境或 Compose 传入则生效。

修复建议：先调用 Load，再启动调试/telemetry server。验证可以在独立环境文件中设置回环端口并检查实际监听地址。

## 验证与非问题边界

本 agent 实际执行 `GOPROXY=off GOTOOLCHAIN=local go test ./internal/core ./internal/feed ./internal/httpapi ./internal/messaging ./internal/platform -count=1`，通过。这次没有配置 broker/Redis 集成变量，不把被跳过的集成测试算作新的真实联调证据；真实联调和 Linux race 证据由父 agent 另行记录。

SQL 热榜检查点的聚合成本、每次卡片读取的权威内容检查、15 秒缓存可见性延迟、当前公开媒体生命周期、sticky 模式暂不自动降级、单节点基础设施均已明确记录，不作为未声明功能的缺陷。它们需要保留在学习与性能说明里。尚未看到凭据或用户文本通过 JSON/HTML 暴露的可复现漏洞；业务参数使用 SQL 绑定，浏览器用户文本使用 textContent，公开管理 API 未出现。
