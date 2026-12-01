# 故障实验与恢复验证

以下实验只用于自己的本地联调环境。使用既有测试账号与自有视频，不删除数据卷，不对共享服务操作。开始前完成迁移，并确认 API、Dispatcher、Worker、Consumer 正在运行。每次只注入一个故障，记录时间、事件 ID、HTTP 结果、日志和数据库状态。

这些是可复现步骤，不代表所有实验已经执行通过。应把实际输出另行保存，尤其要区分“HTTP 成功”和“异步任务最终完成”。

## 1．Redis 不可用

先读取发现流、关注流与热榜，保存响应，再执行：

```powershell
docker compose stop redis
```

再次读取。期望在线查询能够回源 MySQL，已提交写操作不因为缓存失效失败被误报失败；响应可能更慢。删除一条本人视频后再次读取，旧卡片缓存不能使已删除内容重新出现。

```powershell
docker compose start redis
```

继续验证热榜和后续行为。当前热榜依赖 SQL 持久检查点修复结果，不保证每个 Redis 分钟桶自动完整重建。热榜快照若只在故障前 Redis 中存在、当前进程也没有副本，旧游标可能返回 410，应刷新第一页。

观察项：HTTP 错误率、延迟、MySQL 查询量、Redis 超时日志及数据可见性。不能只记录“接口返回 200”。

## 2．RabbitMQ 中断与 Outbox

```powershell
docker compose stop rabbitmq
```

用页面发布视频、点赞或关注。期望核心写请求在 MySQL 正常时可以提交，Outbox 中保留未投递事件；异步计数、通知、普通作者关注流会延迟。

```powershell
docker compose start rabbitmq
```

观察 Dispatcher 重连、Outbox 投递、Worker 恢复。等待任务处理后核对最终计数、Inbox 和通知。短期故障应在有限尝试内恢复；如果消息已进入终态，不能声称一定自动恢复，需要受控处理。

可通过 RabbitMQ 管理页查看 `flowfeed.tasks.v1`、`flowfeed.tasks.retry.v1` 和 `flowfeed.tasks.dead.v1`。不要在不理解载荷和幂等窗口时随意 purge 或批量重放。

## 3．消费者重启

原生 Go 方式：在 Worker 终端按 Ctrl+C；容器方式：

```powershell
docker compose --profile app stop worker
```

保持 Dispatcher 运行，制造几次可追踪的互动。确认任务积压，再恢复：

```powershell
docker compose --profile app start worker
```

原生方式重新运行 `go run ./cmd/worker`。期望恢复处理且最终效果正确；计数、通知的幂等是分别维护的，部分完成后重试不能重复已提交效果。

Kafka Consumer 同理：

```powershell
docker compose --profile app stop consumer
docker compose --profile app start consumer
```

原生方式关闭并重启 Consumer 终端。暂停时上报稳定 ID 的行为事件；恢复后检查 `behavior_events`、`heat_buckets` 和播放计数。未提交 offset 可能重新读取，数据库幂等应阻止重复效果。

## 4．Kafka 中断

```powershell
docker compose stop kafka
```

继续浏览并产生登录用户的播放行为，确认 API 接受意味着行为 Outbox 已提交。Kafka 不可用时 Dispatcher 保留事件与错误记录。Kafka Consumer 进程是否退出应检查日志；当前命令退出后需要进程管理器或手动重启，不能仅启动 broker 就假定消费者仍存活。

```powershell
docker compose start kafka
```

恢复 Consumer，确认积压回落。Kafka 的同视频分区局部顺序不等于业务时间顺序；Outbox 重试仍可能改变事件抵达先后。

## 5．业务幂等与载荷冲突

登录获得 Bearer 令牌，固定一个行为 ID、视频 ID、种类、时长与 `occurred_at`，向 `/api/v1/behaviors` 重发相同 JSON。期望重复请求被接受，而数据库仅有一份相应效果。保持 ID 不变、修改其他载荷，期望 409。

测试时不要把当前时间重新生成到同一 ID 的重试中。`occurred_at` 必须为正的显式时间，省略、零或负值返回 400；重试使用首次相同的事件 ID 与时间。

点赞和关注分别重复发送 `active=true`。第一条改变状态，后续返回 `changed=false`；不能每次都新增一份计数事件。

## 6．游标与并发变化

以 `limit=1` 请求发现流，保存 `next_cursor`；插入新作品后继续使用旧游标，检查没有回到新插入头部。构造同一毫秒发布的数据，验证 ID tie-break。删除候选作品后继续翻页，检查是否跳过已删除作品且游标继续前进。

热榜保存第一页游标后再产生互动。下一页保持原快照顺序；超过 60 秒继续旧游标，期望 410，而不是无提示地换一份榜单造成重复或漏项。

## 7．真实存储回归

```powershell
$env:FLOWFEED_TEST_REDIS = '127.0.0.1:6379'
go test ./internal/feed -run Redis -v
```

MySQL 集成使用独立 `flowfeed_test`，测试会清空其 FlowFeed 表：

```powershell
$env:FLOWFEED_TEST_DSN = 'flowfeed:flowfeed_dev@tcp(127.0.0.1:3306)/flowfeed_test?charset=utf8mb4&parseTime=true'
go test ./internal/storage/mysql -run Integration -v
```

记录实际通过、失败、跳过的测试，不能把默认跳过解读为外部服务验证通过。

## 记录模板

| 字段 | 内容 |
|---|---|
| 版本、机器、服务配置 | Git commit、OS/CPU/内存、Docker 资源、数据库/代理版本 |
| 初始条件 | 账号、作品、关系、任务数量与可用组件 |
| 注入与恢复 | 命令、开始/恢复时间、是否重启消费者 |
| 证据 | 请求结果、事件 ID、日志、SQL、队列与 offset |
| 正确性 | 是否丢失、重复、顺序变化，计数与状态是否收敛 |
| 代价 | 延迟、积压、恢复时间、资源消耗 |
| 结论边界 | 这次实验能证明什么，仍不能证明什么 |

`docker compose stop/start` 保留命名卷。`down -v` 会删除持久数据，不属于这些实验的步骤。
