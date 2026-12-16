# 发现、私信与实时失效通知

2026-12-02 独立实现。未复制参考项目代码，未增加 Go 依赖。所有接口沿用既有 Cookie/Bearer 鉴权、写请求 Origin 校验、JSON 边界和中文错误。

## 推荐与搜索

`GET /api/v1/recommendations?limit=12&cursor=…` 返回既有 `Page`。首屏合并最新 1,000 条、关注作者最新 100 条、近期互动作者 50 条及近一小时正热度 100 条。按作品 ID 去重，排除本人过去 24 小时已持久化曝光的作品，优先保留后三路的候选，最多取 1,000 条。游客没有身份曝光历史。最多 200 条活跃互动推导作者兴趣，结合关注、衰减新鲜度和公开互动量评分。排序后，在存在其他作者候选时避免连续展示同一作者。

规则分数为 `log1p(3*likes + 4*favorites + 5*comments + 0.2*views) + 4/(1+ageHours/6) + 0.75*min(4,authorInteractions) + 2*isFollowing`。负计数按 0 展示。规则可解释，但没有离线效果评估，不宣称机器学习、全库召回或效果优于基线。

游客仅共享排序后的 ID，缓存键为 `recommend:guest:v1`，有效期取首页缓存和 5 秒中的较短者并向下抖动。登录用户独立召回。候选数超过单页大小时，创建 5 分钟、最多 1,000 个 ID 的快照。快照绑定 viewer，严格游标包含快照 ID 和位置；跨 viewer 使用返回 403。每页重新走既有批量卡片组装：查询当前内容状态和请求本人的互动，不缓存个人点赞/收藏。已删作品被跳过，快照不会令内容复活。Redis 和本机有界缓存保存同一份 ID 快照；失效、驱逐或跨实例且 Redis 不可用可能返回 410，需要刷新。

`GET /api/v1/search?q=…&limit=12&cursor=…` 搜索标题和介绍的字面子串，支持中文。输入限 1～80 字，`%`、`_`、`!` 按字面匹配，不作为通配符。游标与搜索词绑定，采用 `(published_at,id)` 排他分页；删除仍经既有批量可见性校验。它是 SQL `LIKE` 基线，没有全文索引或搜索引擎，不能声称大库扫描成本固定。搜索和推荐各有进程内来源限流。

## 私信

只支持一对一文本，不支持附件、群聊、撤回和外部消息发送。新消息要求双方当前互相关注；历史消息在取消关注后仍可由参与者读取。消息最长 2,000 字，去除首尾空白，拒绝控制字符；请求必须带稳定 `request_id`。

| 方法/路径 | 契约 |
|---|---|
| GET `/api/v1/me/conversations?cursor=&limit=` | `{items:[{peer,last_message,unread_count}],next_cursor,has_more,total_unread}`；游标是上页最后消息 ID |
| GET `/api/v1/me/message-summary` | `{unread_count}`；给全局徽标使用，不为一个未读数查询整份会话聚合 |
| GET `/api/v1/users/{id}/messages?before_id=&limit=` | `{items:DirectMessage[],next_before_id,has_more}`，ID 倒序，只有当前账号与该 peer 的消息 |
| POST `/api/v1/users/{id}/messages` | `{body,request_id}` → 201 `DirectMessage`；非互关 403，同 ID 不同内容/目标 409 |
| POST `/api/v1/users/{id}/messages/read` | `{through_id}`；只标对方发给本人的、ID 不大于该水位的消息 |

`DirectMessage` 为 `{id,sender_id,recipient_id,body,created_at,read}`。重复同请求返回原消息，不产生第二条消息；即使后来取消关注，原回执仍可重放。事务内检查关系、写消息与两位参与者的实时事件；事件写失败则整个事务回滚。会话按最后消息 ID 分页，新消息可能改变位置，刷新会话列表以重新获得最新状态；不宣称是固定会话快照。

## SSE 与可靠补偿

`GET /api/v1/events` 通过 Cookie 认证，不接受 URL 参数或 URL 中的 token。事件为 `snapshot`、`notification`、`message`，数据只有 `{cursor}`，作用是通知客户端重新读取权威 API，不能拿事件数量直接累加未读数。

- 每用户最多 3 个连接、每 API 进程总计最多 512 个连接。连接占满返回 429。
- 一个 API 进程共用一个 Redis Pub/Sub 订阅；唤醒通道容量为 1，突发事件合并，不缓存私信内容。
- 每位用户有持久的 `realtime_heads` 行，在事务内加锁分配序列。事件使用 `(user_id,id)` 主键，避免全局自增 ID 提前分配、晚提交导致游标漏读。
- 私信涉及两个用户，按用户 ID 顺序锁定头记录，降低交叉发送死锁风险。发送消息和落通知在分配业务表自增 ID 前先取得这些锁，直到提交才释放，保证同参与者的业务 ID 与提交顺序一致，保护 `before_id` 分页和 `through_id` 已读栅栏。已读操作同样先取锁，旧通知入口复用此协议。
- Redis 发布发生在提交后，失败不撤销已经提交的消息/通知。收到唤醒后先复验会话；15 秒心跳也会补查持久事件并复验会话。Redis 故障或进程重启后可根据 `Last-Event-ID` 补回失效通知。
- 标读有实际变化才追加新事件，消息/通知最大 ID 不变也能同步其他标签页的未读数。重复无变化标读不追加。
- 响应使用 `ResponseController.Flush` 和滚动写超时，不依赖中间件实现 `Flusher`；客户端断开取消查询与订阅。

当前没有自动清理消息和实时事件：保留期限必须与审计/重连需求一并确定，不能贸然删除重放证据。重连积压超过 500 个事件时直接发送当前水位的 snapshot，前端同时刷新通知与会话；它们只是失效提示，因此合并不会丢失数据库中的业务数据。正常增量最多读取五批，尾部继续积压时同样以 snapshot 收敛，不会每五百条等待一个心跳。空闲连接的会话撤销在最多 15 秒的下一次心跳复验生效，有唤醒时先复验再读事件。此实现是单机/有限实例的工程基线，没有做连接容量认证。

## 集成

SQL 迁移为 `007_discovery_social.sql`，新表：`direct_messages`、`realtime_heads`、`realtime_events`。测试清理顺序须在 `users` 前删除这些表中行。

API 构造 `hub := realtime.New(redisClient)`、`go hub.Run(ctx)`，`repo.SetRealtimeNotifier(hub.Notify)`，Server 的 `Stream` 指向 hub。Worker 也设置 notifier；它只发布唤醒，不需要运行订阅。HTTP 注册 `registerDiscoveryRoutes` 和 `registerSocialRoutes`。

## 本模块验证

最终集成更新：下方为独立开发阶段记录；后续主 agent 已配真实 MySQL、Redis、RabbitMQ、Kafka 完成全量测试与 Linux race，包含此前待运行用例，0 SKIP。扩展 HTTP 冒烟实际验证互关私信/读水位及 Worker→Redis→API 的 SSE 唤醒，8 秒期限早于 15 秒 SQL 后备轮询。证据见 [集成](evidence/vue-upgrade-integration-2026-12-02.log)、[race](evidence/vue-upgrade-race-2026-12-02.log)、[smoke](evidence/vue-upgrade-smoke-2026-12-02.log)。新 Vue 页面完整浏览器验收仍未完成。

### 模块开发阶段记录

- `go test ./internal/core ./internal/feed ./internal/storage/mysql ./internal/realtime ./internal/httpapi -count=1`：通过；真实 MySQL/Redis 环境未设置，集成用例明确跳过，留主 agent 统一串行运行。
- 同五包 `go vet`：通过。
- 核心/Feed/HTTP/Hub 行为回归覆盖参数、快照身份/失效、作者打散、删内容后继续分页、搜索游标绑定、私信权限、Cookie Origin、SSE 中间件刷新/回放/连接上限。
- 待主 agent 统一运行的真实用例：并发私信重放/冲突/已读栅栏、实时游标提交顺序与通知原子性、字面搜索和曝光过滤、Redis 跨实例唤醒。不得将跳过计为集成通过。

### 业务 ID 提交顺序补验

独立审查发现：只在写实时事件前加锁，不能保护更早分配的消息/通知自增 ID。两个事务可能先分配较小 ID、却在较大 ID 提交后才提交，造成游标漏读或已读栅栏包含未见消息。本轮已将加锁点前移到业务 ID 分配之前。

主 agent 授予独占 `flowfeed_test` 窗口后，实际执行五项真实 SQL 用例全部 PASS、无跳过，覆盖两种业务 ID 顺序、原私信幂等/权限/栅栏、实时事件顺序及搜索曝光。新增回归通过真实 SQL driver 包装器，在第二事务到达头锁 SQL 时观测自增分配状态，无需依赖 sleep 猜测执行时序。

使用 Go `-overlay` 仅为测试编译器恢复旧锁顺序，两项回归分别确定 FAIL；固定代码重新执行五项全部 PASS。生产源文件始终未切回旧逻辑，临时 overlay 文件已删除。证据为 `docs/evidence/social-id-order-red-2026-12-02.log` 与 `social-id-order-green-2026-12-02.log`。Redis 跨实例用例仍留主 agent 的最终全套验收。
