# B 阶段验收记录

## 2026-12-02 GitHub与浏览器补充验收完成

已上传someonelost/FlowFeed，main代码提交a80dca8的远程CI成功：Go224项（真实集成56项）、前端61项、真实服务race和10组HTTP冒烟。360/390像素窄屏、分片/发布/点赞回执丢失重试、SSE断线后新消息、旧chunk404草稿保护均实际演练通过。后文未执行说明为阶段历史；最新范围和CI非阻塞提示见 [发布验收](remote-ci-browser-acceptance-2026-12-02.md)。

## 2026-12-02 架构优化最终验收

本节为最新记录。统一构建与真实中间件全量race均为Go顶层224 PASS，其中Integration56 PASS，0失败/0跳过；前端16文件61 PASS。新镜像10组HTTP冒烟、16个静态产物逐文件校验、4/4监控目标、31面板查询和9规则加载全部通过。60秒混合GET共240次HTTP200，P95 8.84ms；仅是同机小数据观察。迁移前后用户/视频/Outbox计数不变，业务维护仅dry-run。

[完整命令、日志与限制](optimization-2026-12-02.md)。下文同日Vue与早期记录保留为历史；完整弱网/窄屏/版本故障浏览器演练、生产容量与远程CI尚未验证。

## 2026-12-02 Vue 0.3.0 与产品能力升级

本节为 Vue 升级阶段历史证据；当前优化验收见前一节，后面同日和 12 月 1 日条目也保留为历史，不应当作 Vue 用户端当前验收结论。范围与边界见 [升级交付说明](vue3-product-upgrade.md)、[媒体续传](resumable-upload.md)、[发现与社交](discovery-social.md)、[监控](observability.md)。

| 层次 | 实际结果 | 证据与限制 |
|---|---|---|
| Go 全量与真实中间件 | 成功退出；42 项集成 PASS，0 FAIL / 0 SKIP | [日志](evidence/vue-upgrade-integration-2026-12-02.log)；真实 MySQL / Redis / RabbitMQ / Kafka，使用隔离测试数据 |
| Linux 全量 race＋真实中间件 | 成功退出；42 项集成 PASS，0 FAIL / 0 SKIP，未报告 `WARNING: DATA RACE` | [日志](evidence/vue-upgrade-race-2026-12-02.log)；不代表所有跨系统时序已穷尽 |
| Vue 行为回归 | 最终运行 15 个文件 / 52 项 PASS | [日志](evidence/vue-upgrade-web-2026-12-02.log)；含账号菜单私信入口/未读数回归 |
| 前端构建 | vue-tsc 类型检查与 Vite 构建执行通过 | 固定 package/lock；构建通过不能代替 Go 嵌入资源或浏览器验收 |
| 真实 HTTP smoke | 9 组 PASS | [日志](evidence/vue-upgrade-smoke-2026-12-02.log)，分组见下文 |
| 部署资源与深链接 | 已重建 API；17 个文件与磁盘构建产物逐字节/MIME 一致，11 条深链接与 3 类缺失资源 404 通过 | [HTTP 日志](evidence/vue-runtime-assets-2026-12-02.log)；不能代替浏览器交互 |
| 监控运行 | Prometheus 3 targets up，lastError 为空；规则 API 有 6 条规则；Grafana API 实读 18 个面板 | [运行证据](evidence/vue-runtime-assets-2026-12-02.log)；尚无 Grafana 浏览器逐面板验收或外部告警通知 |
| CI | 全栈工作流已配四个真实服务、前端及 Go race/smoke | 本项目未推送触发远程执行，远程 CI 未验证 |
| 新 Vue 浏览器验收 | **未完成** | 已修复嵌入资源问题并重部署，HTTP 资源遍历通过；随后浏览器工具无法验证当前 URL，不能借用旧原生页浏览器证据 |

真实 HTTP 9 组分别验证：①发布回执/主页关系/本人卡片/评论作者；②通知投影/归属/单条与水位已读；③持久分片续传、重放/冲突/越权、完成回执、本人推荐游标与字面搜索；④耐久私信、请求重放、方向性已读、SSE 快照/私信/跨进程通知唤醒；⑤有界播放 QoS 进入真实指标；⑥注册登录、媒体归属、发布/关注分发/重复点赞/收藏/评论/Kafka 重复播放；⑦耐久热度与热榜；⑧越权、删评论、取关、软删除过滤；⑨本人会话、撤销其他/全部会话、错误旧密码 400、全会话轮换和 UTF-8 密码登录。

浏览器初次检查发现 Go `embed` 的默认模式漏掉 `_plugin-vue_export-helper` 资源，造成页面空白。已改为 `all:dist`，新增磁盘构建产物与嵌入 HTTP 逐文件字节/MIME 一致性回归，保留 [修复前 FAIL](evidence/vue-assets-embed-red-2026-12-02.log) 与 [修复后 PASS](evidence/vue-assets-embed-green-2026-12-02.log)。这证明该资源打包问题的回归修复，**不等于 Vue 所有浏览器交互已经通过**。

最终界面小修后，重新通过 `go test ./web ./internal/httpapi -count=1`、`go vet ./...`、`go build ./...` 与 `go mod verify`，见 [最终检查](evidence/vue-final-checks-2026-12-02.log)。全量真实服务与 race 证据在此之前完成；最后的改动仅包括本地化文案、构建资源嵌入、菜单和样式，不把本次窄测描述为又跑了一次完整故障矩阵。

本轮 HTTP 记录 2000 请求、并发 8、错误 0，P50/P95/P99 **2.098 / 3.053 / 3.715ms**；但总时长仅 **0.5575387 秒**，是同机热缓存小数据样本。[原始 JSON](evidence/vue-upgrade-http-sample-2026-12-02.json) 中计算出的瞬时请求率不作为持续 QPS、生产容量或优化提升结论。原十万行游标 SQL 实验仍可按原条件引用，不能混同完整接口性能。

本轮独立实现 Vue 用户端、持久续传/额度/清理、规则推荐/搜索、私信/SSE 与真实观测，没有复制参考仓库业务代码。忘记密码按用户要求后置；K8s、业务 RPC 拆分、对象存储/转码、管理员审核、外部告警和高可用仍不算完成。原生页面 12 个源码/测试已移除，生产静态入口只有 `web/dist/`；代码/后端验收完成，新 Vue 完整浏览器验收仍未完成。

## 2026-12-02 用户端功能补齐验收

在下方可靠性升级基础上，新增账号改密/会话管理、个人主页与作品/关注/粉丝分页、通知中心、上传进度/取消/页内恢复、发布幂等和作品详情；忘记密码按用户明确要求后置。代码由三个模块 agent 分工独立实现，主 agent 集成，模块互相审查后修复已证实的并发 UI 问题。

- 全部真实服务测试与 Linux 全量 race 均 exit 0、无 SKIP。日志：[集成](evidence/user-experience-integration-2026-12-02.log)、[race](evidence/user-experience-race-2026-12-02.log)。测试库仅 `flowfeed_test`，未清业务库。
- Go test/vet/build/module verify 通过；59 项前端行为回归通过，见 [Node 日志](evidence/user-experience-web-2026-12-02.log)。覆盖关闭后改密回执、同账号重新登录、迟到列表/摘要、分页重试和评论切换。
- OpenAPI 0.2.0 的 228 个本地引用离线解析通过；36 个路径/39 个操作，保留原路径。
- 离线缓存构建 API/迁移程序，新增 `005_publish_requests.sql` 后升级。迁移前后、smoke 前原用户/视频 14/7 不变；后续验收另建专用账号与测试作品。
- 扩展真实 HTTP 冒烟 6 组 PASS：发布重放与删除重放、主页关系、个人互动隔离、评论作者、通知水位/归属、完整会话生命周期和中文密码登录，见 [日志](evidence/user-experience-smoke-2026-12-02.log)。
- 浏览器使用独立 127.0.0.1 登录态验证注册/登录/退出、四项账号菜单、主页三页签、安全会话面板、通知空状态、可播放 WebM 上传、评论作者、资料编辑；390px 窄屏菜单正常，验收页控制台无 error。没有替用户更改已有账号密码。

本轮还删除旧通知/评论/上传前端处理器、重复作品菜单、无用样式和闲置回调，避免两套流程并存。详细实现、去重和未完成边界见 [用户端验收清单](user-experience-completion.md)。没有新增依赖或下载；GitHub CI/生产容量/K8s 不作为本轮完成项。

## 2026-12-02 升级验收

本轮已完成分层 TTL/向下抖动、作者缓存载荷精简、可靠命令＋Rabbit 异步互动事实、可恢复热榜版本投影。原两处图片缺口已补齐；下方 2026-12-01 的记录为历史基线，不代表升级后的当前写路径。

- 全套 Linux `go test -race -p=2 ./... -count=1 -v` 配真实 MySQL、Redis、RabbitMQ、Kafka：退出码 0；**24 项真实服务集成 PASS、0 SKIP、未报告 Go 数据竞态**。原始输出：[race 日志](evidence/reliability-cache-race-2026-12-02.log)。这不证明所有分布式逻辑时序正确。
- 纠正后的双实例 active 回归使用 20s/30s、t15 导入、t31 再读，保持同一自然分钟：临时恢复旧 local TTL 行为明确 FAIL，修复后 PASS；该用例另在 Linux race 下通过。
- 真实升级时发现注释中分号导致迁移解析失败，修正为先移除整行注释再分句；新增平台回归通过，平台及三个入口重新执行 Linux race 通过。最初失败未触发数据清空。
- 最终 Windows 离线 `go test ./... -count=1`、vet、build、module verify；Node 6 项页面测试与语法、Compose config、diff check：通过。普通 Go 测试单次默认不配置真实服务，不能与上述 race 的真实服务结果混淆。
- 已有 Go/Alpine 镜像和本机模块缓存离线编译、运行镜像构建通过。标准 Docker 模块层未命中缓存时在禁网下失败，随后改走 [Dockerfile.runtime](../Dockerfile.runtime)，没有放开网络下载。
- 停止四个应用进程后执行增量迁移、替换镜像并恢复进程。升级前后、smoke 前的用户/视频/Outbox 总数均为 **9 / 5 / 56**；未删除数据卷或重置应用消费组。
- 新镜像实际 `go run ./cmd/smoke`：通过，测试作品 ID 6。覆盖 202 回执、重复请求身份、本人收藏意图、最终命令 applied、派生计数、Kafka 重复行为、热榜、越权、取关与软删除。输出：[smoke 日志](evidence/reliability-cache-smoke-2026-12-02.log)。smoke 本身新增独立测试用户/作品，不应与迁移前后计数混淆。
- 独立审查发现的 3 项热榜边界和 1 项旧回执客户端问题均修复并范围复核，见 [热榜复核](cache-hot-v2-review.md)、[互动复核](reaction-v2-review.md)。
- 最终跨模块整合审查通过，无阻塞性发现，见 [最终报告](upgrade-final-review.md)。运行环境在 smoke 删除后出现 SQL 版本 6、Redis 版本 4/dirty=1；实际热榜读取后恢复为 Redis 版本 6/dirty=0，与 SQL 一致。

设计、语义、默认值、运行边界见 [升级说明](reliability-cache-upgrade.md)。GitHub 远程工作流仍未配置或触发，不写成已通过。未补做生产容量、全故障矩阵或高可用验收。

## 2026-12-01 初始 B 历史记录

日期：2026-12-01，Asia/Shanghai。机器：Windows 11 / Go 1.27.4，24 个逻辑 CPU；Docker Desktop Linux 引擎分配约 7.61 GiB 内存、24 vCPU。MySQL 实际版本 8.4.13；Redis 7.4、RabbitMQ 4、Kafka 4.1.1。基础设施单节点，全部业务服务运行在同机，记录不能外推到生产容量。

## 对应图片五项要求

| 要求 | 实现位置 | 验证方式 |
|---|---|---|
| 时间＋ID 复合游标、联合索引 | feed/cursor.go；mysql/videos.go；migrations | 严格游标、同时间排序、真实 SQL 与十万行执行计划 |
| 索引/卡片/计数拆分、批量读取、热点合并 | feed/engine.go、cache.go | 多 viewer 热页回源合并、私有互动隔离与取消测试；分层 TTL 尚未实现 |
| 普通作者推、大 V 拉、批次和回填 | feed/processor.go；mysql/routing.go | 指定拉取作者集合、sticky 分类、Inbox 唯一键、SQL 路由与 E2E 关注测试 |
| Rabbit 异步派生计数/通知/分发、重试与幂等 | messaging/rabbit.go；mysql/outbox.go/consumers.go | 真 broker confirm/不可路由/重试/DLQ；SQL 重复消费与有符号计数 |
| Redis 分钟桶与滑动窗口分页 | feed/redis.go、hot.go | 真实 Redis 去重/跨分钟退出、SQL 降级、快照删除过滤与过期测试 |

上述表格对应五个技术方向，不表示图片原句全部满足。点赞/收藏事实仍同步写入 MySQL，异步处理的是派生效果；索引、卡片、计数主要共用 `CacheTTL`。完整逐项口径见 [项目说明与完成度](../项目说明与完成度.md)。

热榜定义为当前自然分钟与之前 59 个自然分钟，有不足一分钟的桶粒度误差。按当前分钟复用默认 15 秒的 SQL 热度聚合检查点，分钟切换会使用新键；Redis ZUNION 与检查点一致才采用，分页读取固定 60 秒快照。此实现没有宣称纯 Redis 热榜或跨系统 exactly-once。

## 实际执行

- `go test ./... -count=1 -cover`：通过；设置了真实 MySQL、Redis、RabbitMQ、Kafka 的四个测试环境变量。MySQL 使用独立 flowfeed_test 库，Redis/Rabbit 使用独立测试前缀，Kafka 使用独立测试 Topic/Group。
- `go vet ./...`、`go build ./cmd/...`、`go mod verify`：通过。
- Linux Go 1.27 容器 `GOPROXY=off GOTOOLCHAIN=local go test -race ./...`：通过。只读挂载源码和已授权下载的模块缓存，无网络。该 race 运行没有配置真实服务，不冒充真实 broker 的并发测试。
- 2026-12-02 补验：使用已有 Go 镜像和模块缓存，在 Linux 容器启用 race，并同时配置真实 MySQL、Redis、RabbitMQ、Kafka。`go test -race -p=2 ./... -count=1 -v` 退出码 0；14 项真实服务集成测试实际执行通过，未报告 Go 数据竞态。命令、隔离方式与结论边界见 [组合补验记录](evidence/race-integration-2026-12-02.md)。此前的离线记录仍是历史事实，不能与本次组合运行混淆。
- Docker multi-stage 构建：通过；容器以普通用户运行。完整 Compose 的 API、Worker、Dispatcher、Consumer 与四个基础设施实际启动；重新执行 `go run ./cmd/smoke`：通过。
- HTTP 冒烟覆盖两账号、登录、媒体所有权、发布、关注分发、重复点赞、收藏、评论、重复 Kafka 播放、耐久计数、热榜、越权拒绝、取关过滤和删除可见性。
- 浏览器实际验证注册登录、本机生成可播放 WebM、上传发布、点赞收藏、评论；容器切换后页面和热榜可见。媒体 HEAD 返回 200/video-webm。
- `node --check web/app.js`、`docker compose config --quiet`：通过。
- 最后修复后重新执行全部真实服务测试、vet/build/module verify、Linux 离线 race、两项 Node 导航竞态回归、镜像重建和容器 smoke：通过。独立复核确认四项最终发现均关闭，见 final-rereview.md。镜像内 `replay -n 1` 在空 DLQ 时正确返回 0，真实不可路由保留原副本由独立 Rabbit 测试覆盖。
- Rabbit 真实死信恢复：修复首次部署缺表原因后，将该视频发布事件重新投递并消费，不删除错误证据。

覆盖率是测试定位工具，不等同业务保证：core 86.6%、feed 73.4%、HTTP 52.3%、MySQL 60.0%、messaging 57.6%（最后修复可能小幅改变）。入口命令由构建与真实启动验证，命令包单元覆盖为 0%。

## 实验数据

十万行独立数据库 `flowfeed_bench_test`、单作者、每页 20、偏移 99980，交替 21 次预热读取：偏移分页 P50 **74.013 ms**，复合游标 P50 **1.769 ms**。实际 EXPLAIN ANALYZE 中偏移路径扫描约 100000 行，游标范围扫描 20 行。优化器选择、数据分布与机器状态影响结果；这不是完整接口性能，也不是通用提升倍数。原始结果归档在 [dbbench-2026-12-01.json](evidence/dbbench-2026-12-01.json)，可通过 cmd/dbbench 重现。

容器 API 小样本：200 次请求、并发 8、两条可见内容、热缓存、同机开发环境，错误 0，P50 **2.687 ms**，P95 **4.989 ms**，P99 **29.715 ms**。总时长仅约 0.093 秒，不作为稳定吞吐或容量结论。原始结果归档在 [http-sample-2026-12-01.json](evidence/http-sample-2026-12-01.json)。简历优先引用有明确数据规模和查询计划的分页实验，容量数字需要更长时间、多组数据和故障条件下测量。

## 初始 B 当时明确后置（历史）

初始 B 当时未计入正式用户端、管理后台、审核运营、对象存储/CDN、视频转码、分片续传、K8s 和高可用。其后用户端、持久分片续传和未发布媒体清理已有新增实现，最新状态以上方 Vue 0.3.0 记录为准。媒体公开 URL、软删除已发布媒体仍保留，单机凭据只供本地；历史事件/会话/Outbox 的保留清理仍需按重放窗口设计。
