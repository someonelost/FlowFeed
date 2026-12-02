# FlowFeed execution ledger — 2026-12-01

## 2026-12-02 GitHub与浏览器补充验收完成

已上传someonelost/FlowFeed，main代码提交a80dca8的远程CI成功：Go224项（真实集成56项）、前端61项、真实服务race和10组HTTP冒烟。360/390像素窄屏、分片/发布/点赞回执丢失重试、SSE断线后新消息、旧chunk404草稿保护均实际演练通过。后文未执行说明为阶段历史；最新范围和CI非阻塞提示见 [发布验收](remote-ci-browser-acceptance-2026-12-02.md)。

## 2026-12-02 architecture optimization accepted and deployed

八个全新优化agent和一次额外跨模块复核已结束；主agent完成集成、真实数据库迁移、新镜像部署与验收。统一构建/race均224项Go顶层通过（56项真实集成），61项前端通过，10组真实HTTP冒烟通过；监控4目标/31面板/9规则实际生效。持续GET 60秒240次无失败；未将其当作容量结论。维护只dry-run，保留业务数据和幂等证据。

初次并发SQL失败被复现并定位为Outbox filesort锁扫描，最终定向索引及计划修复后通过重复/race回归；失败日志保留。未新增下载，未重建已移除的dev.ps1。用户暂缓作者配置后，未创建正式commit；独立index保存前后tree和分项patch，普通暂存区保留。[主验收](optimization-2026-12-02.md)。

## 2026-12-02 Vue 0.3.0 product upgrade

用户明确选择 Vue 3＋TypeScript，授权所列前端依赖及必要传递依赖、官方 Prometheus/Grafana 镜像；继续要求独立业务实现、按模块多 agent 并行与主 agent 验收。忘记密码继续暂缓，K8s 与业务微服务不在本轮范围；没有克隆或复制参考项目代码。

- 前端：Vue Router＋Pinia 接真实 API，Go 嵌入 `web/dist/`；沉浸式连续 Feed、单活动视频、相邻预加载、有限历史、分页及账号/请求代际防护；迁移账号、安全、主页、关系、通知、发布、互动等页面。Vue 3.5.46 / TS 5.9.3 / Vite 8.4.0，版本与锁文件固定。
- 媒体：持久分片会话、SHA-256、重选文件恢复、幂等合并/发布；账号与全局字节/对象额度；启动导入旧媒体、过期会话和未发布资产清理。仅本地/共享卷，无对象存储、转码或病毒扫描。
- 发现社交：有界候选规则推荐、本人快照和曝光过滤、字面搜索；互关文本私信、幂等/冲突、方向水位；持久实时序列、Cookie SSE、Redis 唤醒和断线恢复。不是机器学习推荐或完整 IM 产品。
- 观测：HTTP 延迟、Outbox 新鲜度/积压、播放 QoS、SSE 和媒体写入状态；Prometheus v3.16.0＋Grafana 13.3.2，本机端口；一套 18 面板看板、6 条规则。实际 targets 查询三项均 up；没有 Alertmanager/外部通知或真实 Kafka offset lag exporter。
- 已归档：完整真实 MySQL/Redis/RabbitMQ/Kafka 测试及 Linux race 均 exit 0，各 42 集成 PASS、0 FAIL/SKIP；Vue 15 文件/52 项 PASS，类型检查与 Vite 构建通过；真实 HTTP 冒烟 9 组 PASS。日志均在 `docs/evidence/vue-upgrade-*`。2000 请求并发 8 的样本只持续 0.5575387 秒，不报告持续 QPS 或容量。
- 浏览器发现默认 embed 漏下划线构建资源导致空白，已用 `all:dist` 和逐文件 HTTP 字节/MIME 回归修复，保留红/绿日志；之后浏览器工具无法验证当前 URL，**新 Vue 浏览器验收未完成**。旧原生 12 个源码/测试已移除，生产静态入口只有 `web/dist/`。最终 API 已离线重建部署，17 个资源逐字节校验、11 条 SPA 深链接、3 类资源 404 与就绪检查通过，证据 `docs/evidence/vue-runtime-assets-2026-12-02.log`；不复用历史原生页截图冒充新端验证。
- CI 已补四服务、前端测试构建、真实 race 与 smoke 的配置；未推送触发远程运行。详见 `docs/vue3-product-upgrade.md`、`docs/verification.md`、`docs/observability.md`。

## 2026-12-02 user experience completion

用户恢复执行功能补齐，明确按独立模块分配多个 agent、主 agent 集成验收；取消参考项目演示。用户随后明确暂缓忘记密码，并要求避免重复入口、冗余逻辑和废弃代码。

- 账号：旧密码校验、原子改密及会话失效、20 会话上限、本人会话列表/撤销；没有新增找回/SMTP 草稿或配置。
- 社区：公开资料与统计、作品/关注/粉丝分页、作者导航与本人作品删除；复用共享卡片和删除行为，删除完全同效的第二个作品入口。
- 活动：通知未读徽标、游标、单条和水位已读；上传进度/取消/页内重试；发布请求回执与视频/计数/Outbox 同事务，重试不重复发布。
- 主集成：详情分享链接、评论作者批量加载与旧请求隔离、登录态切换、可见错误/重试；旧通知和评论处理器、旧上传实现已替换并删除。
- 全部真实服务集成与 Linux race 均退出 0，未跳过；59 项前端行为回归及扩展真实 HTTP 冒烟通过。升级部署保持原数据，浏览器已验证桌面/390px 宽度的主要入口与真实上传、播放、评论、资料、退出；完整证据和边界见 docs/user-experience-completion.md。

## 2026-12-02 approved upgrade

User explicitly approved durable reaction commands + Rabbit asynchronous fact materialization, layered cache policy and metadata/hot redundancy reduction, with implementation choices delegated. Spec/plan: `docs/superpowers/specs/2026-12-02-reliability-cache-design.md` and `docs/superpowers/plans/2026-12-02-reliability-cache.md`.

- Cache task complete: six TTL controls, bounded downward jitter, author-only metadata, count-only invalidation; independent policy/expiry/payload/profile tests pass.
- Reaction task complete: 202 reliable receipts, stable request IDs, per-key versions, latest-intent coalescing, owner receipts, atomic facts/effects, read-your-intent and favorites; five real SQL command regressions pass. Client superseded/rejected and historical-applied replay display bug fixed, independent scoped review passed.
- Heat task complete: durable version + contiguous absolute Redis updates; MVCC snapshot rebuild, generation completeness/expiry and stale-version guard; healthy path avoids full SQL aggregation. Review's deleted-rank starvation, active deadline extension and staging expiry issues fixed and scoped review passed. Corrected same-minute active regression proved red/green and passed Linux race.
- Full real-service Linux race: 24 integration tests PASS, zero skips, exit0. Final offline test/vet/build/module verification, Node6 and Compose config pass. New migration parser comment-semicolon defect fixed following real upgrade failure, covering platform/entry race tests pass.
- Offline build fallback from existing module cache and cached images succeeded. Incremental migration preserved pre-smoke users/videos/outbox9/5/56. Four app processes running. Updated real smoke video6 passed 202receipt identity/intent/status/counters/brokers/hot/deletion.
- No dependencies/images/tools downloaded, no reference repository cloned, no remote publication. Git identity is unset; attempted design commit failed; no invented identity or global configuration changes.

The original ledger below describes the initial B baseline and remains historical evidence.

Plan: docs/superpowers/plans/2026-12-01-flowfeed.md

User authorization: immediately build accepted modular architecture; use multiple subagents in parallel. Go driver download approval requested separately; Docker/image/tool downloads are not covered by driver consent.

Decisions: empty dedicated user project directory initialized on feat/gofeed. No extra checkout needed for this new repository; agents have non-overlapping file ownership. Written spec records the already discussed architecture; user explicitly requests execution, so no repeated approval loop. Driver dependencies pinned only within user-approved modules and their required transitive dependencies. Offline commands use GOPROXY=off and GOTOOLCHAIN=local until consent.

| Producer | Consumer | Contract check |
|---|---|---|
| controller domain | core/storage/feed | read exact Go interfaces; no worker edits shared contract |
| storage Repository | core/feed/http | compile-time Store implementation assertion |
| core Service | HTTP | controller adapts HTTP to reported public methods |
| feed processors | Rabbit/Kafka runners | processors return error before message ACK/commit |
| each task | own tests | each worker reports concrete tests and results |

Driver consent: user approved four named modules and required transitive dependencies. Image consent: user approved Docker Desktop startup and MySQL/Redis/Rabbit/Kafka/Go/Alpine image families. No reference repository downloaded.

Task 1: complete — core service, validation, password/session security; auth and mutation component tests; HTTP/security independent review.
Task 2: complete — full MySQL repository, migrations and sticky routing; 9 real SQL integration tests plus unit tests on disposable test database.
Task 3: complete — cursors, index/card/count caching and coalescing, selective push/pull, fanout/backfill, Redis minute buckets and snapshot pagination; second reviewer fixed hydration/coalescing edge cases.
Task 4: complete — 4 app processes, explicit migration, HTTP/demo/media, real broker processing, loopback profiling and process metrics.
Task 5: complete — Compose built and running, full live-service tests, Linux offline race, real E2E smoke, OpenAPI/source guide/failure experiments/extension design and recorded benchmark evidence.

Review findings fixed: resource/actor order, malformed multipart acceptance, inconsistent 429, late Kafka topic empty assignment, unroutable Rabbit handling, card/count flight gaps, dead-letter replay source preservation, explicit stable behavior timestamps, browser navigation generation and dotenv-before-listener ordering. See final-fixes/final-rereview.

Security incident: dev.ps1 heuristic alert, user AV deleted file. File removal accepted and committed; no AV changes, exclusions or script reconstruction. See security-event.md. Current startup is Compose or explicit Go commands.

Final verification: all-real-infrastructure `go test ./... -count=1`, vet/build/module verify; offline Linux container race; Node navigation regression; Docker final image + real smoke all pass. Final scoped independent re-review confirmed all four findings addressed, no related blockers (docs/final-rereview.md). Final container smoke succeeded on video5, no pending outbox at final check. Keep local feat/gofeed branch: new repo has no existing base/upstream and no push/remote was requested.

2026-12-02 upgrade final: independent cross-module review PASS, no blockers; corrected same-minute hot test evidence accepted. All approved tasks complete, runtime ready200, current served JavaScript includes corrected reaction helper, outbox pending0. See upgrade-final-review.md.
