# 组件状态与能力诊断

日期：2026-12-02。本模块仅增加运维诊断，不改变发布/互动事务、消息消费或媒体处理逻辑，不引入新依赖。

## 三个端点的语义

| 端点 | 意义 | HTTP 结果 |
|---|---|---|
| `GET /healthz` | 当前 HTTP 进程可以响应 | 与原实现一致，正常返回 200；不依赖 MySQL/Redis/MQ |
| `GET /readyz` | 在线 API 的关键 SQL 依赖可达 | 与原实现一致，1 秒 SQL Ping 预算；SQL 故障返回 503 |
| `GET /statusz` | 读取 API 进程已采样的组件与能力快照 | 200 表示报告生成成功，必须查看 JSON 中的状态；不把报告 HTTP 200 当成整个系统正常 |

`/statusz` 使用 `Cache-Control: no-store`。它不查询全库 COUNT、不连接消息代理，也不在请求中等待 SQL/Redis 探测。没有注入采样器的组件返回 `unknown`，不会用初始零值伪装已验证健康。

## 数据来源与状态

`platform.NewStatusReporter(StatusProbes{...})` 提供 `Run(ctx)`、`Refresh(ctx)` 和 `Report(ctx)`：

- `Run` 在后台每 5 秒探测 SQL/Redis，两个探针共享 500ms 的 context 预算，并向下传递退出/取消。实际探针须遵守 context；错误文本立即丢弃。
- 同时只允许一个后台 Run 和一次 Refresh，重复调用不会堆叠采样器。
- `Report` 只读取小型内存快照；消息代理和 Outbox 采样由既有观测模块提供。采样超过 90 秒、尚未产生样本或未接入时返回 `unknown`。
- `DependencyObservation` 包含 Enabled、OK、CheckedAt、LastSuccess；时间统一为 Unix 秒。`BacklogObservation` 另外包含 Pending、Terminal 和 OldestSeconds。
- 失败采样保留最近成功的数值及时间，但组件状态会标为失败；读者能区分真实零值和从未成功采样。非法计数、非有限数和不合理时间不标为健康。
- 诊断报告只含固定组件、固定原因码、时间和计数。不包含 DSN、代理地址、密码、SQL、事件正文或原始驱动错误。

组件固定为 `mysql`、`redis`、`rabbitmq`、`kafka`、`media`、`outbox`，状态为 `up`、`degraded`、`unavailable`、`unknown`。其中 media 反映已有媒体写入保护开关，不声称验证磁盘剩余容量或完整上传；Outbox 新鲜样本出现终态失败或最老等待超过 60 秒时标为 degraded，与现有等待阈值保持一致。

API 复用同一套只读 broker 采样实现，以较低频率在后台取得自己的观察结果；Dispatcher 的指标仍由 Dispatcher 采集。报告不跨进程解析 Prometheus 文本。具体采样启动和配置由观测模块接入，缺少实际来源时依然保持 unknown。

## 能力边界

| 能力键 | 判断口径 |
|---|---|
| `online_requests` | 依赖 SQL；SQL 不可用则 unavailable，样本未知则 unknown |
| `reliable_command_acceptance` | 依赖 SQL；Redis/Rabbit/Kafka 故障不阻断可靠命令接收 |
| `cached_reads` | SQL 可用时仍能读；Redis 不可用/未知则 degraded，提示使用回源能力 |
| `async_delivery` | SQL、Rabbit/Kafka 可达性与 Outbox 采样；有失败/超时积压则 degraded，缺样本则 unknown |
| `media_uploads` | SQL 加媒体写入保护开关；停写时 unavailable，不影响其他可靠命令接收 |
| `realtime_wakeup` | SQL 加 Redis；Redis 不可用时 degraded，仍可由持久事件/心跳补查 |

`async_delivery` 表达投递路径的观察，不保证每个 Worker/Consumer 正在完成业务，也不把 broker 可达等同于没有消费积压。Kafka lag、Rabbit ready/unacked/DLQ 等仍需结合独立指标查看。整体报告的 scope 为 api；组件未知或降级时不会把整体标为完全正常，但 `/readyz` 保持独立的在线接入语义。

SQL 探测沿用可达性 Ping，不执行试写事务，因此能力状态表示当前依赖条件下该路径可提供的程度，不是对所有表权限、磁盘容量或业务事务成功率的逐项证明。实际写失败仍由接口错误和对应监控定位。

## 接入

API 入口构造一次 reporter，SQL/Redis 使用现有客户端，快照回调读取 Metrics 的并发安全状态；启动一次 `go reporter.Run(ctx)`，再把 `reporter.Report` 赋给 `httpapi.Server.Diagnostics`。不要在每个请求中构造和启动 Run。

完整入口、后台 broker 采样及最终真实环境验收由主 agent 与观测模块集成。本模块未改变 cmd 入口、Compose 或数据库数据。

## 已执行的模块验收

- 平台 8 个顶层状态行为回归、HTTP 3 个顶层回归，原生重复 20 次通过。日志：`bin/status-opt-native.log`。
- 覆盖健康与显式零值、未知/过期/无效样本、Redis/MQ 故障保留 SQL 可靠接收、终态/超时积压、媒体停写、超时/取消、重复采样抑制，以及诊断不触发重复 I/O。
- HTTP 回归实际通过 `/statusz` 路由验证 no-store 与 JSON，SQL 故障 readyz=503、healthz=200；原始敏感错误不会进入响应。
- `go vet ./internal/platform ./internal/httpapi` 与所改文件 whitespace 检查通过。
- 使用已有 Go 镜像和依赖缓存、禁网只读挂载，Linux `go test -race -p=2 ./internal/platform ./internal/httpapi -run '^TestStatus' -count=20` 通过，未报告数据竞态。日志：`bin/status-opt-linux-race.log`。
- 上述模块测试不等同于全工程、真实中间件或生产容量验收。入口接线、真实采样与 `/statusz` 运行面由主 agent 最终统一验证。
