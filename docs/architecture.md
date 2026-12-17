# STRATA · 叠境架构

四个 Go 进程共用领域模型和存储契约。启动与验证步骤见 [README](../README.md)。

## 从哪里开始读

| 入口 | 沿着代码读下去 | 能回答的问题 |
|---|---|---|
| [页面路由](../frontend/src/router.ts) | [FeedView](../frontend/src/views/FeedView.vue) → [useFeed](../frontend/src/composables/useFeed.ts) → [api.ts](../frontend/src/api.ts) | 五个频道如何复用同一个播放器，切换后如何请求下一页 |
| [API 装配](../cmd/api/main.go) | [路由与中间件](../internal/httpapi/server.go) → [业务服务](../internal/core/service.go) 或 [Feed 引擎](../internal/feed/engine.go) → [MySQL](../internal/storage/mysql/) | 请求经过哪些校验，谁负责写入和读取 |
| [领域契约](../internal/domain/repository.go) | [迁移脚本](../migrations/) → [事务事件](../internal/storage/mysql/outbox.go) → [投递器](../internal/messaging/dispatcher.go) → [消费处理器](../internal/feed/processor.go) | 为什么发布成功后关注流、计数和通知可能稍后出现 |
| [启动拓扑](../compose.yaml) | [统一构建](../scripts/build.mjs) · [持续集成](../.github/workflows/go.yml) · [监控采集](../deploy/observability/prometheus.yml) | 如何形成可运行版本，如何检查各个进程 |

## 接口与实现边界

- HTTP 路由统一注册，账号与关系、时间线、作品、互动分别在 `internal/httpapi/{handlers,timeline,videos,interactions}.go`。简版用户资料由 `Core.UserSummary` 统一查询并清除私有字段。简单只读查询仍允许直接使用存储接口。
- `domain.RequestStore` 显式要求发布、互动接收和社区读接口。Worker 单独负责互动命令的执行。账号扩展、上传等可选能力保留原有兼容路径。
- [时间线](../internal/feed/engine.go) 获取候选，[卡片组装](../internal/feed/cards.go) 按视频 ID 集合合并并发请求。作者和计数的只读结果按值复制，作品可见性和用户互动单独读取。新增可变嵌套字段时须重新评估共享边界。

## 运行边界

应用采用模块化单体架构。API、Dispatcher、Rabbit Worker、Kafka Consumer 分别部署，通过 MySQL、RabbitMQ 和 Kafka 协作。

```mermaid
flowchart LR
  Web[Vue 3 + TypeScript] -->|HTTP| API[Go API]
  API -->|页面和脚本| Web
  API -->|分片与媒体访问| Files[(媒体卷)]
  API --> Core[Core / Feed]
  Core --> SQL[(MySQL)]
  Core --> Redis[(Redis)]
  SQL --> Dispatch[Outbox Dispatcher]
  Dispatch --> Rabbit[RabbitMQ]
  Dispatch --> Kafka[Kafka]
  Rabbit --> Worker[Task Worker]
  Kafka --> Consumer[Behavior Consumer]
  Worker --> SQL
  Worker --> Redis
  Consumer --> SQL
  Consumer --> Redis
  API --> Hub[进程内实时 Hub]
  Hub <--> Redis
  SQL --> Events[持久实时失效事件]
  Events --> API
  API -->|SSE 刷新提示| Web
```

MySQL 是业务真值。Redis 保存投影与短期查询结果；故障时允许回源，但延迟会增加。API 写入不直接依赖消息代理可用：发布等业务状态与 Outbox 同事务提交；互动请求保存可靠命令与 Outbox，由 Worker 异步物化事实。Dispatcher 后续投递。

## 当前进程与部署分工

四个常驻进程各有启动入口。其余六个 Go 命令用于迁移、维护和验收。

| 进程 | 入口 | 输入与输出 | 职责与边界 |
|---|---|---|---|
| API | `cmd/api/main.go` | 浏览器 HTTP/Cookie、媒体分片、SSE；访问 MySQL、Redis、媒体卷 | 处理在线请求、提供 Vue 静态资源和媒体、读取 Feed、接收可靠命令；启动只读核验迁移账本并执行周期清理；历史媒体导入由维护命令显式执行，不在请求内等待 MQ 消费完成 |
| Dispatcher | `cmd/dispatcher/main.go` | 从 MySQL Outbox 领取事件，投递 RabbitMQ 或 Kafka | Rabbit/Kafka 按目标独立领取和投递，各自 1～8 个有界工作槽；发布确认、租约、退避、终态与独立 9093 指标；定向索引约束锁扫描 |
| Rabbit Worker | `cmd/worker/main.go` | RabbitMQ 业务任务；写 MySQL/Redis，发布实时唤醒 | 互动事实物化、计数、通知、普通作者分发和关注回填；任务成功才 ACK，不承接用户 HTTP |
| Kafka Consumer | `cmd/consumer/main.go` | Kafka 行为事件；写 MySQL，再推进 Redis 热度投影 | 行为幂等入库、分钟桶/热度版本、播放统计和投影恢复；数据库处理成功后提交 offset |

API、Dispatcher、Worker、Consumer 共用一个 Go module、同一套领域/SQL 代码和同一业务数据库。它们可以分别运行与配置资源，但没有业务服务自治、RPC、服务注册中心或按服务独占数据库。进程分离不等于完成业务微服务。

MySQL、Redis、RabbitMQ、Kafka 是四类基础设施；Prometheus、Grafana 是两类监控基础设施。Compose 目前每类单实例。Vue 构建产物嵌在 API 中，不需要另一个常驻 Node 服务。主要本机入口是 API `8080`、Prometheus `9090`、Grafana `3000`；Dispatcher/Worker/Consumer 指标端口是 `9093`/`9091`/`9094`。四个进程均有 SQL 池诊断，真实 broker 积压由后台采样。

| 辅助命令 | 用途 | 是否常驻 |
|---|---|---|
| `cmd/migrate` | 显式执行带版本/校验和/互斥/脏状态保护的 SQL 迁移；应用不自动改表 | 否 |
| `cmd/maintenance` | 默认 dry-run、有界维护和保留幂等证据的载荷压缩 | 否 |
| `cmd/replay` | 有界地重放 Rabbit 死信，保留失败诊断与原副本安全 | 否 |
| `cmd/smoke` | 通过真实 HTTP 和中间件验证业务链路 | 否 |
| `cmd/load` | 有界 HTTP 负载采样，结果受数据和运行条件约束 | 否 |
| `cmd/dbbench` | 独立实验库中比较深翻页 SQL 与执行计划 | 否 |

`migrate`、`replay` 是运维操作，`smoke` 会创建专用验收数据，`dbbench` 使用独立实验库；它们不是在线请求必须经过的服务。

## 模块责任

| 模块 | 负责 | 不应负责 |
|---|---|---|
| `core` | 身份校验、输入边界、资源归属、业务写入口 | HTTP 状态码、消息协议 |
| `domain` | 模型、错误、仓储契约、共享热度计算 | SQL 与框架类型 |
| `feed` | 排序、分页、候选合并、卡片组装、缓存和异步业务处理器 | Rabbit ACK、Kafka offset 提交 |
| `storage/mysql` | 原子数据变更、事务事件、幂等记录、SQL 查询 | 浏览器交互 |
| `messaging` | 连接、投递确认、重试、ACK/offset | 具体 Feed 选择规则 |
| `httpapi` | 路由、认证上下文、JSON/媒体输入、错误映射 | 在接口层拼接数据库操作绕过业务不变量 |
| `media` | 存储抽象、本地文件校验与访问 | 账号密码及推荐排序 |
| `realtime` | 有界 SSE 订阅、Redis 提交后唤醒 | 保存私信正文、替代 MySQL 事件真值 |
| `platform` | 配置、SQL/Redis 客户端、信号与进程生命周期、指标和诊断 | 推荐业务决策、绕过仓储直接改业务状态 |
| `localhttp` | 为本地开发工具约束回环 HTTP 请求 | 线上业务路由和登录授权 |
| `frontend` | Vue 路由、账号/视图状态、播放器及接口交互 | 代替服务器授权、在共享状态泄漏其他账号数据 |

调用路径取决于请求类型。发布、关注和私信等写入由 `core` 校验业务约束，列表和排序交给 `feed`。[评论列表](../internal/core/content.go) 在服务层处理分页和作者去重，HTTP 层负责游标编码及响应。事务边界在 MySQL 实现中。[仓储契约](../internal/domain/repository.go) 按调用方拆分，HTTP 层依赖 APIStore，核心服务依赖 RequestStore，任务、行为消费和投递分别依赖 TaskStore、BehaviorStore、OutboxStore。完整 Repository 用于适配器检查和测试替身。

## 业务分工与数据归属

这是同一应用内的责任边界，不表示下表各行已部署为独立微服务。SQL 事务和实际外键关系仍位于共享 MySQL。

| 业务范围 | 主要源码 | 持久数据 | 关键不变量 |
|---|---|---|---|
| 账号、资料、安全 | `core/auth.go`、`account.go`；`mysql/users.go`、`account.go` | `users`、`sessions` | 密码加盐派生、只存会话摘要、资源归属、旧密码校验与会话撤销；忘记密码后置 |
| 发布与作品 | `core/publishing.go`、`content.go`；`mysql/publishing.go`、`videos.go` | `videos`、`publish_requests`、`video_counts` | 媒体归属、发布重试身份、作品/初始计数/Outbox 同事务、软删除可见性 |
| 关系与关注流 | `core/community.go`；`feed/engine.go`、`processor.go`；`mysql/relations.go`、`routing.go` | `follows`、`author_delivery`、`feed_inbox` | 普通作者推、大作者拉、sticky 提升、批次与回填；读取时复核当前关注和内容状态 |
| 点赞、收藏、评论 | `core/content.go`；`mysql/reaction_commands.go`、`comments.go`、`consumers.go` | `reaction_intents`、`reaction_commands`、`reactions`、`comments`、`video_counts` | 202 只表示命令已接受；事实由 Worker 物化，本人读取覆盖最新待处理意图，重复消费不重复加计数 |
| 推荐与搜索 | `feed/recommend.go`；`mysql/discovery.go` | 查询 `videos`、`reactions`、`follows`、`behavior_events`、`heat_buckets`、`video_counts`；Redis/本机保存推荐快照 | 推荐与热榜独立，推荐快照绑定 viewer；搜索仅标题/描述字面匹配；没有 ML 或搜索引擎 |
| 行为与热榜 | `core/behavior.go`；`feed/hot.go`、`projection*.go`；`mysql/consumers.go`、`heat_projection.go` | `behavior_requests`、`behavior_events`、`heat_buckets`、`heat_projection` | 行为幂等、数据库版本与分钟桶原子提交，Redis 是可重建投影，快照分页保持稳定 |
| 通知、私信、实时提示 | `core/social.go`；`mysql/notification_center.go`、`social.go`；`realtime/hub.go` | `notifications`、`direct_messages`、`realtime_heads`、`realtime_events` | 所有者隔离、互关发送、请求幂等、方向性读水位；在业务 ID 分配前加锁保证提交顺序 |
| 上传与媒体账本 | `core/upload.go`、`media_budget.go`；`media/`；`mysql/upload.go`、`media_budget.go` | `upload_sessions`、`upload_parts`、`media_assets`、`media_usage`、`media_budget`；媒体卷 | 分片/全文件校验、预留转资产、同账号恢复、发布与回收共用引用栅栏；不删除仍被作品引用的文件 |
| 可靠投递与消费去重 | `messaging/`；`mysql/outbox.go` | `outbox`、`consumer_inbox` | 业务与事件同事务；确认后标记投递，消费者的去重标记和业务效果同事务 |

MySQL 中保存的“事实”和“派生读模型”也应区分：用户/作品/关系/互动事实、命令与原始行为是业务依据；Inbox、计数和分钟热度承担查询加速/聚合职责。它们虽然同在 MySQL，恢复和清理规则并不相同。Redis 不是这两类数据的唯一副本。

## 五条主要调用链

| 用户动作 | 主请求完成什么 | 后续协作与用户可见性 |
|---|---|---|
| 浏览推荐/最新/关注/热榜 | API → Feed Engine → Redis/批量 SQL → 当前 viewer 卡片 | 只返回当前可见作品；个人互动单独组装；推荐需要翻页时创建快照，热榜使用独立快照 |
| 上传并发布 | 浏览器 → 上传会话/分片/合并 → 发布事务保存作品、回执、Outbox | Dispatcher → Rabbit → Worker 分发/回填和派生效果；上传完成与作品发布分别幂等 |
| 点赞或收藏 | API 保存命令、最新意图版本、Outbox，返回 202 | Rabbit Worker 更新互动事实、完成命令并写派生事件；计数/通知最终一致，本人读取可反映待处理意图 |
| 播放/停留 | 浏览器业务行为 → API → 幂等请求与 Kafka 目标 Outbox | Dispatcher → Kafka Consumer → 耐久行为/计数/分钟热度 → Redis 投影；QoS 另走观测接口，不增加权威热度 |
| 发私信/产生通知 | 私信直接在 SQL 事务保存消息与双方实时失效事件；业务通知由 Worker 保存 | 提交后 Redis Pub/Sub 唤醒 API 的 SSE；浏览器收到失效提示后重新查权威列表；Redis 唤醒丢失由 SQL 心跳补查 |

Rabbit 的业务任务和 Kafka 的行为事件都先写入 MySQL Outbox，由 Dispatcher 投递。SSE 只提示客户端重新取数，私信正文通过授权的 HTTP 接口读取。

### 为什么点赞亮起后，其他人看到的计数可能稍后才变

下图展示点赞状态发生变化时的成功路径。回执、互动事实和公开计数分别在三个时点完成。

```mermaid
sequenceDiagram
  participant UI as 互动栏
  participant API as Go API
  participant DB as MySQL
  participant D as Dispatcher
  participant W as Rabbit Worker
  participant C as Kafka Consumer
  UI->>API: PUT 点赞，携带请求 ID 和期望状态
  API->>DB: 同事务保存命令、最新意图和 Outbox
  DB-->>API: 事务提交
  API-->>UI: 202 回执，前端显示期望状态
  D->>DB: 领取 reaction.requested
  D->>W: 经 RabbitMQ 交付命令
  W->>DB: 写互动事实、命令终态和两路派生事件
  par 公开互动
    D->>W: 经 RabbitMQ 交付 reaction.changed
    W->>DB: 幂等更新计数和通知
  and 热度
    D->>C: 经 Kafka 交付 behavior.recorded
    C->>DB: 更新行为记录和分钟热度
  end
```

前端收到待处理回执后最多追踪三次。命令被拒绝或被后续操作取代时，重新读取作品卡片。查询命令终态只能确认本人互动的处理结果，公开计数和热度仍由各自的消费流程推进。

## Vue 用户端与构建边界

正式页面源代码位于 `frontend/`，采用 Vue 3 Composition API、TypeScript、Vue Router 和 Pinia；`api.ts` 统一 JSON/二进制调用、中文错误与会话失效。Vite 构建输出 `web/dist/`，Go 仅嵌入这份产物。统一入口 `node scripts/build.mjs` 执行前端检查/测试/临时构建、来源与逐文件摘要、Go 检查及全部命令编译；失败恢复旧产物。Compose 从已验证 Linux 产物构建镜像，Dockerfile 不隐式重建前端。原生页面只保留历史记录，不是另一个正式入口。

页面路由包括推荐 `/`、最新 `/latest`、关注 `/following`、热榜 `/hot`、收藏 `/favorites`、主页 `/users/:id`、发布 `/publish`、通知 `/notifications`、安全设置 `/settings`、搜索 `/search` 和私信 `/messages/:id?`。分享详情为 `/?video=<id>`。Go 为前端 history 路由返回 SPA 入口，缺失的 API/媒体/静态资源仍是错误；带内容哈希的静态资源可长期缓存，入口文档使用 no-cache。

账号以递增 epoch 隔离异步结果，迟到响应仍须校验页面代次、账号与目标。`auth`、`ui`、`activity` 分别管理身份、全局交互和实时失效状态。浏览器通过 HttpOnly Cookie 随请求携带会话，Vue 不自行持久化令牌。

| 页面或组件 | 数据和协作 |
|---|---|
| `App`、`AuthDialog`、`SettingsView` | 路由进入时恢复会话，登录后返回目标页面。设置页负责密码及会话管理。账号变化会清除旧的互动状态与播放书签 |
| `FeedView`、`VideoPlayer`、`useDeckGesture` | 频道切换和翻页由 `useFeed` 管理。手势、键盘和点击切换当前作品，播放器单独上报观看行为和播放质量 |
| `InteractionRail`、`CommentsPanel`、`VideoCard` | 点赞和收藏由 `useReactions` 中的 Pinia store 跨页面协调。评论面板按作品加载，写入和删除分别重试 |
| `UploadView`、`useUpload` | 从文件预览进入校验、分片、合并和发布，发布成功后用作品 ID 打开详情，用户可直接查看刚发布的内容 |
| `ProfileView`、`SearchView` | 主页切换作品、关注和粉丝，搜索返回匹配作品。点选作品统一进入 Feed 详情，主页还可进入私信 |
| `NotificationsView`、`MessagesView` | `activity` 将 120 毫秒内的推送合并为刷新信号。消息页在滚动停下后检查可见范围，再推进已读水位 |

Feed 只挂载一个当前播放器。桌面最多展示两个相邻预览，有封面时用图片，否则预载视频元数据。接近末尾时预取下一页，按作品 ID 去重，并在有足够历史记录时裁剪远端旧卡片。关注和收藏返回时重新查询。其他频道可在 55 秒内回到同一历史项，复核当前作品后恢复位置。原生播放依赖浏览器解码能力。

## 在线读取

五个频道共用 [useFeed](../frontend/src/composables/useFeed.ts)，以下接口省略 `/api/v1`。各路候选最终都要组装成包含作品、作者、公开计数和本人互动状态的卡片。

| 频道 | GET 接口 | 数据来源与排序 | 翻页与刷新 |
|---|---|---|---|
| 推荐 | `/recommendations` | [多路召回](../internal/storage/mysql/discovery.go) → [打分后打散作者](../internal/feed/recommend.go) | 绑定访问者的快照位置，过期后从首屏开始 |
| 最新 | `/feed?mode=discover` | 公开作品按发布时间、ID 降序 | 排他复合游标，新发布作品在刷新首页后进入，可能有短缓存延迟 |
| 关注 | `/feed?mode=following` | [收件箱与拉取候选](../internal/storage/mysql/routing.go) 合并去重 | 登录后使用时间与 ID 游标。取关时重查关系，分发和回填存在异步延迟 |
| 热榜 | `/hot` | [近一小时热度](../internal/feed/hot.go) 降序，同分按 ID 降序 | 独立快照默认 60 秒，避免分数变化打乱当前翻页 |
| 收藏 | `/me/favorites` | [收藏事实与待处理意图](../internal/storage/mysql/videos.go) 合并，按作品发布时间排序 | 登录后使用时间与 ID 游标。取消收藏会从当前列表移除 |

`/api/v1/feed` 的时间流与作者流按 `published_at DESC, id DESC` 排序。下一页使用上页最后一个元组作为排他上界，不使用偏移量。时间与 ID 都必须大于零，格式严格校验。前端首页则调用独立的 `/api/v1/recommendations`，不把规则推荐当成时间流。评论使用自己的 `(created_at,id)` 游标；推荐、热榜、搜索和消息也各有游标契约，不能混用。

推荐与热榜复用[快照分页](../internal/feed/cursor.go)，各自独立保存排名。首批只取页大小加一。当一批候选至少一半已失效时，后续每批至少检查 64 条，游标指向第一条尚未返回的可见作品。下一页仍会重新确认可见性。在[稀疏快照回归测试](../internal/feed/recommend_test.go)中，1,000 条候选仅第 1、999、1,000 条可见，每页 1 条。取完三页的 `Videos` 调用从 1,001 次降至 19 次。这里统计的是测试仓储调用，不代表线上 SQL 延迟。

SQL 通过 `status`、作者及时间/ID 联合索引缩小扫描范围。游标减少深翻页的偏移扫描，但不等于所有查询自动变快；作者集合、JOIN、数据分布和实际执行计划仍需验证。

缓存分为索引、公开作者元数据、计数三类，寿命分别配置。首页索引默认 5s、后页 30s、作者 2m、计数 5s，写入加 0～10% 向下抖动；热榜 active/snapshot 单独为 15s/60s。作者缓存不再重复保存权威视频字段。共享卡片不缓存当前用户的点赞、收藏或关注状态。登录用户的私有查询用 UNION ALL 一次读取互动事实、待处理意图和对各作者的关注关系，按优先级让待处理意图覆盖旧事实；前端直接使用 `reaction.following`，不再为每次切换作者请求主页。请求批量获取视频、作者、计数、用户互动，避免按卡片逐条查询。索引及热榜快照的并发未命中使用进程内请求合并；这不是跨实例分布式锁。

每次组装卡片都会批量查询 MySQL 当前内容状态，避免已删除作品借旧缓存继续出现在 Feed。由此保留了一次权威读取成本。资料修改、新作品索引和异步计数可能受到短 TTL 影响，不承诺写后立即处处可见。

## 推荐与搜索

首屏从最新作品、关注作者作品、近期互动作者作品和近一小时正热度作品中分别取最多 1,000、100、50、100 条。合并去重，过滤已删除作品和登录用户过去 24 小时已持久化曝光的作品，优先保留后三路候选，再按发布时间和 ID 截取最多 1,000 条。异步曝光落库前可能短暂重复。评分结合最近最多 200 条活跃互动形成的作者兴趣、关注、新鲜度和公开计数。具体公式见 [推荐与搜索](discovery-social.md)。

按分数降序、同分按视频 ID 降序排序指针；线性扫描时将与上一条同作者的作品暂存，遇到不同作者后优先放回队首，最后追加剩余作品。`/latest` 可重新按时间浏览已曝光作品，不放宽推荐过滤。

游客可共享不超过 5 秒的公开排序 ID，登录用户单独召回。候选数超过本页大小时，才保存 5 分钟的访问者快照。后页重新检查删除和本人互动。Redis 与本机 LRU 缓存都可保存快照。跨用户游标返回 403，快照过期、驱逐或跨实例且无法读取时可能返回 410。

搜索仅匹配视频标题和描述，输入去空白后为 1～80 个 Unicode 字符，`%`、`_`、`!` 按字面处理。SQL `LIKE` 配合绑定搜索词的时间/ID 游标与现有卡片可见性检查；不搜索用户名，没有全文索引，返回数量有界不代表大库扫描成本固定。

## 关注流的推拉结合

普通作者发布事件由 Worker 分批读取粉丝，写入耐久 `feed_inbox`。每批有上限，后续批次通过确定性 ID 的 continuation 事件继续；重复投递不会重复插入 Inbox。

大作者采用拉取，避免一次发布写入全部粉丝。Worker 处理发布事件时根据粉丝数和已有标记决定是否晋升。晋升须先持久化 author_delivery.pull_mode 才能跳过推送，写入失败则重试。关注页仅根据已提交的标记走拉取分支。单纯跨越阈值或回落不会改变已有历史的可见深度。提升标记保持为拉取模式，使粉丝数下降后，历史上未推送的作品仍可读取。自动降级回推需要单独的数据迁移，当前不执行。

[FollowingPage](../internal/storage/mysql/routing.go) 在 MySQL 内将收件箱与拉取候选分别过滤、排序、限量，再通过 `UNION DISTINCT` 合并，最后按相同复合顺序取一页。组装卡片时复核关系，取关无需先批量删除旧收件箱。新关注后由 Worker 检查指定关系并回填历史，普通作者发布与回填在 Worker 完成前可能暂时不可见。

进程配置 `FANOUT_THRESHOLD` 和独立构造 Feed 的默认值均为 1000，取自 `domain.DefaultFanoutThreshold`。分发批次默认 200，新关注回填默认 50。这些是明确的演示参数，需要通过负载实验决定更合适的生产值。

收件箱分支以 `ix_feed_inbox_page` 的时间顺序驱动关联查询，逐条复核当前关注与作品状态。若失效记录密集，实际扫描仍可能超过页大小。拉取分支仍需对多个作者的候选排序。推荐候选查询只取排序所需的作品 ID、作者 ID、发布时间及评分输入，卡片组装时再批量取可见作品。

## 互动与可靠事件

点赞和收藏使用“设置期望状态”的命令接口，必须带稳定 request_id，返回 202 回执。入口保存命令、最新意图版本与 Outbox，不更新事实；Worker 校验数据库命令并异步处理。过时命令可合并，重复消息无重复效果。本人状态与收藏覆盖 pending 意图。事实、命令完成和派生 Outbox 同事务提交；状态查询只对所有者开放。详情见 [互动命令实现](../internal/storage/mysql/reaction_commands.go)。评论删除、视频删除在事务内重复核验所有者，防止只靠先前读取授权。

一次互动状态迁移会生成独立 Rabbit 业务任务和 Kafka 行为事件，分别承担异步计数/通知以及行为热度。二者具有不同事件 ID，不把一次业务变化误当成一个跨系统事务。

Outbox 投递流程：

1. 在业务事务中保存不可变事件。
2. Dispatcher 使用 `SKIP LOCKED` 领取到期行，并设置 owner 与租约。
3. Rabbit 等待发布确认；Kafka 等待写入结果。
4. 投递成功才标记已送达。失败记录错误与退避时间，第 12 次失败保留终态证据。确认根因已消除后，运维可按目标与原事件 ID 单条恢复并保留审计。

代理确认成功后、Outbox 标记前进程退出，会产生重复投递。消费者因此必须幂等。计数、通知、行为分别使用自己的 `consumer_inbox` 键，幂等标记与数据库效果在同一事务中提交。

内部计数允许暂时为负，读取展示再截断到零。这样反向状态事件先到时，后续正向事件仍可收敛；在写入时截断可能破坏最终结果。

Rabbit 任务处理成功后手动 ACK。失败转发至延迟重试队列，确认重试投递后再 ACK 原消息；超过上限进入死信队列。进入死信不表示问题自动解决，需要排查与受控重放。

Kafka 按视频 ID 选择分区。消费组每个已分配分区使用独立处理循环，在数据库处理成功或永久错误已写入隔离主题后才提交后继 offset。暂时性错误留在所在分区重试；重平衡停止旧代次。所需 offset 低于保留起点或高于末尾时，该分区停住并告警，不自动改 offset；其他分区仍可推进。并行处理不保证全局顺序，也不宣称跨 MySQL、Redis 的 exactly-once。

提交后的可选缓存失效使用 100ms 子上下文，行为投影写入使用 200ms 子上下文。索引、游客推荐和热榜首屏遇到损坏的缓存值会合并回源并尝试重填。翻页只使用与游标匹配且未过期的快照，远端异常时可尝试本机副本。两处都不可用时仍返回 410。

前端分别保存点赞和收藏的反馈。初次确认窗口结束后，切回作品或恢复页面可见时再核对未决命令，每次至多 4 条，最多保留 200 条。取消收藏被后续意图覆盖时按发布时间与 ID 逆序恢复作品，并保留当前播放项。重新进入收藏页也会核对未决命令，尚未翻到的作品按原游标加载。分享入口 `/?video=<id>` 核验返回的作品编号，再在本次翻页中持续排重。其他列表按自身的筛选条件加载，忽略分享参数。

## 行为与热榜

外部只接受登录用户的 `impression`、`view`、`watch`，点赞、收藏、评论热度由可信的业务状态迁移生成。外部行为 ID 按用户命名空间处理；相同 ID 与相同载荷可以重试，冲突载荷返回 409。重试应保留原 `occurred_at`。

时间使用 UTC Unix 毫秒。`occurred_at` 必须显式传入正值；上报允许近一小时的事件，最多一分钟未来偏差。省略或零时间返回 400，避免服务端补时导致相同事件重试的载荷身份变化。停留上报最多五分钟，但参与单次热度计算的停留最多 30 秒。

当前权重为曝光 0、播放 1、点赞 3、收藏 4、评论 5；停留按整秒数除以 5，最多 6 分。原始上报仍持久化；播放和有效停留各按账号、作品及服务端接收时间的 30 分钟窗口只贡献一次，取最先被消费的正分片段，后续更长片段不补差，排队超过 24 小时只留原始记录。历史累计不重算。这是抗重复贡献的产品规则，不是播放真实性证明或完整反作弊。

持久行为事务更新分钟桶与单行版本，提交后 Redis 以绝对桶值和连续版本推进投影。最近 60 个自然分钟组成窗口，包含当前尚未结束的分钟。窗口并集有短 TTL，首次结果形成默认 60 秒、最多 1000 项的不可变分页快照。排序按热度降序、视频 ID 降序。

active 结果刷新仅点查 SQL 版本，再校验 Redis 就绪水位和所有分钟桶哨兵；健康时不调用完整 SQL 聚合。缺失、断档或跨分钟无覆盖时，以一致性 SQL 事务读取版本和完整窗口桶，供当前响应并重建 Redis。generation 暂存分块附带原子过期，完整后发布，旧快照不能覆盖新版本。删除推进版本，SQL 快照在截断前过滤删除候选；已删内容的晚到行为不重入投影。共享 active 导入本地只保留原剩余寿命，避免跨实例延长导致新请求 410。

Redis 故障不会撤销已提交行为，SQL 仍可恢复；这不等于零 SQL 或后台全量历史重放。全局版本行有串行成本，窗口快照有扫描成本，必须通过后续负载测试量化。

## 私信与实时失效

私信为一对一文本，新发送要求互关，取消关注后双方仍可读取既有历史。每次发送带发送者范围内稳定 `request_id`，同目标/内容重试返回原消息，改变载荷返回冲突；不能因为响应丢失就生成新编号。消息写入、互关核验与两位参与者的实时失效事件同事务提交。

`direct_messages` 的历史按业务 ID 倒序，已读只覆盖对方发给本人且 `id <= through_id` 的记录；会话列表随最新消息变化，不是固定快照。消息、通知在分配业务自增 ID 之前取得相关用户 `realtime_heads` 锁，双用户按 ID 顺序加锁，并持有至提交。这样保护同参与者的业务 ID/提交顺序，避免较小 ID 晚提交后被翻页漏掉或被已读栅栏越过；只保证实时事件自身有序并不充分。

`GET /api/v1/events` 使用同源 Cookie；事件只携带 `{cursor}`，类型为 snapshot/notification/message，不包含私信正文。SQL 保存每用户持久事件序列，Redis Pub/Sub 只做提交后唤醒；15 秒心跳补查 SQL 并复验会话。每账号最多 3 条、每 API 进程最多 512 条连接，超过 500 条积压使用当前 snapshot 合并失效提示。撤销空闲会话可能等到下次心跳，未做连接容量认证。

客户端只维护一条账号连接，正常重连由 EventSource 处理；断连且页面可见时才每 30 秒回源兜底，恢复后停止兜底。提示会触发通知/私信权威 API 读取，不能以重放事件个数递增徽标。隐藏页面与账号变化会关闭旧连接，迟到响应不能污染下一账号。没有 WebSocket、群聊、附件、撤回或外部推送。

## 持久续传与媒体预算

上传协议由创建/复用、详情、活动列表、原始分片、完成和取消组成，旧整包 `/media` 保留兼容。MySQL `upload_sessions` / `upload_parts` 保存元数据，本地/共享卷保存内容。视频最大 128 MiB、封面最大 5 MiB，每片 4 MiB；服务端验证每片及整文件摘要、精确大小与实际 MIME。刷新后重新选择相同文件，只传服务端尚未确认的片，不永久保存浏览器文件权限。

创建会话预留完整持久字节和一个对象，最多 3 个未完成或待清理任务；默认每账号 1 GiB/1024 对象、全局 8 GiB/8192 对象，当前为代码常量而非可调容量配置。完成将预留转换为媒体 asset，不重复计费。会话接收期为 24 小时，不随分片续期；完成媒体和发布是两个独立状态。幂等合并采用固定路径，文件成功/SQL 提交失败可通过重试校验恢复；仍需要额外合并临时空间。

网络体先在事务外读入最多 4 MiB 缓冲，再持久锁会话写片；合并、预算转换、取消和清理使用约定锁顺序。两个进程内媒体槽限制缓冲/合并/旧上传并发，不是跨实例限流。未发布的完成媒体超过 24 小时可回收，发布与回收共用预算锁重新检查引用；常规回收保护当前生命周期内的作品引用。最后一次软删除满 7 天的媒体可通过[独立维护命令](optimization-retention.md)预览和回收，未知删除时间继续保护。旧上传也纳入账本，补偿失败会保守暂停新媒体写入并暴露指标，不能无限重试积累未计账文件。

该方案支持单机或共享媒体卷。多个 API 实例需要访问相同文件。浏览器对达到 8 MiB 的文件优先在 Worker 内计算指纹，仍可能整文件读取最多 128 MiB。尚无对象存储、转码/自动封面、媒体完整解码或恶意内容扫描。协议、终态与恢复限制详见 [续传说明](resumable-upload.md)。

## 观测与验证边界

Prometheus 配置了 API、Dispatcher、Worker 和 Kafka Consumer 四个采集目标，Grafana 预置看板。HTTP 使用路由模式与状态类别作有界标签，避免把账号、作品 ID 或搜索词放进标签。业务接口速率/错误率/延迟查询排除 SSE 长连接、遥测入口、静态与健康检查；SQL Outbox 积压由后台定时采样，保留最后成功时间与采样错误，避免每次 scrape 扫库。

播放 QoS 只接收有界的启动、卡顿、错误和帧数聚合，不接受任意标签、账号或视频 ID，也不更新权威热度。startup 为 `play()` 至 `playing` 的代理耗时，不是实际渲染首帧时间；浏览器采样可能缺失或被伪造，不能当成精确业务统计。指标重启会重置，Prometheus/Grafana 为本地单节点部署；没有告警外部投递和高可用保证。

[GitHub Actions](../.github/workflows/go.yml) 使用独立的数据库、队列与媒体目录运行竞态检测、构建和 HTTP 冒烟测试。

## 安全与运维边界

密码采用 PBKDF2-HMAC-SHA256，默认 600000 次迭代、随机盐和恒时比较。会话使用随机令牌，数据库只保存 SHA-256 摘要；Cookie 带 HttpOnly、SameSite，可配置 Secure。Cookie 写操作要求同源 Origin，Bearer 客户端可无 Origin。反向代理 TLS 终止场景需要明确受信外部来源配置。

JSON 严格限长、拒绝未知字段与多值；媒体检查类型、大小、所有者及路径。新发布在事务外用 FFmpeg 验证首个可解码视频帧。每次媒体读取都在 MySQL 检查仍有已发布作品引用该路径，成功响应采用 private, no-store。最后一个公开引用删除后拒绝新读取，既有下载和旧缓存不能撤回。物理回收仍有独立保留期。

Compose 是单机联调环境：单 MySQL、单 Redis、单 Rabbit、单 Kafka，不提供高可用保证。/readyz 保留关键 SQL 检查；/statusz 缓存化报告各组件、积压与能力，Rabbit 工作队列消费者为零或最老待处理互动超过 30 秒会使任务消费能力降级，新鲜度过期转 unknown，不因 MQ 临时故障拒绝可靠接收。maintenance 默认预览，有界清理历史原始行为、热度桶、过期会话与实时失效事件；Outbox 原行压缩仍保留唯一身份，Inbox、命令/发布回执及其他受保护证据不删除。

忘记密码按用户明确要求暂缓；未提供恢复凭证体系。管理员/审核流、生产高可用、业务微服务/RPC 与 K8s 仍是后续需求，不因具有角色字段、模块接口或 Compose 配置就视为完成。
