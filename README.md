# FlowFeed

一个从零独立实现的 Go 短视频 Feed 项目，用于后端学习、实习求职展示和可复现实验。业务代码按本项目需求设计；参考项目仅用于研究问题和方案，不复制其实现、工程结构或文档。

本阶段采用模块化后端、独立任务 Worker 和 Kafka 行为消费者。用户端为轻量 Web 演示页面；正式用户端、管理后台及审核运营属于 A 阶段扩展，见 [扩展设计](docs/extend-to-A.md)。K8s 后置。

## 可以演示什么

- 注册、登录、退出、个人资料修改；密码加盐派生，会话只存令牌摘要。
- 视频上传、发布、播放、作者作品查询及本人删除。
- 发现流、关注流、收藏列表、评论、点赞/取消、收藏/取消、关注/取消。
- 通知列表与已读；曝光、播放、停留行为上报。
- 发布时间与 ID 复合游标、联合索引、分层缓存、批量卡片组装、热点索引回源合并。
- 普通作者分批推送、大作者按需拉取、新关注历史回填，以及当前关注关系与内容状态过滤。
- MySQL 事务 Outbox、RabbitMQ 手动确认/重试/死信、Kafka 消费进度与幂等处理。
- Redis 分钟桶 ZSET、最近 60 个自然分钟热度、短期结果缓存与固定快照分页；MySQL 保留持久热度用于恢复。

这些是代码能力描述，不代表已达到某个并发量或生产可用性。真实验证结果以各模块测试输出和执行记录为准，性能数字必须通过指定机器、数据规模和负载模型测量。

## 技术栈

| 部分 | 选择 | 作用 |
|---|---|---|
| Go | Go 1.25+；当前工程使用标准库 `net/http`、`database/sql`、`slog`、`crypto/pbkdf2` | HTTP、业务规则、持久化接口、并发与安全 |
| MySQL | 8.4 / InnoDB | 业务真值、联合索引、事务、Outbox、耐久 Inbox 与分钟热度 |
| Redis | 7.4 | 分层缓存、热榜分钟桶与分页快照 |
| RabbitMQ | 4 | 内容分发、互动计数、通知任务 |
| Kafka | 4.1.1，单节点 KRaft 演示环境 | 行为事件、持久化消费、热度聚合 |
| 页面 | 原生 HTML/CSS/JavaScript，嵌入 API 二进制 | 无额外 Node 构建步骤的演示端 |
| 部署 | Docker Compose；原生 Go 进程或应用镜像 | 本地联调与可复现启动 |

驱动版本锁定在 `go.mod`/`go.sum`。生产代码没有引入 RPC 或服务注册中心，本项目不宣称已实现业务微服务。

## 工程结构

```text
cmd/
  api/                在线接口、页面与媒体访问
  dispatcher/         从 MySQL Outbox 投递 RabbitMQ / Kafka
  worker/             RabbitMQ 业务任务消费者
  consumer/           Kafka 行为消费者
  migrate/            显式执行数据库建表脚本
  smoke/              真实端到端链路验收
  load/               有界 HTTP 负载实验
  dbbench/            深翻页与执行计划对比
  replay/             有界 Rabbit 死信恢复
internal/
  core/               身份、业务校验、资源归属、写操作入口
  domain/             模型、错误、Repository 契约、热度权重
  feed/               复合游标、缓存、卡片组装、推拉与热榜
  storage/mysql/      真实 SQL、事务、幂等、Outbox 与路由
  messaging/          RabbitMQ / Kafka 协议适配与运行循环
  httpapi/            HTTP 路由、会话、输入限制、错误映射
  media/              媒体存储接口与本地文件实现
  platform/           配置、生命周期、数据库连接和指标
migrations/           嵌入式 SQL 迁移
web/                  轻量演示页面
docs/                 接口、架构、学习、故障与扩展材料
```

## 快速启动：基础设施容器＋本机 Go

在项目根目录执行。需要本机 Go、Docker Desktop 的 Linux 容器引擎，且端口 3306、6379、5672、9092、8080 可用。首次启动需要下载依赖和镜像；在由助手代为操作的会话中，仍应遵守下载前申请的约定。

```powershell
Copy-Item .env.example .env
docker compose up -d mysql redis rabbitmq kafka
docker compose ps -a
```

等待 MySQL、Redis、RabbitMQ、Kafka 显示 healthy。`kafka-init` 完成后退出是正常行为，它负责初始化 Kafka 数据卷权限。

```powershell
go run ./cmd/migrate
```

随后在四个独立终端中，均以项目根目录为工作目录运行：

全容器模式与本机进程模式选择其一，避免占用相同端口。原 PowerShell 自动启动脚本触发本机安全软件告警，已从交付中移除；无需关闭安全软件或设置排除项，使用下列逐条命令或完整 Compose 模式启动。

```powershell
go run ./cmd/api
```

```powershell
go run ./cmd/dispatcher
```

```powershell
go run ./cmd/worker
```

```powershell
go run ./cmd/consumer
```

打开 [http://localhost:8080](http://localhost:8080)。先注册账号，上传自己的 MP4/WebM，再发布。注册不会自动登录；演示页面会接着完成登录。建议创建两个账号，验证关注回填、互动和通知。

计数、通知、普通作者关注流与热榜是异步链路。写操作成功表示业务状态和 Outbox 已经提交，不表示所有消费者已经处理完成。修改 `.env` 后需重启对应进程。

## 全部应用容器运行

先停止本机占用 8080 的 API，以及原生 Worker、Dispatcher、Consumer，避免混合环境产生不必要的重复消费者。

```powershell
docker compose --profile app build
docker compose --profile app run --rm api migrate
docker compose --profile app up -d
docker compose --profile app logs -f api dispatcher worker consumer
```

Compose 会为容器应用覆盖数据库、Redis、RabbitMQ 和 Kafka 地址。宿主机 Kafka 使用 `localhost:9092`，容器间使用 `kafka:29092`。默认凭据仅供本机开发，基础设施端口绑定 127.0.0.1；对外部署前需要修改凭据、配置 TLS 和受信代理来源，并评估备份与资源限制。

迁移是显式命令，API 不自动修改数据库结构。当前迁移以幂等建表为主；后续表结构变更应增加有版本的迁移，不能依赖修改既有 `CREATE TABLE IF NOT EXISTS` 来更新旧表。

## 验证

```powershell
go test ./...
go vet ./...
go build ./cmd/...
```

默认测试包含单元与 HTTP 组件测试。需要真实服务的测试在缺少环境变量时明确跳过；跳过不算联调成功。

Redis 联调：

```powershell
$env:FLOWFEED_TEST_REDIS = '127.0.0.1:6379'
go test ./internal/feed -run Redis -v
```

MySQL 联调必须使用**独立、可清空、名称含 `test` 的数据库**。测试会清空该库内 FlowFeed 表，不要使用业务库或共享库。

```powershell
$env:FLOWFEED_TEST_DSN = 'flowfeed:flowfeed_dev@tcp(127.0.0.1:3306)/flowfeed_test?charset=utf8mb4&parseTime=true'
go test ./internal/storage/mysql -run Integration -v
```

该数据库和账号权限应预先创建。`go test -race ./...` 还依赖可用的 CGO/C 编译环境；缺少支持时应记录未执行，不能以普通测试替代竞态检测。

运行观察：

- [页面](http://localhost:8080)
- [存活检查](http://localhost:8080/healthz)：进程可响应。
- [就绪检查](http://localhost:8080/readyz)：当前检查 MySQL 连通性，不代表全部异步组件健康。
- [Prometheus 文本指标](http://localhost:8080/metrics)：API 进程当前指标。
- [Worker 指标](http://localhost:9091/metrics) 与 [Kafka Consumer 指标](http://localhost:9094/metrics)：后台进程各自的任务与错误计数。
- [RabbitMQ 管理页](http://localhost:15672)：开发账号见 `.env`。

## 接口与深入学习

- [OpenAPI 契约](docs/openapi.yaml)：请求、响应、鉴权、错误与分页。
- [架构及一致性说明](docs/architecture.md)：数据流、边界、取舍和当前限制。
- [源码与学习路线](docs/learning-guide.md)：从接口追踪到 SQL、缓存和消息。
- [故障实验](docs/failure-lab.md)：不删除数据卷的故障注入和恢复验证。
- [扩展到 A](docs/extend-to-A.md)：正式用户端、管理后台、审核运营的可复用边界及新增工作。
- [可复现实验](docs/experiments.md)：真实冒烟、HTTP 负载、十万行深翻页、pprof 与死信恢复。
- [验收记录](docs/verification.md)：本次实际执行的命令、结果和适用范围。

当前热榜只包含快照前 1000 个正热度作品，单份快照有效 60 秒，过期返回 410。没有机器学习推荐、视频转码、分片续传、正式审核后台、K8s 或生产高可用集群。它们需要独立需求与验收，不作为现有完成项。
