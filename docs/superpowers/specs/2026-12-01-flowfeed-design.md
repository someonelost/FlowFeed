# FlowFeed B 设计与验收

## 授权与边界
用户已经确认模块化后端、独立 Worker、Kafka 行为消费者；B 用于实习求职，保留正式用户端、管理端与审核运营的扩展边界。2026-12-01 用户要求立即实施并使用多子 agent 并行，本轮不再重复架构选择。所有业务逻辑独立实现，仅研究所指定公开项目的思想；不克隆、不复制参考项目。下载必须取得用户对具体范围的授权。

## 交付与运行
Go 1.25+，标准库 net/http、slog、database/sql、crypto/pbkdf2；MySQL 8.4、Redis 7.4、RabbitMQ 4、Kafka 4。驱动为 go-sql-driver/mysql、redis/go-redis/v9、rabbitmq/amqp091-go、segmentio/kafka-go。API、task worker、outbox dispatcher、Kafka consumer 四个可独立运行命令；同仓库共享明确模块契约。静态 HTML/CSS/JavaScript 演示端直接由 API 提供，不增加 Node 下载要求。本地持久化媒体存储通过接口封装；后续可替换对象存储。Compose 是运行交付，K8s 后置。

## 业务与安全
注册、登录、退出、资料查询与修改；随机会话令牌只存 SHA-256 摘要，密码 PBKDF2-HMAC-SHA256 加盐迭代，恒时比较；注册、登录、写操作有边界验证。视频上传、发布、查看、本人软删除；关注、取关；点赞/取消、收藏/取消、评论/删除；通知查询与已读；行为上报。所有写入从服务端会话取 actor，资源写权限在业务层检查。内容具有状态与所有者，管理功能以后通过独立鉴权入口扩展，不暴露无鉴权管理接口。Cookie HttpOnly、SameSite；写操作验证同源，Bearer 测试客户端可用。JSON 请求严格限长，媒体文件大小、类型、路径必须验证。

## Feed 核心
按 published_at DESC,id DESC 排序，游标编码时间与 ID，MySQL 联合索引匹配；游标严格校验，limit 有上下限。发现流和作者流直接查询持久数据；关注流由耐久 inbox 加大 V 拉取候选合并，统一排序去重并检查当前关注和内容状态。无 Redis 时仍能通过 MySQL 正确读取。普通作者采用任务分批向粉丝写耐久 inbox；大 V 不写放大。阈值是配置，不冒充压测结论。关注后异步回填最近作品，取消关注后读路径过滤旧 inbox。任务分页 continuation 和 inbox 插入幂等。

## 缓存与热榜
索引、视频卡片、计数分开缓存；批量获取；带边界的 TTL；热点回源合并；失效失败不使已提交写操作被误报失败。Redis 分钟桶 ZSET 维护最近 60 个自然分钟的行为热度，按 score DESC,id DESC 稳定排列；MySQL 持久分钟桶可重建/降级。分页复用短期热榜快照，过期游标明确报错而非错页。事件时间和接收时间有明确窗口限制。

## 数据与事件
MySQL 是真值，唯一键约束用户、关注边、互动状态、事件 ID 与消费幂等键。发布、关注、互动变更和 outbox 写入在同一本地事务。outbox 通过 lease、重试、退避和终态保留实现可恢复投递；Rabbit publisher confirms 成功后才确认 outbox。Rabbit 手动 ACK，消费者幂等；有限重试并进入 DLQ。Kafka 事件以视频为分区键，处理成功后提交 offset。数据库消费幂等和 Redis 幂等分别覆盖跨系统重试，不能宣称跨 MySQL/Redis 的全局 exactly-once。

## 测试与验收
单元测试覆盖密码、游标边界、分页稳定性、推拉去重、取消关注、任务幂等与热榜窗口；HTTP 集成测试覆盖未授权、越权、错误输入与完整行为。真实服务集成测试单独标记环境，不能以 mock 通过冒充真实联调。go test、go vet、race 在工具链支持时执行。提供启动说明、SQL migrations、健康与 readiness、Prometheus 格式指标、负载脚本、源码导读、设计取舍与故障实验。压测报告记录机器、数据规模、并发、延迟与错误率；未实测的数值不写作结果。

## 并行边界
共享接口 internal/domain 由主 agent 管理。core 子 agent 管服务与认证；storage 子 agent 管 MySQL 和迁移；feed 子 agent 管分页、缓存、热榜及任务业务。主 agent 管进程装配、HTTP、媒体、演示页、消息适配与集成。子 agent 只修改所属路径，不提交他人文件。用户明确要求并行，优先于技能中串行派发的默认建议。
