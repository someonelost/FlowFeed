# 架构优化实施与主验收 — 2026-12-02

本轮按用户要求，每个优化点分配全新子 agent，主 agent 统一接入、复核、测试、部署与验收；并发上限为主 agent 加三个子 agent，因此分批执行。八项实现和额外跨模块复核均已结束。未新增依赖或下载镜像，业务代码独立实现。

## 已完成的八项优化

| 编号 | 新 agent | 实现与实际收益 | 验收 |
|---|---|---|---|
| O1 | opt_migration_ledger | MySQL 专用连接锁、版本账本、规范化 SHA-256、语句进度/脏状态与保守显式恢复；旧库采用有明确边界 | 7 项真实 SQL 迁移回归；业务库 7 个迁移全部完成、无 dirty |
| O2 | opt_dispatch_isolation | Rabbit/Kafka 独立投递通道、每目标 1～8 个工作槽、领取即发布；定向索引防止 filesort 扩大锁范围 | 定向 SQL 3 项各 100 次通过；定向真实 SQL race 各 20 次通过；统一全量再通过 |
| O3 | opt_reproducible_build | 单一构建入口、前端来源/逐文件摘要、失败恢复、完整命令产物和同入口 CI | 9 项脚本回归；统一构建成功；真实 HTTP 校验 16 个产物的大小、摘要和 MIME |
| O4 | opt_observability | Dispatcher、四进程 SQL 池、缓存命中/实际回源、Rabbit ready/unacked 和 Kafka offset lag；失败保留旧值并暴露新鲜度 | 4/4 抓取目标正常、31 个面板查询无错误、9 条规则加载 |
| O5 | opt_retention_safety | 默认预览、有界维护；Outbox 原行压缩保留幂等身份，保留 Inbox/命令/回执等证据；SSE 缺口转 snapshot | 真实 SQL 回归与全量 race 通过；业务库只运行 dry-run，修改数为 0 |
| O6 | opt_capability_health | /statusz 缓存化分组件/能力状态；区分存活、关键 SQL 就绪与异步积压 | 单元/race、真实 HTTP 与运行状态全部通过 |
| O7 | opt_load_diagnostics | 持续时间、节奏、预热、多 URL、分位数与终止原因；回环地址和重定向校验 | 60 秒、4 请求/秒、240 请求、0 失败，P95 8.84ms / P99 16.70ms |
| O8 | opt_frontend_recovery | 路由资源失败显示中文恢复入口，保留原视图、文字/文件与上传状态；有界重试，全页刷新需确认 | 前端 16 文件/61 项测试通过；正常路由与登录后页面浏览器抽查通过 |

各模块设计与限制：[迁移](optimization-migrations.md)、[投递隔离](optimization-dispatcher.md)、[构建](optimization-build.md)、[监控](optimization-observability.md)、[维护](optimization-retention.md)、[能力诊断](optimization-health.md)、[负载工具](optimization-performance.md)、[前端恢复](optimization-frontend-recovery.md)。

## 主 agent 集成中发现并修复的问题

定向 Outbox 初版真实 SQL 并发测试失败，原始失败记录保留。先区分 SKIP LOCKED 合法的短暂无行与持续阻塞，再用持有事务的确定性测试证明旧执行计划会因 filesort 锁住多名候选。新增 008 的有序目标索引后，优化器仍可能选择旧索引，因此仅定向领取路径显式选择新索引；通用领取路径沿用原逻辑。最终 300 次目标测试与 60 次目标 race 测试均通过，没有用跳过测试掩盖问题。

此外修复了维护扫描被首个无效载荷饿死的问题，采用本次调用内的有界 keyset 扫描；接入共享回环 HTTP 客户端、真实产物冒烟、维护命令镜像与 CI 隔离测试库；确保缓存观测包装保留热榜投影能力，AMQP 地址解析保持已有驱动的默认语义。

## 统一验收结果

| 检查 | 最终结果 | 证据 |
|---|---|---|
| 完整统一构建 | 前端 61 PASS；Go 顶层 224 PASS，其中真实 Integration 56 PASS；0 FAIL / 0 SKIP；vet / module verify；10 个 Linux amd64 命令 | [构建日志](evidence/optimization-verified-build-2026-12-02.log) |
| Linux 全量 race + 四类真实中间件 | Go 顶层 224 PASS，其中 Integration 56 PASS；0 FAIL / 0 SKIP / 0 DATA RACE | [竞态日志](evidence/optimization-race-2026-12-02.log) |
| 新镜像真实 HTTP | 10 组 PASS：来源与资产、发布/主页/关系、通知、续传/推荐/搜索、私信/SSE、QoS、互动/Kafka、热榜、所有者/删除、密码/会话 | [冒烟日志](evidence/optimization-smoke-2026-12-02.log) |
| 迁移部署 | 001/002/003/005/006/007/008 共 7 个迁移完成；新索引存在；迁移前后 users20/videos11/outbox237 不变 | [迁移现场](evidence/optimization-migration-live-2026-12-02.tsv) |
| 真实监控 | 4 targets up；31 panels / 31 queries / 0 query errors；9 rules | [查询证据](evidence/optimization-monitoring-live-2026-12-02.json) |
| 默认维护 | apply=false，所有区域 changed=0 | [预览](evidence/optimization-maintenance-dryrun-2026-12-02.log) |
| 持续混合读取 | 60 秒，4 请求/秒，并发上限4；四接口各60请求；240 HTTP200，0错误；P50 3.64ms/P95 8.84ms/P99 16.70ms | [完整 JSON](evidence/optimization-http-60s-2026-12-02.json) |
| 浏览器抽查 | 独立回环域测试账号：访客无私人通知/私信入口；登录、用户名菜单、资料/会话、通知/SSE、私信、搜索的正常懒加载可用；控制台 error0 | [抽查记录](evidence/optimization-browser-2026-12-02.md) |

持续负载是同机、少量作品和已运行缓存下的低干扰 GET 观察；不是容量、高并发、混合写入、全故障恢复或生产 SLA 证明。浏览器仅完成关键正常流程抽查；未做窄屏、全套弱网/旧版本 chunk 故障人工演练，恢复异常由组件/路由回归覆盖。

原始失败保留在 [首轮集成失败](evidence/optimization-integration-initial-fail-2026-12-02.log)；文件 optimization-integration-2026-12-02.log 也是首轮失败，最终成功以本节 verified-build 和 race 日志为准。Outbox 各阶段执行计划及红/绿回归在 evidence/optimization-outbox-*，不改写历史失败。

## 已部署与数据保护

四个应用进程已切换为统一构建的新 Linux 产物；Prometheus/Grafana 已重载。先停止四个应用、备份业务库，再执行迁移008，确认计数一致后启动新 Dispatcher。没有删除数据卷、重置用户库或运行维护 -apply；冒烟新增的隔离账号和软删除作品会让后续计数增加，不能将它与迁移阶段的无损对照混淆。

业务库备份只保存在被 Git 忽略的 bin/backups/，没有放入源码或测试证据。部署前备份 SHA256：69249182e8531ec54124f5113c59ab28848a0a753f49469af16ef7053f1112b6。

Go 来源 SHA256：3bb11425628191e0d92519f27504592523849c8ecb8e1f2e20e4d97fa48edaf7。前端来源 SHA256：21e6abe2eae985f6c9a93af5e45ec5744941b6f6e142e720994bef2d6ba3dcb9。线上逐文件校验通过，末次源码一致性检查另行归档。

## Git 记录

当前分支 feat/gofeed，既有 HEAD 7b20402。用户回复“暂时不需要这个”后，正式作者配置和提交均暂缓；没有伪造姓名邮箱、修改全局配置或推送远程。原暂存区两份历史文档保持原样。

通过独立临时 index 保存源码 tree 与二进制补丁，不冒充 commit。优化前 tree 为 a88944586cbd222a2f3f187e05b4cd8ed0cb7e5b；最终 tree、引用和分项补丁清单记录在本机 .git/flowfeed-checkpoints/2026-12-02-final.json。基线/最终快照由 refs/flowfeed/checkpoints/ 下自定义引用保护，不包括 .env、媒体、数据卷、node_modules 或二进制备份。O2 早期快照保留历史；本轮最终树与分项最终补丁才是验收版本。

## 保留的边界与后续优先级

1. 后续用户已授权发布，远程CI已实际成功，本轮窄屏/弱网/旧资源演练也已补齐，见 [发布验收记录](remote-ci-browser-acceptance-2026-12-02.md)。前文未执行说明保留阶段历史。
2. 本轮不新增服务：业务微服务/RPC、K8s、对象存储/CDN/转码、机器学习与搜索集群继续需求驱动；忘记密码按用户要求跳过。
3. 维护压缩仅支持理解紧凑载荷的全部写入者；部署兼容性确认后才能安排生产 apply。本轮保持默认预览，Inbox/命令/回执等长期增长尚未全部解决。
4. 下一步最有价值的是独立实验数据集下的混合读写/冷缓存/关注分布实验，以及隔离环境 Redis/MQ 故障与恢复时序验收；依据实测再优化推荐召回、搜索扫描或全局热度/预算锁。
5. 监控是单机开发配置；没有 Alertmanager 外部通知闭环、生产高可用或全量 SQL/分布式追踪。没有数据的面板保留真实空样本，不补造曲线。

## 用户要求的二次复核

已重新核对358个快照文件、四进程运行二进制，并重跑224项Go测试（56项真实集成）、61项前端测试，均通过；业务源码无变化，未发现新增阻塞缺陷。远程CI与完整浏览器故障人工演练的限制继续保留。[复核证据与范围](evidence/optimization-recheck-2026-12-02.md)。
