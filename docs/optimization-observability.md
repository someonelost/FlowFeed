# O4：可诊断监控优化

2026-12-02。独立实现并接入现有四进程，没有新增 Go 依赖、exporter、Docker 镜像或下载。业务真值、消息投递与消费语义不变。

## 已接入的观测

| 范围 | 指标与语义 | 运行接线 |
|---|---|---|
| Dispatcher | `flowfeed_dispatch_operations_total`、操作延迟直方图、按目标在途发布 | `RunDispatcherWithConfig` 的 observation 回调；标签只接受 rabbit/kafka、四种操作和有限结果；started 不计入完成延迟，结束后在途减回 |
| SQL 连接池 | open/in_use/idle、连接上限、累计等待次数/等待秒数 | 四个进程注册 `db.Stats`；scrape 只读驱动本机计数，不发 SQL，也不把这些计数当 SQL 可用性探针 |
| Redis 缓存 | `flowfeed_cache_operations_total` 的 get hit/miss/error、set/delete/projection 结果 | API/Worker/Consumer 使用包装器；只输出固定类别，不输出 key、用户 ID、视频 ID 或游标 |
| Feed 回源 | `flowfeed_feed_source_duration_seconds` 的 count/sum/bucket | 在实际执行的索引 leader、批量作者/计数、权威作品/个人互动、热榜全量恢复处记录；共享 flight followers 不重复计数 |
| Rabbit | work/retry/dead 三类队列的 ready/unacked | 通过已启用 Management API，只读当前应用的三条固定队列；凭据和 vhost 使用已安装 AMQP 驱动的 URI 解析及默认规则 |
| Kafka | consumer lag、分区数、尚无提交分区数 | 已安装 kafka-go 的 metadata、OffsetFetch 与 ListOffsets API；固定配置的 topic 和既有 group `flowfeed.heat.v1` |
| 采样新鲜度 | 每个 broker 最近检查/成功时间、最新采样状态、累计失败次数 | Dispatcher 每 15 秒；API 复用同一采样器每 30 秒供 `/statusz`；单次总超时 5 秒，两代理独立刷新 |

关键 SQL 回源计数只覆盖上表的 Feed 读取位置，不等于整个应用的 SQL QPS。缓存 miss 计数按请求键计算，合并后的实际源读取按批次计算，二者不应直接画等号。索引类别包含首页和后页，没有从哈希 key 中反推 viewer 或分页内容。

缓存包装保留底层可选 `projectionCache` 能力；普通缓存不会被伪装为支持投影，Redis 热榜也不会因为加监控而悄然退回全量 SQL 路径。观测代码不移除内容可见性校验或更改缓存 TTL。

## 真实积压与未知状态

Rabbit 三条队列全部成功读到 ready/unacked 后才发布新的样本；缺字段、HTTP/权限错误、超时均标失败，不用 0 覆盖旧值。HTTP body 有大小上限，不跟随重定向，错误日志不包含密码或原始管理响应。

Kafka lag 为**已保留范围内日志末尾与已提交 next offset 的差**，不是处理速率，也不保证等于经过压缩/事务过滤后的物理消息条数。先读 commit、后读日志末尾，减少消费者推进造成的“commit 超过先前末尾”假象；这些 API 不是跨 broker 原子快照，采样仍有时间偏差。

本项目 consumer 的起点是 `kafka.FirstOffset`。某分区 commit 为 -1 时，从该分区最早保留 offset 起算，同时 `missing_commits` 加一，不把 -1 当成真实 lag。遗漏分区、协议错误、commit 落在当前保留范围之外均标采样失败，不静默夹成 0；单 topic 最多观测 256 个分区。

首次成功前不输出假定的队列深度/lag。后续失败保留最后一个完整成功样本，并明确标出失败与成功时间。自身有限操作计数器可以从真实起始值 0 初始化；这与为未知 broker gauge 补 0 不同。

## 配置、看板与健康状态

- 新增 `RABBIT_MANAGEMENT_URL`，本机默认 `http://127.0.0.1:15672`，Compose 使用容器内部 `http://rabbitmq:15672`。账号/密码复用 AMQP URL；省略 userinfo 或只给用户名时与驱动 guest 默认保持一致。
- `DISPATCH_RABBIT_WORKERS` / `DISPATCH_KAFKA_WORKERS` 默认各 1，范围 1～8；没有放开无界发布并发。
- Dispatcher 指标端口本机默认 `127.0.0.1:9093`，Compose 内监听 `:9093`，只发布到本机。Prometheus 配置新增 `dispatcher`，总计四个应用抓取目标。
- 看板从 18 扩到 **31 个面板**，保留中文名称、数值图例和正确比例坐标。新增投递、SQL 池、缓存、实际源读取及真实 broker 积压；broker 图表固定 `job="dispatcher"`，不把 API 的第二份低频采样求和翻倍。
- 后台处理错误面板仅查询其 Worker/Consumer 所有者，避免 API 暴露的无关零值混入。
- 告警从 6 扩到 **9 条**：新增 broker 采样持续失败、采样陈旧、Rabbit 死信。没有据此声明生产阈值/SLO或外部通知闭环，也没有随意设定 Kafka 容量阈值。
- `/statusz` 的 SQL/Redis 背景探针和只读报告属于 O6；本模块提供 broker/Outbox 快照并在 API 接线。broker 不可达只使背景状态降级，不因网络不可达阻止 API 启动。监控配置语法无效仍会明确失败。

直方图增加 10/30 秒桶以覆盖 Dispatcher 发布超时附近的观察，其余既有桶保留。所有指标在进程重启后重置，历史由 Prometheus 保留。

## 已执行的检查

```powershell
go test ./internal/platform ./internal/feed -run 'Test(Diagnostic|KafkaMonitor|BrokerSampling|BrokerMonitor|RabbitMonitor|Observed|DispatcherWorkerConfig)' -count=20
go vet ./internal/platform ./internal/feed ./cmd/api ./cmd/worker ./cmd/consumer ./cmd/dispatcher
docker compose --profile app --profile observability config --quiet
docker compose exec -T prometheus promtool check config /etc/prometheus/prometheus.yml
```

- 9 项新增顶层窄测重复 20 次通过：并发指标配平/有限标签、AMQP 默认兼容、offset 计算与异常拒绝、失败保留旧值/未知不补零、HTTP 取消、配置上下界、投影能力保留、分键命中结果、合并 leader 回源只记一次。
- Go vet、Compose 配置和 Prometheus 配置/9 条告警语法通过。当前应用进程未由本 agent 重建部署，Prometheus 新 target 是否实际 up 留主 agent 统一验收。
- 使用临时 Go probe，读取本机既有 Rabbit/Kafka：三队列六个深度均为真实 0；Kafka 3 分区、lag 0、missing commits 0；两个 broker 采样均成功。只读日志在 `bin/monitor-opt-live.log`；临时 probe 源码已删除，没有建队列/topic、改 offset 或写业务数据。
- 全套真实服务/race、最终产物与 31 面板浏览器验收由主 agent 统一完成；不把上述窄测和只读采样冒充已完成部署或全故障矩阵。
