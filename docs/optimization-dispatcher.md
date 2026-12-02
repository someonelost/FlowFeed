# Dispatcher 目标隔离与有限并发

日期：2026-12-02。本文记录本轮独立实现，不引入新依赖或消息组件；未提交 Git，未更改共享暂存区。

## 问题与实现

原 Dispatcher 一次领取一行，再在同一循环中投递 RabbitMQ 或 Kafka。某个代理连接/确认等待会阻塞该循环，因此另一目标也要等待。

现在按目标运行独立发布槽：默认 Rabbit **1** 个、Kafka **1** 个，每个目标允许 **1～8** 个，进程总上限 **16**。一个槽只领取一行，立即发布和结算，不先领大批放入内存队列等待。每槽有本次运行随机前缀、目标和槽编号组成的独立 lease owner。

- `domain.TargetOutboxRepository` 是新小接口，基础 `Repository` 的 37 个方法不变。
- MySQL `ClaimOutboxTarget` 在同一 SQL 事务内按已有 `outbox.target` 筛选，并沿用 `FOR UPDATE SKIP LOCKED` 领取及租约写入。
- 原 `ClaimOutbox` 保留不限定目标的语义，兼容现有仓储消费者和测试。
- 原 `RunDispatcher` 签名保留，默认启用两个隔离的槽；可通过 `RunDispatcherWithConfig` 调整目标并发和观测回调。
- 缺少按目标领取能力的仓储会明确报错，不降级为混合领取后在内存分流。
- RabbitPublisher 保存可变的 channel/confirm 状态，不能由多个槽共享。每个 Rabbit 槽使用独立 publisher；Kafka 共享支持并发写入的 writer。

最初实现利用现有 target 字段；主集成的真实 SQL 验收随后发现旧索引会扩大领取锁范围，现已按下面的实测结果增加迁移 008 和有序索引。目标隔离仍不等于扫描成本恒定。

## 主集成发现与有序领取索引

原四槽并发测试在真实 MySQL 连续 **30/30** 轮因空领取失败。复查有两层问题，不能混为一个：

1. `SKIP LOCKED` 允许暂时没有可领取行，一次调用非空并不是仓储契约。并发回归现按生产槽的轮询语义，以有界轮次验证全部事件最终被唯一领取，并保留跨目标、owner、ACK 和重复效果断言；另一用例明确锁住唯一 Rabbit 候选，验证 Rabbit 空返回合法且 Kafka 继续推进。
2. 旧 `ix_outbox_due=(terminal,delivered_at,next_at,lease_until)` 不匹配 `ORDER BY next_at,id`，实际 EXPLAIN 有 `Using filesort`。新增的确定性回归保持第一个 LIMIT 1 查询事务不提交，此时仍有七个 Rabbit 候选，第二槽却返回空，证明存在过宽候选锁。该回归在修复前明确 FAIL，并非仅修改不合理断言。

`008_outbox_target_index.sql` 新增 `ix_outbox_target_due=(target,terminal,delivered_at,next_at,id,lease_until)`：等值前缀后按 next_at/id 顺序取候选，lease_until 为残余资格条件。只加索引仍有间歇锁范围失败，因此目标领取显式 `FORCE INDEX (ix_outbox_target_due)` 固定这一有序访问路径；无目标的旧接口继续保留原路径和旧索引。该选择用于限制 LIMIT 领取的锁足迹，不是宣称该索引在任意数据分布都拥有固定查询成本。

生产查询与锁范围回归共用同一个 SQL 构造函数。最终 EXPLAIN 选中目标索引且没有 filesort；持有第一行事务时第二槽能领取其他行，目标间互不误领，旧 owner 不能结算被重新领取的租约。

**部署需先执行迁移再启动新版 Dispatcher。** 索引迁移没有修改既有 SQL 文件，checksum 历史保持不变。SQL 测试 helper 已改用正式 `platform.Migrate` 账本机制，保留其余 fixture 清理，避免每个测试手工重放非幂等 CREATE INDEX。本模块只在主 agent 授权的 `flowfeed_test` 运行，未修改业务库。

证据保留：

- [原并发失败 30 轮](evidence/optimization-outbox-before-2026-12-02.log)、[旧 EXPLAIN](evidence/optimization-outbox-plan-before-2026-12-02.log)。
- [过宽锁确定性红回归](evidence/optimization-outbox-lockscope-red-2026-12-02.log)。
- [只加索引仍失败的中间记录](evidence/optimization-outbox-index-only-2026-12-02.log)，保留中间失败，不把它作为完成证据。
- [最终 3 项真实 SQL 重复 100 轮](evidence/optimization-outbox-after-2026-12-02.log)、[最终 EXPLAIN 与迁移状态](evidence/optimization-outbox-plan-after-2026-12-02.log)。
- [真实 MySQL Linux race 重复 20 轮](evidence/optimization-outbox-race-2026-12-02.log)，三项共 60 次 PASS，无跳过或竞态报告。

## 租约与失败语义

租约保持 **30s**，领取 SQL 最多 **5s**，发布最多 **10s**，ACK/失败结算最多 **5s**，保留额外余量。它们是明确常量，避免暴露独立参数后出现超时总额大于租约的组合。

代理确认后才尝试 ACK Outbox。确认成功但 SQL ACK 失败时，不误记为“代理发送失败”；该租约仍会到期，后续可能重复发送，继续依赖消费幂等。发布失败沿用指数退避和现有最多 12 次后的终态保留逻辑。租约过期或 owner 错误仍由 MySQL 拒绝 ACK/失败更新。

进程取消会等待槽退出并关闭所属 publisher；取消中的消息不额外增加 attempts，保留租约至到期恢复。调度停顿或故障仍可能超过时间预算，本实现不承诺跨系统 exactly-once。

数据库入队目前只接受 rabbit/kafka。若有人直接修改数据库产生未知 target，此 Dispatcher 不会把它误投给其他代理，需根据 Outbox 积压/诊断修复。已领取行的 JSON target 与槽不符时不会发布，会写失败诊断并依现有次数治理。

增加同一目标并发后，不保证跨槽发送先后。Kafka 仍按 video ID 选分区，不能把分区内消费顺序解释为跨生产者的业务全序；命令版本、带符号计数和行为幂等仍是正确性依据。默认每目标一个槽，未预设吞吐提升数字。

## 观测接入契约

`DispatcherConfig.OnObservation` 接收 `DispatchObservation`。回调可由不同槽并发调用，必须线程安全、不阻塞：

| 字段 | 范围 |
|---|---|
| `Target` | rabbit / kafka |
| `Operation` | claim / publish / ack / retry |
| `Outcome` | started（仅 publish）、ok、empty（仅 claim）、error |
| `Duration` | 当前操作耗时；started 只用于标记开始，不应计入完成延迟 |

事件 ID、owner、代理错误正文仅进入结构化日志，不进入指标标签。publish started 可增加在途数，后续 ok/error 减少；主动取消也会产生对应的 publish error 结束观察，但不会写 FailOutbox，监控应结合进程状态判断。

## 验证

- Dispatcher 的 8 个顶层行为测试通过，含双向代理阻塞隔离、5 槽并发上限和不预领等待任务、取消清理、领取返回时已取消则不再开始发布、指数退避/owner、已确认但 ACK SQL 失败、目标载荷不符、无能力仓储明确拒绝。取消后不再发起发布的回归曾确定 FAIL，增加发布前取消检查后通过。
- MySQL 不支持的 target 在访问数据库前被拒绝的单元回归通过；相关包 `go vet` 通过。
- 主集成授权独占 `flowfeed_test` 后，最终三项真实 MySQL 用例（并发唯一领取/owner/旧接口兼容、跨目标跳锁/过期 owner、有序 LIMIT 锁范围/EXPLAIN）重复 **100 轮全通过**，共 300 次 PASS、0 FAIL/SKIP；不能推导生产吞吐或所有调度情况的一次领取非空保证。
- 最终 8 项顶层 Dispatcher 测试以原生 Go 重复运行 20 次通过；通过已有 Go 镜像、只读源码/模块缓存、禁网运行 Linux `go test -race -p=2 ./internal/messaging -run Dispatcher -count=20` 也成功退出，未报告数据竞态。单元隔离证据不能代替两个真实代理故障时的整套应用验收。

主 agent 负责入口配置、指标展示与最终全量验收；本模块没有修改 cmd、platform、Compose 或共享说明。追加的真实 SQL Linux race 三项重复 20 轮成功退出；已向主 agent 释放共享测试库独占窗口。
