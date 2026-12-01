# 消息链路真实联调与修复

本报告针对 `internal/messaging`；独立编写实现和测试，未下载依赖、未读取或复用参考项目代码，未修改其他业务模块。

## Kafka 消费停滞的根因

真实环境出现 Outbox 已投递、Kafka topic 已有事件、Consumer 进程仍运行，但 MySQL 热度桶为空。检查 broker group 信息发现：`flowfeed.heat.v1` 状态为 Stable、成员数为 1，却没有分区分配。

消费组在 topic 尚未建立时先加入，得到空 assignment；随后生产者自动创建 topic。原 Reader 未开启分区变更监听，无法重新分配。进一步的真实回归测试证明：仅开启 `WatchPartitionChanges` 仍不足以解决所有首次建 topic 的时序；客户端 watcher 初次读取元数据时可能已经看到新分区，而当前 assignment 仍为空。

修复：消费进程在加入 group 前循环确认目标 topic 的分区已在 broker 元数据中可见，之后开启分区监听，处理后续新增分区；使用上下文和网络 deadline 保证取消。原有历史事件与消费 offset 不需要重置。旧进程必须用新代码重建并重启。

## 可靠性改进

- Kafka 提取消息遇到暂时错误时记录错误并重试，不立即退出。
- 保持 handler 成功之后才提交 offset；数据库临时故障重试同一条记录，后续记录不能越过它。
- 严格校验行为事件字段；格式错误或 handler 返回永久 `ErrInvalid` 时，先持久投递 `.dead` 隔离 topic，再提交原记录，防止坏数据卡住分区。
- 隔离 topic 发布前也等待元数据建立，避免首次隔离时出现 Unknown Topic Or Partition 而退出。
- RabbitMQ 初始投递、重试及死信投递都开启 mandatory 并检查 basic.return。publisher confirm 成功本身并不证明消息被路由到队列，不能据此错误确认 Outbox。
- RabbitMQ 测试通过可注入的队列拓扑使用独立测试队列，不抢占业务 Worker 的消息。

## 验证

以下真实服务命令已成功执行（2026-12-01，本地 Docker MySQL、Redis、RabbitMQ、Kafka 环境）：

```powershell
$env:GOPROXY = 'off'
$env:GOTOOLCHAIN = 'local'
$env:FLOWFEED_TEST_KAFKA = '127.0.0.1:9092'
$env:FLOWFEED_TEST_RABBIT = 'amqp://flowfeed:flowfeed_dev@127.0.0.1:5672/'
go test ./internal/messaging -count=1 -v
go vet ./internal/messaging
```

两项单元测试、三项真实 broker 集成测试通过：

1. 消费者先启动、topic 后建立仍能接收记录。
2. handler 临时失败重试，成功前 broker 查询不到已提交的正 offset，成功后 offset 正确提交。
3. 同一分区的坏数据被隔离，后续有效消息继续处理。
4. RabbitMQ confirm、手动 ACK、TTL 重试、五次失败进入 DLQ。
5. 队列在声明后被移除，broker 仍 confirm 的不可路由消息会被识别为失败。

Kafka 集成测试使用带时间戳的独立 `flowfeed.test.*` topic/group；RabbitMQ 测试使用独立队列并在结束时清理。不重置应用 topic、offset 或业务表。Kafka 的测试 topic/group 作为测试证据暂保留，可由维护者按 `flowfeed.test.*` 的明确范围清理。

这些测试验证 broker 与消息控制流程，不能代替整个 API→Outbox→Kafka→MySQL→Redis 的最终端到端验收；后者由主集成流程另外记录。没有宣称跨系统 exactly-once 或虚构吞吐量。
