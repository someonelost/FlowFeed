# STRATA · 叠境

STRATA 是一套短视频社区应用。Vue 3 用户端与 Go API 同源发布，发布、浏览、互动和私信共享 MySQL 数据，后台进程分别处理消息投递、业务任务和行为统计。

| 想了解什么 | 从这里开始 |
|---|---|
| 系统如何运行，哪些能力已经成熟 | [架构、模块关系与成熟度评估](docs/architecture.md) |
| 请求参数、返回值与分页约定 | [OpenAPI](docs/openapi.yaml) · [推荐、搜索与私信](docs/discovery-social.md) |
| 怎样启动和验证 | [本地启动](#local-start) · [验证](#验证) · [最近一次隔离环境验收](docs/strata-optimization-2026-12-13.md) |

以下本地链接需要服务启动后才能访问。历史验收记录只描述对应版本和当时的运行环境。

本地入口：[推荐](http://localhost:8080/) · [最新](http://localhost:8080/latest)。桌面端可直接点击左右卡片、拖动、使用滚轮或方向键切片，手机端上下滑动。右上角「更多操作」提供刷新和清屏，按 Esc 或选择退出清屏恢复。窄屏也可通过「更多操作」切换上一条或下一条。桌面最多加载两个相邻预览，当前作品负责播放和观看上报；横竖片按实际视频比例布局。发布页在选择文件后即可本地预览。

2026-12-13 本地优化记录见 [Feed 全栈验收与回滚](docs/strata-optimization-2026-12-13.md)。包含推荐与关注流、互动回执、播放位置恢复、响应式播放器及隔离环境验证。本次没有替换现有 8080 服务。

STRATA 是网页品牌，仓库、Go 模块、Compose 项目、会话与存储标识仍沿用 FlowFeed。下方历史验收对应各自版本。

2026-12-08：已完成测评报告的可靠性与页面修复，本机已部署。旧 GitHub 验收对应上一个版本；本轮验证以 [测评修复记录](docs/audit-fixes-2026-12-08.md) 为准。

2026-12-02 架构优化已部署并验收：八个独立优化涵盖迁移、投递隔离、统一构建、真实积压监控、有界维护、能力诊断、持续负载与页面恢复。前端61项、Go224项（真实集成56项）、全量真实服务race及10组HTTP冒烟通过；4个监控目标/31面板/9规则已生效。完整结果与边界见 [主验收记录](docs/optimization-2026-12-02.md)。代码已发布至 GitHub FlowFeed 仓库，远程 CI 和本轮窄屏/弱网/旧资源演练均已完成；结果见 [发布验收记录](docs/remote-ci-browser-acceptance-2026-12-02.md)。

一个从零独立实现的 Go 短视频 Feed 项目，用于后端学习、实习求职展示和可复现实验。业务代码按本项目需求设计；参考项目仅用于研究问题和方案，不复制其实现、工程结构或文档。

本阶段采用模块化 Go 后端、独立任务 Worker 和 Kafka 行为消费者，用户端使用 Vue 3 + TypeScript。Vite 产物嵌入 API 二进制，同源提供页面、接口、媒体与 SSE。管理后台、审核运营及其余 A 阶段扩展见 [扩展设计](docs/extend-to-A.md)；业务微服务与 K8s 后置。

图片逐项完成度、已有额外优化、参考项目借鉴与剩余缺口见 [项目说明与完成度](项目说明与完成度.md)。本轮已补齐分层 TTL 与互动事实异步化，原清单 20 个机制检查点均有对应实现；不代表整体产品、容量与故障验证全部完成。更新细节见 [可靠性与缓存升级](docs/reliability-cache-upgrade.md)。

[2026-12-12 全栈改造与验收](docs/flowfeed-2026-12-12.md) · 桌面和手机实拍、推荐打散基准、双账号验证与面试路线。

## 可以演示什么

- 注册、登录、退出、个人资料修改、验证旧密码改密、本人会话查看与撤销；密码加盐派生，会话只存令牌摘要。
- 沉浸式单视频连续浏览，滚轮、键盘和触摸切换；静音、全屏、播放重试、相邻媒体元数据预加载及有界列表保留。
- 规则推荐、按时间浏览最新发布、关注流、热榜、收藏列表；搜索视频标题/描述；评论、点赞/取消、收藏/取消、关注/取消。
- 个人主页与作品管理、关注/粉丝分页、可分享的作品详情；通知未读数、分页、单条及截至当前全部已读；曝光、播放、停留行为上报。
- 视频/封面持久分片上传、摘要校验、暂停、缺片补传、幂等合并与过期回收；刷新后重新选择同一原文件可续传；稳定发布请求 ID 支持响应丢失后的重试。
- 互关用户一对一文本私信、会话分页、未读和已读水位；SSE 推送持久失效提示，断线后重新读取权威通知/私信数据。
- 发布时间与 ID 复合游标、联合索引、分层缓存、批量卡片组装、热点索引回源合并。
- 普通作者分批推送、大作者按需拉取、新关注历史回填，以及当前关注关系与内容状态过滤。
- MySQL 事务 Outbox、RabbitMQ 手动确认/重试/死信、Kafka 消费进度与幂等处理。
- Redis 分钟桶 ZSET、最近 60 个自然分钟热度、短期结果缓存与固定快照分页；MySQL 保留持久热度用于恢复。
- Prometheus/Grafana 本机监控配置：API 速率/延迟、Outbox、后台处理、SSE、播放启动/卡顿/掉帧聚合和介质停写告警。

这些是代码能力描述，不代表已达到某个并发量或生产可用性。真实验证结果以各模块测试输出和执行记录为准，性能数字必须通过指定机器、数据规模和负载模型测量。

早期原生演示端的补齐记录保留在 [历史功能清单](docs/user-experience-completion.md)，本轮入口与模块见 [Vue 升级说明](docs/vue3-product-upgrade.md)、[续传协议](docs/resumable-upload.md)、[发现与社交](docs/discovery-social.md)。旧原生页面不再作为正式入口。忘记密码按用户要求暂缓；未接入邮件或恢复凭证，不提供无实现入口。续传不会永久保留浏览器文件权限，刷新后必须重新选择同一原文件。

## 技术栈

| 部分 | 选择 | 作用 |
|---|---|---|
| Go | Go 1.25+；当前工程使用标准库 `net/http`、`database/sql`、`slog`、`crypto/pbkdf2` | HTTP、业务规则、持久化接口、并发与安全 |
| MySQL | 8.4 / InnoDB | 业务真值、联合索引、事务、Outbox、耐久 Inbox 与分钟热度 |
| Redis | 7.4 | 分层缓存、热榜分钟桶与分页快照 |
| RabbitMQ | 4 | 互动事实异步物化、内容分发、派生计数与通知 |
| Kafka | 4.1.1，单节点 KRaft 演示环境 | 行为事件、持久化消费、热度聚合 |
| 用户端 | Vue 3、TypeScript、Vue Router、Pinia | 路由、界面、登录代次隔离、实时失效与业务交互 |
| 前端工程 | Vite、vue-tsc、Vitest、Vue Test Utils、jsdom；pnpm 锁文件 | 类型检查、行为/组件回归及生产构建 |
| 观测 | Prometheus 3.16.0、Grafana 13.3.2，固定镜像标签 | 本机指标采集、预置看板与告警规则 |
| 部署 | Docker Compose；原生 Go 进程或应用镜像 | 本地联调与可复现启动 |

Go 驱动锁定在 `go.mod`/`go.sum`；前端直接依赖为精确版本，传递依赖锁定在 `frontend/pnpm-lock.yaml`。前端开发/重建需要 Node.js 24.15+ 与 pnpm 11.25.0；Go 二进制运行不需要 Node。生产代码没有引入 RPC 或服务注册中心，本项目不宣称已实现业务微服务。

## 工程结构

```text
cmd/
  api/                在线接口、页面与媒体访问
  dispatcher/         从 MySQL Outbox 投递 RabbitMQ / Kafka
  worker/             RabbitMQ 业务任务消费者
  consumer/           Kafka 行为消费者
  migrate/            带账本、校验和及恢复保护的显式迁移
  maintenance/        默认预览、有界维护和幂等证据保留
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
  localhttp/          本机验收与负载工具的回环 HTTP 客户端
  media/              媒体存储接口与本地文件实现
  platform/           配置、生命周期、数据库连接和指标
  realtime/           有界订阅、Redis 唤醒和持久事件补偿
migrations/           嵌入式 SQL 迁移
frontend/             Vue 3 + TypeScript 源码、测试和锁文件
  src/views/          五个频道共用 FeedView，其他页面按路由加载
  src/components/     播放器、互动栏、评论、认证与作品卡片
  src/composables/    分页、手势、互动命令、上传与文件校验
  src/stores/         登录状态、实时消息与全局界面状态
scripts/              统一构建、构建测试与浏览器实验工具
web/                  静态资源嵌入与前端路由回退
web/dist/             前端生产构建产物，由 Go embed 提供
deploy/observability/ Prometheus、告警与 Grafana 预置配置
docs/                 接口、架构、学习、故障与扩展材料
```

## 统一构建入口

首次检出且缺少依赖时，显式安装已声明并锁定的前端依赖；由助手执行下载仍须遵守用户授权。之后在项目根目录使用统一构建入口。脚本本身不安装依赖、不下载 Go 模块或工具。

```powershell
Set-Location frontend
pnpm install --frozen-lockfile --ignore-scripts
Set-Location ..
node scripts/build.mjs
```

统一入口执行构建脚本回归、Vue 类型/行为检查、临时前端构建、来源及逐文件摘要清单、Go test/vet/module verify 和全部命令编译；Go 检查失败时恢复旧前端产物。默认输出 `bin/<本机系统>-<架构>/`。真实中间件测试是否执行取决于显式配置的隔离测试环境，清单不会把未配置的集成环境写成已通过。

仅更新前端可在 `frontend/` 运行 `pnpm build`，也可在根目录运行 `node scripts/build.mjs --frontend-only`。两个入口都会生成清单。直接调用 Vite 会跳过清单生成，缺少清单时 Go embed 和源码镜像构建都会失败。检查来源和产物是否陈旧可用 `node scripts/build.mjs --verify-web`。普通 `go build` 可用于开发，但会绕过这套来源检查，不能代替正式构建入口。详见 [构建协议](docs/optimization-build.md)。

开发时先启动下文 Go API，在另一个 `frontend/` 终端执行 `pnpm dev`，默认访问 `http://127.0.0.1:5173`；Vite 将 `/api` 和 `/media` 代理到 `127.0.0.1:8080`。页面与 API 始终按同源入口访问，不需要开放任意 CORS。

| 页面 | 路由 |
|---|---|
| 推荐、最新、关注、热榜、收藏 | `/`、`/latest`、`/following`、`/hot`、`/favorites` |
| 主页、搜索、分享作品 | `/users/:id`、`/search?q=…`、`/?video=<id>` |
| 发布、通知、安全设置 | `/publish`、`/notifications`、`/settings` |
| 私信会话/指定用户 | `/messages`、`/messages/:id` |

个人页面由登录路由守卫保护；直接刷新页面路径由 Go 返回 SPA 入口。未知 API、缺失媒体和未知静态文件仍返回相应错误，不伪装成成功页面。

<a id="local-start"></a>

## 快速启动：基础设施容器＋本机 Go

完成统一构建后，在项目根目录执行。需要本机 Go、Docker Desktop 的 Linux 容器引擎，且端口 3306、6379、5672、9092、8080 可用。首次启动需要下载依赖和镜像；由助手代为下载时沿用用户授权范围，不擅自扩大到其他工具、镜像或参考仓库。

```powershell
if (!(Test-Path .env)) { Copy-Item .env.example .env }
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

打开 [http://localhost:8080](http://localhost:8080)。先注册账号，上传自己的 MP4/WebM，再发布。注册 API 不会自动登录，Vue 注册流程会随后请求登录。建议创建两个账号，验证关注回填、互动和通知；双方互关后可验证私信。

计数、通知、普通作者关注流与热榜是异步链路。发布等写操作成功表示业务状态和 Outbox 已提交；点赞/收藏返回 202 表示命令与 Outbox 已提交，事实由 Worker 异步处理。请求必须包含稳定的 `request_id`，可按回执查询完成状态；本人状态覆盖待处理意图，公共计数仍异步。修改 `.env` 后需重启对应进程。

## 全部应用容器运行

先停止本机占用 8080 的 API，以及原生 Worker、Dispatcher、Consumer，避免混合环境产生不必要的重复消费者。

```powershell
node scripts/build.mjs --goos linux --goarch amd64 --output-dir bin/runtime-v2
docker compose --profile app build
docker compose --profile app run --rm --no-deps --pull never api migrate
docker compose --profile app up -d --no-build --pull never
docker compose --profile app logs -f api dispatcher worker consumer
```

Compose 会为容器应用覆盖数据库、Redis、RabbitMQ 和 Kafka 地址。宿主机 Kafka 使用 `localhost:9092`，容器间使用 `kafka:29092`。默认凭据仅供本机开发，基础设施端口绑定 127.0.0.1；对外部署前需要修改凭据、配置 TLS 和受信代理来源，并评估备份与资源限制。

Compose 的四个应用使用同一份已验证 Linux 二进制目录和 `Dockerfile.runtime`，镜像包含构建清单与维护命令。项目根目录 `Dockerfile` 保留为高级源码构建备选，仍需先显式构建前端。MySQL 是启动时必须健康的依赖，其他组件以已启动为条件，由应用的重试/降级和状态报告反映实际可用性。

迁移是显式命令，API 不自动改表。迁移器使用专用连接锁、版本账本和规范化 SHA-256；已应用文件改动/缺失、脏状态会阻断执行。首次旧库采用与保守 `-resume` 的边界见 [迁移说明](docs/optimization-migrations.md)，不要编辑已应用迁移或靠删卷恢复。

## 监控看板

以下配置默认抓取 Compose 中的 `api:8080`、`dispatcher:9093`、`worker:9091`、`consumer:9094`，在全容器应用已启动后执行：

```powershell
docker compose --profile app --profile observability up -d prometheus grafana
```

访问 [Prometheus](http://localhost:9090) 和 [Grafana](http://localhost:3000)，看板由文件预置。Grafana 用户为 `admin`，密码使用 `.env` 的 `FLOWFEED_GRAFANA_PASSWORD`；开发默认值见 Compose，正式使用前修改。两个端口均只绑定 127.0.0.1。本机 Go 模式需将 Prometheus targets 改为容器可访问的宿主机地址，不能沿用未启动的应用容器 DNS。

Grafana 登录后的默认首页即 **FlowFeed · 用户体验与可靠性** 看板，也可用 `/d/flowfeed-overview` 直达。曲线为 0 与没有采集数据不同：前者可表示没有积压或错误，后者应先检查时间范围、采集状态及相应业务是否发生。详细说明见 [监控文档](docs/observability.md)。

业务 API 的速率、错误率和延迟看板排除静态资源、健康检查、SSE 长连接与 QoS 采样入口。Outbox 积压、后台处理、媒体写可用性和播放指标来自实际进程；无样本显示无数据。播放 startup 是 `play()` 到 `playing` 的代理耗时，不等同于浏览器真正渲染首帧；客户端遥测也不作为权威热度。告警规则不包含已接通邮件/外部值班通知的承诺。

本轮新增目标隔离投递、四进程 SQL 连接池、缓存与实际 Feed 回源批次、真实 Rabbit ready/unacked/DLQ 和 Kafka offset lag 指标。`/statusz` 返回只读后台快照；`/healthz` 表示存活，`/readyz` 独立检查关键 SQL。能力与采样限制见 [诊断说明](docs/optimization-health.md) 和 [监控升级](docs/optimization-observability.md)。

升级到当前版本前应备份数据库与媒体卷，并通过现有迁移入口执行到 016。可单独运行 `maintenance -inbox-stats` 只读统计失效收件箱记录，或用 `maintenance -retired-media` 预览软删除至少 7 天的媒体。详见[回收与回滚](docs/optimization-retention.md)。

历史数据维护默认仅预览，可用 `docker compose --profile app run --rm --no-deps --pull never api maintenance`。显式 `-apply` 前须确认所有写入进程已支持压缩后的 Outbox 身份；去重键、命令/发布回执、消息事实和媒体引用不会被此工具删除，详见 [安全维护说明](docs/optimization-retention.md)。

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

2026-12-02 Vue迁移早期历史证据：前端 [52 项回归](docs/evidence/vue-upgrade-web-2026-12-02.log)、[真实服务集成](docs/evidence/vue-upgrade-integration-2026-12-02.log)、[race](docs/evidence/vue-upgrade-race-2026-12-02.log)、[真实 HTTP 冒烟](docs/evidence/vue-upgrade-smoke-2026-12-02.log)。这些记录分别说明各自检查的范围，不等于全部浏览器流程、故障矩阵或生产容量均通过。本轮 Vue 浏览器最终验收由主验收单独记录，不能用早期原生页面的浏览器结果替代。GitHub Actions现已真实运行成功：61项前端、224项Go（56项真实集成）、真实服务race与10组HTTP冒烟；补充浏览器演练也已完成，见 [发布验收记录](docs/remote-ci-browser-acceptance-2026-12-02.md)。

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
- [扩展到 A](docs/extend-to-A.md)：当前用户端基础、管理后台、审核运营的可复用边界及剩余工作。
- [可复现实验](docs/experiments.md)：真实冒烟、HTTP 负载、十万行深翻页、pprof 与死信恢复。
- [验收记录](docs/verification.md)：本次实际执行的命令、结果和适用范围。

当前热榜只包含快照前 1000 个正热度作品，默认有效 60 秒；规则推荐合并最新、关注、近期互动作者和近一小时热度，候选去重后最多 1000 条。游客短时共享排序 ID，分页快照绑定 viewer，有效期 5 分钟，过期或不可用返回 410。搜索仅覆盖视频标题/描述，采用字面 `LIKE`，没有全文索引。规则推荐不是机器学习推荐，也没有验证推荐效果优于参考项目。忘记密码、转码/自动封面、对象存储/CDN、管理员与正式审核、外部推送、生产高可用、业务微服务/RPC、K8s 均未作为现有完成项；不宣称已全面追平参考项目。
