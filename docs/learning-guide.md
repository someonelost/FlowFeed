# 源码导读与掌握标准

项目的学习单位是一条可以验证的业务链路。每次先运行，再阅读调用路径，最后主动改变条件并解释结果。面试材料只记录自己能够复现的行为和实测数据。

## 第一条链路：从注册到登录

阅读顺序：`internal/httpapi/server.go` → `handlers.go` 的 register/login → `internal/core/auth.go`、`password.go` → `internal/storage/mysql/users.go`。

需要掌握：HTTP 输入为何限长；用户名、密码与显示名的边界；密码哈希和会话摘要解决的不同问题；同一个密码为何得到不同哈希；数据库为什么不保存明文令牌；注销如何撤销会话。

实验：两次用相同密码注册不同用户，比较保存的密码字段；登录后调用 `/me`，退出后重用旧令牌；分别用 Cookie 和 Bearer 请求写接口，观察 Origin 限制。

能独立回答：账户不存在与密码错误为什么返回相同错误；密码计算为什么也需要限流；单实例 IP 限流在多个 API 实例下有什么边界。

## 第二条链路：发布与可靠投递

阅读顺序：`frontend/src/composables/useUpload.ts` → `internal/httpapi/resumable.go` → `internal/core/upload.go` / `internal/media/resumable.go` → `core.PublishVideoOnce` → MySQL 发布事务 → Outbox → `internal/messaging/dispatcher.go` → `feed.Processor.fanout`。

画出每一步的持久状态：预算已预留、分片已写、元数据已提交、固定路径合并完成、视频与 Outbox 已提交、代理确认、Inbox 已写入。分别说明进程在每一步退出会发生什么；区分“上传完成”和“作品发布”。

实验：暂停 RabbitMQ 后发布，确认业务记录与 Outbox；恢复代理后观察投递。找出“代理确认后、Outbox ACK 前”的重复窗口，解释唯一键和幂等记录如何处理。

能独立回答：为什么不能先发消息再提交业务；为什么发布确认与消费确认不能相互替代；租约解决什么问题，owner 约束防止什么错误。

## 第三条链路：复合游标与 SQL

阅读顺序：`internal/feed/cursor.go` → `Engine.timeline` → MySQL `videoQuery` → `migrations/001_init.sql` 的视频索引。

手写下一页条件：先比较发布时间，时间相同再比较 ID。使用几条同时间作品验证排序；第一页之后插入新视频，确认继续往旧内容走；删除一条候选作品，观察扫描游标仍前进。

使用 `EXPLAIN` 或 `EXPLAIN ANALYZE` 检查查询，记录真实扫描行数、排序与耗时。对比 OFFSET 和游标时保持数据集、投影字段、索引、冷热缓存及页位置一致。

能独立回答：只有时间戳游标为什么不够；复合游标是否等同于数据库快照；为什么深页优化不能用首页压测证明；什么时候出现空页但仍有 continuation。

## 第四条链路：缓存

阅读 `Engine.candidates`、`assemble`、`load`、`cache.go`、`redis.go`。

分别列出索引、卡片、计数和用户互动状态的变化频率与共享范围。检查缓存键是否包含必要条件；确认当前用户的点赞状态不进入公共卡片缓存。

实验：并发请求相同未命中索引；比较数据库调用次数。停止 Redis 后读取；恢复 Redis 并删除作品，确认旧卡片不能授权内容可见性。记录 Redis 不可用时的延迟，而不是只看 HTTP 200。

能独立回答：请求合并与缓存锁的范围；批量读取如何减少网络往返；为何删除卡片不等于删除全部索引；缓存失效失败是否应把已提交写操作报告成失败。

## 第五条链路：推拉结合

阅读 `RoutingRepository`、MySQL routing、`Engine.Following`、`Processor.fanout` 和 backfill。

用较低阈值构造普通作者和大作者，观察普通作者有粉丝 Inbox 写入，大作者走拉取。解释同一页如何合并、去重和排序。取消关注后保留旧 Inbox，确认查询仍过滤。

实验：关注之前已经发布的作者；发布与关注并发；粉丝跨过阈值后又下降；重复处理一个分发批次。区分“事件最终处理”与“关注写请求立即返回内容”两种语义。

能独立回答：写放大怎样随粉丝数变化；大作者永久提升的收益与成本；新关注历史回填为什么需要上限；为什么阈值应通过负载与资源预算确定。

## 第六条链路：互动与幂等

当前 HTTP 链路为 `core.SubmitReaction` → MySQL `AcceptReaction` → reaction.requested Outbox → Rabbit Worker `ApplyReactionCommand` → 派生 `ApplyCounter` / `ApplyNotification`。`core.React` / `SetReaction` 是内部同步基线，不是现行 HTTP 写路径。

构造命令 pending 时马上取消、同 request_id 重试/改载荷、反向命令先执行、作品删除后执行等情况。检查最新意图、持久事实、回执终态、派生事件数量和最终计数。说明命令版本、唯一约束、行锁、事务幂等标记分别负责哪一层；不能把 202 回执误讲成公共计数已更新。

能独立回答：为什么设置 `active=true` 比无条件 `+1` 更容易重试；为什么 signed counter 不能在每次写入时截断；消费者在数据库提交后 ACK 前退出会发生什么。

## 第七条链路：Kafka 与热榜

阅读行为上报 → `RecordBehavior` → Kafka Dispatcher → `RunConsumer` → `BehaviorProcessor` → SQL 分钟桶与 Redis Lua → `Hot`。

保持同一行为 ID、时间与载荷重试，确认只产生一次数据库效果；修改载荷检查冲突。暂停消费者，观察待处理事件；恢复并检查消费进度、热度和播放数。热榜取第一页后产生新热度，确认下一页仍属于原快照；超过有效期返回 410。

能独立回答：分区键与局部顺序；处理成功与 offset 提交的窗口；事件时间与接收时间的区别；分钟桶与严格最近 3600 秒的区别；为何当前仍需要 SQL 检查点；为何不能宣称跨 MySQL/Redis exactly-once。

## 第八条链路：规则推荐与搜索

阅读 `internal/feed/recommend.go` → `internal/storage/mysql/discovery.go` → 既有批量卡片组装。推荐从最新 1000 条召回，最多 200 条互动形成作者兴趣，结合关注/新鲜度/公开计数与作者打散；搜索仅视频标题/描述字面 `LIKE`，不是用户名搜索或全文引擎。

实验：同一快照翻页中插入/删除作品、换账号重用推荐游标、曝光后刷新、搜索 `%_!`、换词复用旧游标。解释异步曝光为什么不能保证瞬时去重、有限召回为什么不能称全站最优、LIMIT 为什么不代表扫描成本固定。推荐效果需要数据与指标，不用“采用推荐算法”替代效果评估。

## 第九条链路：私信、SSE 与提交顺序

阅读 `internal/core/social.go` → `storage/mysql/social.go` / `consumers.go` → `realtime` → `httpapi/events.go` → `frontend/src/stores/activity.ts`。新发私信要求互关，稳定编号幂等；SSE 只传失效水位，列表与未读来自权威 API。

重点画出两个事务“先分配较小自增 ID、却较晚提交”的反例，解释为何只锁实时事件序列不够。当前在分配消息/通知业务 ID 前锁用户 realtime head，并与已读共用锁顺序。读 `social_order_test.go` 的确定性回归，复述错误如何导致分页漏读或水位越过未见数据。

实验：重复发送/冲突载荷、取消互关后重放原回执、第三账号读取、只标对方→本人、Redis 暂停后心跳补偿、连接重放与 snapshot、撤销会话。区分持久 SQL 事件和易失 Redis 唤醒，说明重连不能按事件数累加未读。客户端账号 epoch 解决的是迟到响应归属，不能代替服务器授权。

## 第十条链路：Vue、媒体恢复与观测

从 `frontend/src/main.ts` → router → Pinia → 页面/composable → `api.ts` 跟踪一次请求；再从 `web/embed.go` 和 `handler.go` 理解生产入口。先 `pnpm build` 再编译 Go，确认 history 深链接可刷新、缺失静态文件仍为 404；旧原生页面不再作为另一套正式实现学习。

上传实验：收一片后刷新并重选原文件、相同片重试、改片摘要、SQL 回滚后恢复、完成文件丢失修复、取消清理失败、发布响应丢失后保持 request_id。说明接收 24h、每用户 3 任务与持久字节/对象预算各限制什么，以及为什么合并仍需额外临时磁盘、浏览器整文件哈希不是恒定 4 MiB 内存。

观测从 `internal/platform/observability.go` → Prometheus → Grafana 查询。解释为何用路由模式标签，业务 p95 为何排除 SSE，采样失败为何要保留最后成功时间，播放 startup 为何仅是 play→playing 代理值。看板没有样本不能补成真实零；本地启动看板不等于容量认证或生产告警闭环。

## 性能与故障定位

先固定测试目标：接口吞吐、分发完成时间、消费延迟或窗口聚合开销。一个压测不能同时证明所有指标。

每份记录至少包含：提交版本、OS/CPU/内存、Docker 资源、Go 版本、各服务版本、数据规模、作者粉丝分布、预热方式、并发/到达速率、时长、错误率、p50/p95/p99、数据库与消息积压、客户端瓶颈。

Go 分析从 CPU、内存、goroutine、阻塞和锁竞争入手。当前应用不默认公开 pprof；需要时在受限的本地诊断入口增加采样，勿直接对公网开放。数据库先检查执行计划和连接池；消息先区分生产失败、消费失败、处理慢和提交慢。

## 求职讲解练习

用三分钟解释产品功能、在线/异步数据流、最关键的两项取舍和验证方法。随后分别准备：一次 SQL 优化、一次并发正确性问题、一次消息恢复实验、一次架构取舍。讲解顺序为问题、证据、方案、验证、仍存在的限制。

以下能力需要真实完成后才能写进简历：某个 QPS 或延迟数字、容量提升倍数、故障恢复时间、部署环境、K8s 实践、RPC/服务治理、生产运行经验。当前没有实现的技术不能因为知道概念就算作项目经历。
