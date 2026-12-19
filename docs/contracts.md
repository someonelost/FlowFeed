# STRATA 当前执行契约

HTTP 请求与响应见 [OpenAPI](openapi.yaml)。本页记录跨模块约束。

## 身份、输入与状态

浏览器为已登录账号的业务请求附带 `X-Strata-User`。服务端先验证凭证，再比对预期账号。若其他标签页切换了账号，返回 `409 session_changed`，原操作不会执行。客户端清理旧账号状态，以不带该头的 `GET /me` 重新确认用户，不自动重放写入。旧客户端可省略该头。

私信页发现用户身份切换时，清空原账号的草稿和会话，返回会话列表。由新账号选择联系人后才打开相应的消息并推进已读位置。

- 数值业务 ID 为正 int64，通常由 MySQL 自增；上传与命令使用服务端生成的字符串 ID。不能假定所有表或所有游标都共用一个全局顺序。
- API 前缀 `/api/v1`，成功返回直接的模型/分页 JSON；错误为 `{"error":{"code":"…","message":"中文提示"}}`。业务错误码稳定，用户提示不泄漏 SQL 和内部实现。
- Cookie `strata_session` 为 HttpOnly；也支持 `Authorization: Bearer <token>`。Cookie 写请求必须符合服务端同源 Origin 校验，前端不把会话令牌存入 localStorage。JSON 最多 64 KiB，拒绝未知字段与多值。
- 用户名为 ASCII `[a-z0-9_]{3,32}`；密码 10～128 UTF-8 字节；显示名最多 64 字、简介 500 字、作品标题 1～120 字、描述 2000 字、评论 1～1000 字。密码默认 PBKDF2-HMAC-SHA256 600000 次，随机盐；会话只存随机令牌摘要。
- 修改密码校验旧密码并撤销全部会话；会话列表只暴露显示摘要，不把摘要当令牌。密码找回未实现，不能暴露无恢复凭证的重置入口。
- 业务层和 SQL 事务内都检查资源所有者。软删除作品不能从旧缓存、旧推荐/热榜快照或旧 Inbox 重新变为可见。角色字段不代表已有管理员授权系统。

## Vue 与 Go 的集成

`frontend/` 是唯一正式用户端源码，Vue 3 + TypeScript、Vue Router、Pinia；前端依赖由 `package.json` 精确版本及 `pnpm-lock.yaml` 锁定。`pnpm build` 通过统一入口执行前端测试、类型检查、构建与清单校验，再发布到 `web/dist/`。Go embed 仅打包产物，因此前端必须先于 Go/应用镜像构建。当前 Dockerfile 不执行 Node 构建；原生页面属于历史实现，不是并行维护的正式入口。

页面：`/`、`/following`、`/hot`、`/favorites`、`/users/:id`、`/publish`、`/notifications`、`/settings`、`/search`、`/messages/:id?`；详情分享为 `/?video=<id>`。受保护页面通过登录守卫进入。Go 允许 history 深链接回到 SPA，未知 API、媒体和静态文件不回退成 HTML 200。

| 共享前端模块 | 契约 |
|---|---|
| `api.ts` | `api<T>(path, options)` 的 path 不含 `/api/v1`；JSON 对象编码，Blob/二进制原样发送；统一中文错误和失效会话处理 |
| `stores/auth.ts` | `user/epoch/ready`、`ensure/login/logout/setUser/requireUser`；账号/会话代次变化后忽略旧请求结果 |
| `stores/ui.ts` | 登录对话框、全局短提示；不持有业务真值 |
| `stores/activity.ts` | 每账号一条 EventSource，失效后刷新权威摘要；不按事件数增加未读 |
| 页面与 composable | 取消旧请求并核验代次/目标；相同操作处理中去重；失败可重试，不填造成功或零值 |

`VideoPlayer` 负责单个当前视频；Feed 负责切换/有界分页，相邻项只预加载元数据。上传、互动等状态机独立放在相应 composable，不能在页面另写一套 API 流程。类型声明必须与真实 JSON 对齐，模板隐藏按钮不能代替后端授权。

## Feed、推荐与缓存

- `feed.Engine` 提供 Discover、Author、Following、Favorites、Hot、Detail、Recommendations、Search；详情与所有列表复用批量卡片可见性/本人互动组装。
- 时间流和作者流采用 `(published_at,id)` 倒序排他游标；评论为 `(created_at,id)`，关系列表为用户 ID，搜索游标绑定搜索词，私信为业务消息 ID。热榜与推荐各自有独立快照，客户端必须原样传回，不混用。
- 关注流只包含当前仍关注作者的作品；无关注返回空列表，不查询全站。普通作者分批推 Inbox，大作者按需拉取，历史回填有界；粘滞提升避免粉丝降阈值后丢失未推送历史。
- 卡片批量读取视频、作者、计数及本人的互动；共享作者/计数不保存 viewer-specific 互动，也不重复缓存权威视频字段。每页查询当前 SQL 内容状态。
- 默认首页索引 5s、后页 30s、作者元数据 2m、计数 5s，加 0～10% 向下抖动；热榜 active/snapshot 为 15s/60s。正式入口使用独立 TTL 配置，legacy CacheTTL 仅为兼容边界。进程内请求合并不是跨实例锁。
- 热榜健康刷新只点查 SQL 版本，匹配 Redis 版本/分钟桶就绪状态；不再同时执行完整 SQL 聚合。断档时一致性 SQL 快照用于当前返回并恢复 Redis；最多 1000 个正热度 ID，分页不能借过期快照继续。
- 推荐在最新一路先排除登录者 24 小时持久曝光再取 1000 条，合并关注、兴趣、热度候选后再次排除曝光，读取最多 200 条活跃互动，按关注/作者兴趣/新鲜度/计数评分并打散作者。5 分钟快照绑定 viewer，跨身份拒绝，过期或不可用为 410；并非 ML 或全库召回。
- 搜索仅视频标题和描述的字面 `LIKE`，词长 1～80 字；`% _ !` 不作为通配符。每个搜索窗口先定位至多 2048 条已发布作品的边界。空页也可能返回 has_more=true，应允许用户携带 next_cursor 继续。没有用户名搜索或全文索引。

## 互动、事件与投递

HTTP 点赞/收藏调用 `core.SubmitReaction` → `domain.ReactionCommands.AcceptReaction`，必须包含稳定 `request_id`，返回 202 durable receipt。此时命令、最新期望版本与 Outbox 已提交，事实尚可未变；本人状态和收藏列表覆盖 pending 意图，公共计数异步。

Rabbit Worker 用 `ApplyReactionCommand` 校验持久命令/版本，事务内物化事实、完成命令并写派生 Outbox。命令可为 pending/applied/superseded/rejected；回执仅所有者可查。`core.React` / Repository.SetReaction 留作内部同步基线，HTTP 不应调用它们来假装异步。

| 事件约定 | 内容 |
|---|---|
| Rabbit | `reaction.requested`、`video.published/deleted`、`follow.changed`、`reaction.changed`、`comment.created/deleted` |
| Kafka | `behavior.recorded`；外部仅 impression/view/watch，like/favorite/comment 来自可信业务状态迁移 |
| 身份/分页 | ActorID 是认证者；VideoID/AuthorID 是内容及作者；TargetID 是关注目标；AfterID 为粉丝批次 continuation |
| 迁移语义 | Active 为期望/最终状态，Delta 为有符号变化；不同派生事件有不同 ID，不代表一个跨系统事务 |

1. 业务状态/可靠命令和不可变 Outbox 同 SQL 事务提交。
2. Dispatcher 用 `SKIP LOCKED`、owner 和租约领取；Rabbit 等 confirm，Kafka 等写入结果。
3. 确认成功后才标记送达；确认与标记间退出可重复，消费者必须幂等。
4. `ApplyCounter/ApplyNotification/ApplyBehavior` 使用各自 consumer key + event ID；幂等标记和效果同事务。
5. Rabbit 成功手动 ACK，失败确认转入重试后再 ACK，超过次数进入 DLQ；Kafka 处理成功后提交 offset。终态证据与去重窗口不能随意清除。

计数保存有符号增量，展示可截零，写入不能逐步截零而破坏逆序收敛。外部行为 ID 按用户命名空间处理，完全相同重试可接受，载荷改变冲突；occurred_at 不可每次重试重置。SQL 与 Redis 共用 `domain.HeatDelta`，窗口为当前和之前 59 个自然分钟，不承诺跨 SQL/Redis exactly-once。

## 私信与 SSE

新文本私信要求互关，1～2000 字，可换行；历史读取不要求仍互关。稳定 `request_id` 在发送者范围内标识同一目标/正文；重放返回原消息，改变目标/正文为 409。私信写入与两位用户的实时事件同事务，不能先提交消息再补持久失效事件。

消息与通知在分配业务表自增 ID **之前**锁定用户 realtime head，双用户按 ID 顺序锁，直到提交才释放；已读也使用同一锁协议。这同时约束业务 ID 与提交顺序，保护倒序分页和已读水位，不能只在最后追加事件时加锁。私信已读仅覆盖 peer→actor 且 `id<=through_id`。会话列表随新消息变动，不是快照。

SSE 事件 snapshot/notification/message 仅携带 `{cursor}`；SQL 是持久序列，Redis 仅做提交后唤醒。Last-Event-ID 恢复按当前账号范围校验；积压超过 500 条使用 snapshot 收敛。每账号最多 3 连接、每 API 进程最多 512；15s 心跳补查并复验会话。浏览器 Cookie 不放 URL，数据不包含私信正文或令牌。客户端收到提示重新查询权威 API，断连兜底只在可见页面运行，不能根据重放次数累加未读。

## 上传与发布

完整六操作/状态/错误见 [续传协议](resumable-upload.md) 与 OpenAPI。核心不变量：

- 上传 ID 为服务端 32 位小写十六进制；视频最大 128 MiB、封面 5 MiB，4 MiB 分片，校验分片/整文件 SHA-256、精确大小与 MIME。
- MySQL 持久保存会话与已收片。接收期限 24h 不随片续期，receiving 超时及 expiring/expired 返回 410；completed 不因接收期限过期，cancelled 可读但不可写。
- 创建预留整文件字节及一个对象；完成转换为 asset。默认每用户 1 GiB/1024 对象，全局 8 GiB/8192 对象，每用户最多 3 个未完成/待清理任务；当前阈值为代码常量。
- 慢网络在事务外读取最多 4 MiB，所有媒体修改遵守持久锁协议；两个进程内写槽不是集群级并发限流。固定合并路径支持文件写成功/SQL 回滚后重试恢复，仍需合并临时空间。
- 未发布完成媒体超过 24h 可回收；发布与回收共同锁预算并检查当前引用，常规清理保护本次上传的软删除引用。单独的 `maintenance -retired-media` 只处理最后一次已知删除满 7 天且没有其他有效引用的文件。旧整包上传纳入相同账本；补偿失败暂停媒体写入、暴露 503 和停写指标。
- 完成媒体不等于发布。发布前用 FFmpeg 解码一帧，失败返回 400 unplayable_video，检测槽满、超时或无法启动返回 503 video_probe_unavailable。成功回执重放跳过检测。稳定发布 request_id 在首次请求前按账号和载荷摘要分别保存到 localStorage，重试刷新 7 天有效期；刷新后重新选择原文件/相同发布信息可恢复该意图。不能永久保存 File 或绕过用户文件权限。
- 视频与封面的 GET/HEAD（包括 Range）要求存在已发布作品引用，最后一个引用删除后返回 404。响应禁止缓存，旧缓存与已开始的传输不受影响。
- 当前支持单机或共享媒体卷，不支持各 API 主机独立磁盘；未包含对象存储/CDN、转码、自动封面和媒体恶意内容扫描。

## 观测、迁移与验收

Prometheus/Grafana 配置抓取 API/Worker/Consumer，默认只绑定本机。HTTP 标签使用路由模式和状态类别，不用 URL/账号/作品作高基数标签；业务 API 查询排除 SSE、QoS、健康与静态资源。Outbox 采样保留成功时间与错误，媒体补偿停写有独立可用性指标。Rabbit 工作队列消费者数与最老 pending 互动秒数用于判断任务消费状态。播放 QoS 是匿名有界聚合，recommendation 样本附观看时长、是否达到观看阈值和互动状态变化，startup 为 play→playing 代理耗时，不用于权威计数/推荐效果结论。

迁移通过 `cmd/migrate` 显式执行，运行 API 不修改表结构。集成测试只可清空名称含 test 的独立数据库，不能清业务库或共享库；多个 agent 不并发清同一测试库。文件修改按明确归属协调，集成者统一验收，避免覆盖他人改动。
