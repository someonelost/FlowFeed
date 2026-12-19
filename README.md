# STRATA · 叠境

[![Full-stack verification](https://github.com/someonelost/STRATA/actions/workflows/go.yml/badge.svg?branch=main)](https://github.com/someonelost/STRATA/actions/workflows/go.yml)

叠境是一个短视频社区。用户可以连续浏览推荐、最新、关注、热门和收藏五条内容流，上传和续传视频，搜索作品，评论、点赞、收藏，通过通知和私信保持联系。

## 系统设计

![浏览器、Go API、存储与异步处理](mermaid-diagram.png)

- **前端** 使用 Vue 3、TypeScript、Pinia 和 Vue Router。五个频道共享播放器、手势和分页逻辑。Vite 生成的静态资源由 Go 嵌入，浏览器只需访问一个地址。
- **在线请求** 由 Go 原生 HTTP 服务处理。MySQL 持久化账号、内容、关系、消息和事件。视频文件保存在媒体卷。Redis 支持短时缓存、热度投影和跨进程消息唤醒。
- **关注流** 将普通作者的作品分批写入粉丝收件箱。大粉丝量作者采用读取时合并，晋升状态持久化。时间线按发布时间和 ID 翻页。推荐与热门使用快照游标。
- **异步处理** 由 Dispatcher 从事务 Outbox 领取事件。Worker 消费 RabbitMQ 任务，处理分发、互动和通知。Consumer 消费 Kafka 行为流，更新热度。私信及通知通过 SSE 提示客户端刷新。

## 本地启动

使用 Docker Compose v2、Node.js 24.15+、pnpm 11.25 和 Go 1.27。命令在仓库根目录执行。首次启动前准备配置并下载锁定的依赖。运行镜像从 Alpine 软件源安装 FFmpeg，本机直接运行 API 时也需让服务账号能从 PATH 调用 `ffmpeg`。升级时先运行迁移，新增的 `017_command_backlog.sql` 会为互动命令建立索引。

```powershell
if (!(Test-Path .env)) { Copy-Item .env.example .env }
pnpm --dir frontend install --frozen-lockfile --ignore-scripts
go mod download
```

`.env` 只用于本机。修改密码时同步检查连接串。已有部署先备份数据库和媒体卷，确认 Compose 项目名与卷名。直接更换项目名会创建空卷。

```powershell
node scripts/build.mjs --goos linux --goarch amd64 --output-dir bin/runtime-v2
node scripts/strata.mjs verify-local
docker compose --profile app build
docker compose up -d --wait mysql redis rabbitmq kafka
docker compose --profile app run --rm --no-deps api migrate
docker compose --profile app --profile observability up -d --no-build
```

打开 [叠境](http://localhost:8080)。首次使用需注册并发布自己的视频。正常部署不需要另开前端开发服务器。Kafka 初始化容器成功退出后可保持停止。

| 入口 | 用途 |
|---|---|
| [就绪](http://localhost:8080/readyz) · [运行状态](http://localhost:8080/statusz) | 检查 SQL 连通性、队列、缓存与投递积压 |
| [Grafana](http://localhost:3000) · [Prometheus](http://localhost:9090/targets) | 查看延迟、播放质量、队列及四个进程的采集状态 |
| [RabbitMQ](http://localhost:15672) | 观察任务、重试与死信队列 |
| [OpenAPI](docs/openapi.yaml) · [接口约定](docs/contracts.md) | HTTP 端点、游标、幂等和错误处理 |

## 日常使用与演示

已有容器可用 `node scripts/strata.mjs start` 恢复运行，首次安装或升级仍按上节操作。执行 `node scripts/strata.mjs status` 检查依赖，执行 `node scripts/strata.mjs verify` 核对本地源码、构建包和运行版本。[复测、备份和演示指南](docs/release-check.md) 列出完整操作和实测边界。

## 开发与验证

```powershell
pnpm --dir frontend typecheck
pnpm --dir frontend test
node scripts/build.mjs --verify-web
go test ./...
go vet ./...
```

修改前端后用统一构建命令更新 `web/dist` 与二进制。依赖缓存准备完成后，统一脚本可以离线编译前端和 Go，镜像构建仍需访问软件源或相应缓存。没有配置专用测试服务时，依赖真实中间件的 Go 用例会跳过。

[GitHub Actions](.github/workflows/go.yml) 在临时 MySQL、Redis、RabbitMQ、Kafka 中运行竞态检测、多账号浏览器验收和 HTTP 冒烟。集成用例会创建主题、队列及业务数据。请勿将 `STRATA_TEST_*` 或冒烟工具指向日常使用的实例。

MySQL 集成测试会清空表，迁移测试还会删表。仅在一次性测试环境中为测试进程设置 `STRATA_TEST_RESET=1`。使用三个独立库，库名必须以 `_test` 结尾且与 `MYSQL_DSN` 中的库名不同。未指定对应 DSN 时跳过该组测试。指定了 DSN 却未授权重置时会在连接前拒绝执行。

| 变量 | 推荐库名 | 用途 |
|---|---|---|
| `STRATA_TEST_DSN` | `strata_test` | 仓储集成，不含 migration 和 retention |
| `STRATA_MIGRATION_TEST_DSN` | `strata_migration_ci_test` | 迁移测试，包含 migration |
| `STRATA_RETENTION_TEST_DSN` | `strata_retention_ci_test` | 保留策略测试，包含 retention |

完成 Linux 运行包构建后，将 `STRATA_CHROMIUM` 设为本地 Chrome 或 Chromium 可执行文件的完整路径，运行 `node scripts/acceptance.mjs`。脚本创建独立的 Compose 项目和随机回环端口，结束时清理本轮容器、卷、网络及临时镜像。日常 8080 端口不能用作测试目标。可选设置 `STRATA_MIXED_SECONDS=90` 追加混合读写验收。详见[本轮优化与复测报告](docs/optimization-review.md)和[隔离验收与实测记录](docs/acceptance.md)。

设置 `STRATA_STEPS=1` 可追加消息断线恢复、故障注入、重复投递与 SQL 和媒体联合恢复验收。复测步骤和实验边界见[版本验收记录](docs/release-check.md)。

## 代码导读

| 位置 | 从这里开始 |
|---|---|
| [页面路由](frontend/src/router.ts) · [内容列表](frontend/src/composables/useFeed.ts) | 频道切换、翻页去重、播放恢复 |
| [API 装配](cmd/api/main.go) · [服务入口](internal/httpapi/server.go) | 登录状态、请求处理、依赖装配 |
| [Feed 引擎](internal/feed/engine.go) · [分发](internal/feed/processor.go) | 候选合并、回源、异步扇出与回填 |
| [MySQL](internal/storage/mysql/) · [消息投递](internal/messaging/) | 事务边界、可靠事件、幂等消费 |
| [架构](docs/architecture.md) · [上传协议](docs/resumable-upload.md) · [实时消息](docs/discovery-social.md) | 主要调用链和恢复语义 |
| [迁移](docs/optimization-migrations.md) · [维护](docs/optimization-retention.md) · [监控](docs/observability.md) | 运行维护和故障定位 |

当前 Compose 面向单机使用。公网部署还需要独立凭据、TLS、访问控制、内容治理、容灾及容量验证。保留已应用迁移的原始字节和已持久化的事件格式，避免破坏历史校验和与幂等记录。
