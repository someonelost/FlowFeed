# STRATA 第五至十节优化与复测报告

2026-12-17 · 对照版本 [0c8fc8a](https://github.com/someonelost/STRATA/commit/0c8fc8a50ab60dfe84fbc3c2db779eb10b96462c) · 本文与修改代码同一提交。

**结论**　原评测的四项 P1 在隔离环境中均通过针对性复测。推荐能从更早作品补充候选，搜索能分窗口继续。短时混合读写和停写恢复有了实测数据。现有证据支持单机演示与受控试运行，尚不足以承诺公网容量、容灾或推荐效果。

## 五、六个问题的证据与修复

下表左列来自对照版本的独立实验，右列来自修改后的复测。两次使用不同的隔离数据，作品编号只用来判断同一轮内是否重复。

| 问题与原始观察 | 实现与当前结果 |
|---|---|
| 5.1 删除最后一条作品后，详情 404，原媒体 Range 仍为 206，缓存一天 | [HTTP 入口](../internal/httpapi/server.go)在读取前按[公开作品引用](../internal/storage/mysql/videos.go)核对视频、封面的精确路径。匿名 Range 在未发布、发布、最后删除三个阶段分别为 **404、206、404**，均含 `no-store`。共用同一文件的 B 删除后，A 仍可播放。 |
| 5.2 一个 110 字节 WebM 能发布但无法播放 | [首帧检测](../internal/media/probe.go)在写入事务前执行，成功回执允许[直接重放](../internal/storage/mysql/publishing.go)。测试把可播放样本截至 110 字节，HTTP 上传返回 201，发布返回 **400 unplayable_video**。有效 MP4、WebM 均通过。 |
| 5.3 丢失 A 的成功响应，发布 B 后再试 A，原来依次产生 11、12、13 三个 ID | [发布意图](../frontend/src/composables/useUpload.ts)按账号与载荷摘要分开保存，成功只清本条。浏览器在服务端提交后中断响应，发布 B 后重新加载再试 A，依次得到 **3、4、3**。查库确认只有一条 A。 |
| 5.4 对照库有 30,006 条作品，最新 1,000 条曝光后候选为零，仍有 29,006 条未曝光 | [最新一路](../internal/storage/mysql/discovery.go)改为排除 24 小时持久曝光后再取 1,000 条，仍合并关注、兴趣和热度。[集成测试](../internal/storage/mysql/discovery_test.go)构造 2,049 条作品并曝光最新 1,000 条，召回 **1,000 条未曝光作品**。 |
| 5.5 搜索未命中时，原计划读取 30,006 行，单次耗时 55.3 ms | [检索 SQL](../internal/storage/mysql/discovery.go)先在发现流索引上定位窗口边界，再按字面子串匹配。[游标](../internal/feed/recommend.go)和[页面](../frontend/src/views/SearchView.vue)支持空页继续。集成测试首窗 2,048 条无匹配，下一页命中最早作品且正常结束。 |
| 5.6 Worker 停止 32 秒，队列消费者为零，点赞 pending，状态仍为 up | [状态报告](../internal/platform/status.go)加入工作队列消费者数和最老待处理命令秒数。停掉唯一 Worker 后提交点赞，采样为 **0 个消费者、45.678 秒、pending**。总体状态、任务消费和异步投递均为 degraded，`/readyz` 仍为 200。重启后观察到 **1 个消费者、0 秒、applied**，状态恢复 up。 |

### 需要保留的边界

- 访问撤销对新请求生效。旧缓存、已下载内容、已开始传输的响应无法撤回。每次读取增加 SQL 核验。物理回收沿用[独立维护流程](optimization-retention.md)，最后删除满 7 天才具备回收条件。
- API 进程依赖 PATH 中的 FFmpeg。强制指定输入格式、仅允许本地文件协议，跳过封面轨道，进程内最多两个检测并发，6 秒超时。繁忙、超时或无法启动返回 503，可用原请求编号重试。首帧可解码无法保证整片完整、所有浏览器兼容或内容合规。历史作品未重新检测。
- 发布编号在原浏览器本机保留，重试续期 7 天，匹配旧记录时迁移。清空存储、过期、跨设备或两个标签同时首次提交相同载荷仍有边界。服务端幂等以账号和请求编号为准。
- 推荐曝光异步持久化，可能短时重复。大量已曝光时，SQL 为凑足候选可能向前扫描更多数据。单次快照上限仍为 1,000 条。
- 搜索的 `has_more` 表示还能继续检查，不能保证下一页有匹配。窗口恰好填满时可能额外返回一页空结果。删除竞争可能触发补读。并发写入下边界查询与匹配查询不共享固定快照。

## 六、性能与复现

**检索执行计划**　在同一 MySQL 8.4 隔离库的 30,006 条已发布记录上用 `EXPLAIN ANALYZE` 对比。按发布时间和 ID 倒序查不存在的 `never123`，限制 13 条，原查询读取 30,006 行，44.7 ms。取第 2,048 条作为包含式下界后，首窗匹配查询读取 2,048 行，4.17 ms。后者不含索引边界查询、网络和后续翻页。此处可确认首窗字面比较量下降，不能据此换算端到端提速倍数。查完整库的累计成本仍随规模增长。

**短时混合负载**　[脚本](../scripts/mixed.mjs)每秒启动一轮，同时请求推荐、热门、最新、收藏、播放行为和交替点赞。90 轮用时 89.026 秒，首轮在零秒启动。共 540 次业务请求，失败 0 次，P50 **8.44 ms**、P95 **19.72 ms**、P99 **143.82 ms**，最后一条互动已执行。注册、登录、诊断和最终确认不计入延迟。

| 轮次末尾 | 10 | 20 | 30 | 40 | 50 | 60 | 70 | 80 | 90 |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| 每 60 次请求 P95，毫秒 | 26.95 | 14.89 | 12.50 | 17.88 | 143.82 | 14.12 | 16.79 | 18.32 | 20.97 |
| Outbox 待投递数 | 0 | 0 | 0 | 0 | 0 | 0 | 0 | 0 | 0 |
| Kafka lag | 0 | 0 | 0 | 0 | 0 | 0 | 0 | 0 | 0 |
| 最老待执行命令秒数 | 0 | 0 | 0 | 0 | 0 | 0 | 0 | 0 | 0 |

四个应用进程合用一个测试容器，六次 Docker 采样的 CPU 为 3.18%～6.59%，内存为 136.4～140.7 MiB，不含中间件。背景有同机编译及测试，第五个窗口的尖峰没有独立归因。状态接口使用缓存采样，零值不能排除采样之间出现短暂积压。此轮只有一个负载账号和 7 条公开作品，未测饱和吞吐、并发媒体带宽或长稳容量。

## 七、前端与推荐观测

- [Chrome 验收](../scripts/browser.test.mjs)覆盖注册登录、跨作品重试、关注、点赞收藏、评论增删、互关私信、网络失败重试。1366×768、820×1024、390×844 下的首帧回调时间分别为 163、141、383 ms，最后一组额外施加 250 ms 媒体延迟。每个视口一次，时间相对页面导航，未测真机。
- 1、8、50、128 MiB 传输均完成，8 MiB 故意中断后片号为 0、1、1，129 MiB 上传前拒绝。大文件以真实短片加填充生成，验证传输限制。
- [播放器](../frontend/src/components/VideoPlayer.vue)对同一登录状态下已曝光的推荐播放，在组件卸载时发送有界汇总。观看阈值为 2 秒或半片时长的较小值，观看时间最多 300 秒。互动取新增点赞、收藏或关注的净变化。样本体不含账号、作品 ID。播放和互动可能漏报，无法确认最终落库或进行因果归因。
- [指标](../internal/platform/observability.go)中用同一时段的 `strata_recommendation_watch_seconds_count` 增量作分母，分别用 `_sum`、`strata_recommendation_views_total`、`strata_recommendation_interactions_total` 的增量估算平均观看秒数、达标率和互动率。分母为零时不计算。混合测试另采样推荐页作者覆盖，九次均为 7 条作品、2 名作者，仅代表合成数据。

## 八、运维与恢复演练

### 升级与告警

1. 备份 SQL 与媒体，确认可恢复。按 [README](../README.md) 重建运行镜像并执行迁移，再更新进程。两份 Dockerfile 安装 FFmpeg，构建需要 Alpine 软件源或缓存。原生启动前以 API 服务账号验证 `ffmpeg -version`。
2. [迁移 017](../migrations/017_command_backlog.sql)增加 `reaction_commands(status, requested_at)` 索引，未改历史迁移。隔离库重复运行迁移成功，查到该索引。大表建索引前应测量耗时与锁影响。
3. API 每 15 秒采样消息代理。检查 `/statusz` 的 `components.rabbitmq.consumers`、`components.outbox.oldest_command_seconds` 和 `capabilities.task_consumption`，同时看采样新鲜度。零消费者或最老命令等待超过 30 秒可引发降级。SQL 仍可可靠接收时就绪探针继续成功。
4. [Prometheus 告警](../deploy/observability/alerts.yml)覆盖零消费者、互动超时和 Kafka 持续积压。13 条规则通过 promtool 检查。未验证外部告警通知链路。

### 本轮恢复步骤

在独立网络、临时 MySQL 和临时媒体目录操作。反向恢复到空库和新目录，保留原副本作对照。只有模拟数据。

1. 等待积压消退，停止测试 API、Dispatcher、Worker、Consumer，确认无其他写入或回收任务。
2. 对源库使用 `mysqldump --single-transaction --skip-lock-tables --no-tablespaces --set-gtid-purged=OFF` 生成转储。用 tar 归档整个媒体根目录，包括隐藏文件，记录文件 SHA-256。
3. 导入专用空库，解包到独立目录，逐表对比 `CHECKSUM TABLE` 并对文件执行 `sha256sum -c`。**30 张表和 9 个文件均一致**。其中 97 条互动命令已完成，行为事件共 217 条。
4. 以恢复库的 `MYSQL_DSN`、新 `MEDIA_DIR`、独立回环端口启动 API，禁用原缓存连接。就绪检查成功。执行 `SELECT DISTINCT media_path FROM videos WHERE status='published'`，7 条公开作品对应 6 条不同路径，逐一 HTTP GET 全部成功。
5. 此演练只覆盖停写后的数据库与媒体一致性。未演练在线备份、跨机恢复、消息代理或消费位点恢复，也未测定生产恢复时间目标和可接受的数据丢失量。生产备份还需独立权限、加密和异地保存。

## 九、证据范围与成熟度

| 验证层 | 结果与限制 |
|---|---|
| Go | Linux Go 1.27 连接临时 MySQL 8.4、Redis、RabbitMQ、Kafka，`go test -race -p=2 -count=1 -coverprofile=/tmp/cov -json ./...`，通过 276 个顶层测试，语句覆盖率 64.7%，vet 通过。主轮跳过首帧解码、十万粉丝扇出和 Kafka 过期位点子用例，分别在具备 FFmpeg、规模开关或容器控制条件的环境另测通过。 |
| 本机与前端 | Windows Go 测试、vet、模块校验通过。前端类型检查、17 个文件的 110 项测试、9 项构建脚本测试通过，19 个嵌入产物哈希通过。 |
| 全链路 | 本机交叉编译，Alpine 3.23 临时容器内非 root 运行四进程和 FFmpeg。真实 Chrome、[HTTP 冒烟](../cmd/smoke/main.go)、Worker 故障与恢复均完成。本轮手动编排隔离环境，分别运行验收模块，未把标准 Compose 整体重建计为已验证。 |
| 未验证 | 公网安全、内容治理、全片转码、自动封面、自适应码率、真实移动设备、无障碍、创作者分析、多实例容灾和长期负载。 |

**判断**　单机完整链路和故障降级有复测依据。适合教学、作品集、演示和限定用户的试运行。若要开放公网，应先完成内容治理、存储与网络隔离、容量和故障切换验证，再据真实样本确定服务目标。

## 十、交付与独立复核清单

| 优先级 | 本轮覆盖 | 建议复核 |
|---|---|---|
| P1 | 跨发布恢复、视频检测、最后引用撤销、异步消费诊断 | 重放已删除作品回执，检查错误不会写入作品或占用回执。覆盖共用封面、大小写不同路径、Worker 停机和恢复。 |
| P2 | 曝光后补充与搜索续页，短时混合读写，停写恢复 | 检查同时间戳跨窗分页、空页游标和最后一条匹配。持续高压、全文检索和跨机恢复仍待验证。 |
| P3 | 推荐聚合指标、测试页作者数、[上传业务层回归](../internal/core/upload_test.go) | 核对推荐口径、切换账号和取消互动。验证合并与预算提交之间发生取消、过期或文件丢失时不会提交错误收据。尚无真实用户效果实验。 |

### 建议复现命令

依赖准备见 README。在临时环境执行，所有 `STRATA_TEST_*` 数据源必须专用于测试，集成用例会写入或清空测试数据。下列命令用于常规复现，完整竞态环境变量见 [CI](../.github/workflows/go.yml)。

```powershell
go test -count=1 ./internal/core ./internal/media ./internal/feed ./internal/httpapi ./internal/platform
go test -count=1 ./internal/storage/mysql -run 'TestIntegration(PublicMediaLastReferenceAndProbe|DeepDiscoveryAndSearchContinuation)' -v
node scripts/build.mjs --goos linux --goarch amd64 --output-dir bin/runtime-v2
node scripts/build.mjs --verify-web
$env:STRATA_CHROMIUM = (Get-Command chrome.exe).Source
$env:STRATA_UPLOAD_TEST = '1'
$env:STRATA_MIXED_SECONDS = '90'
node scripts/acceptance.mjs
```

Chrome 未加入 PATH 时直接将 `STRATA_CHROMIUM` 设置为可执行文件绝对路径。验收脚本使用独立 Compose 项目与随机回环端口，需要事先准备依赖镜像。若集成测试输出 SKIP，应补齐隔离服务后再计入证据。
