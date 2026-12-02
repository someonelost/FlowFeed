# 可靠命令、分层缓存与热榜恢复升级

## 本轮范围

2026-12-02，基于初始 B 源码 `7b20402`，独立实现用户已批准的三块改进：互动事实异步化、缓存治理与载荷精简、可恢复热榜投影。保留模块化 Go 后端及四类进程。本轮没有新增依赖、下载工具或镜像，也没有发布 GitHub 仓库。

## 1. 可靠接收互动命令

入口从 `SetReaction` 同步改事实，改为 `SubmitReaction` → `AcceptReaction`。一个事务保存 `reaction_commands`、最新 `reaction_intents` 与 Rabbit Outbox；请求不更新 `reactions` 事实表。`SetReaction/React` 保留为内部基线测试入口，HTTP 不调用。

```http
PUT /api/v1/videos/123/reactions/like
Content-Type: application/json

{"active":true,"request_id":"a-stable-client-operation-id"}
```

成功返回 **202**，`Location` 指向 `/api/v1/reaction-commands/{id}`。JSON 为 `{"accepted":true,"command":{...}}`，回执带有命令 ID、期望状态、版本、状态与时间。状态查询要求登录，只能查看本人的命令。

同一用户重试必须保留同一 `request_id` 和载荷；相同 ID 不同参数返回 409。响应丢失后、甚至作品随后删除，精确重试仍可取回原有回执。新意图使用新的 ID。Web 保留传输失败操作的 ID；旧回执已拒绝/覆盖时不错误翻转按钮，而是重新读取当前状态。

| 命令状态 | 意义 |
| --- | --- |
| pending | 已持久接收，尚未完成物化 |
| applied | 该命令已处理；当时事实已符合期望，不保证之后没有新命令 |
| superseded | 被更新意图覆盖，无需再执行旧状态 |
| rejected | 处理前作品已不可用等终态，不修改事实 |

每个用户/视频/互动种类有递增版本。快速“赞→取消”允许合并尚未物化的旧意图，不承诺每个中间状态都产生通知。Worker 根据持久命令校验消息身份和载荷，锁定当前意图；事实变更、命令完成与两条派生 Outbox 原子提交。重复或逆序消息不重复累加效果，后续计数和通知仍靠独立幂等消费。

本人互动状态与收藏列表，在同一个 SQL 语句中覆盖最新 pending 意图，避免等待 Worker 时按钮反跳；applied/rejected 状态回到事实读。公共计数、通知、热度仍最终一致。入口依然写命令数据库，不宣称零 SQL、更不宣称全链路 exactly-once。消息进入死信后命令可保持 pending，需要诊断和重放，不会伪造完成。

## 2. 缓存治理与载荷精简

| 配置 | 默认值 | 接受范围 |
| --- | --- | --- |
| CACHE_HEAD_INDEX_TTL | 5s | 100ms～1m |
| CACHE_PAGE_INDEX_TTL | 30s | 100ms～10m |
| CACHE_CARD_TTL | 2m | 100ms～1h |
| CACHE_COUNT_TTL | 5s | 100ms～1m |
| HOT_RESULT_TTL | 15s | 100ms～1m |
| HOT_SNAPSHOT_TTL | 1m | 100ms～5m，且大于结果 TTL |

环境参数非法直接拒绝启动；包级零值使用默认值。索引、元数据和计数写入使用 0～10% 向下抖动，不突破配置的最大陈旧时间。默认值是实验起点，尚未用大规模压测证明最优。

`card:v2:<videoID>` 只保存公开作者元数据。视频在每页读取 MySQL 权威数据时检查可见性；计数单独缓存；个人互动状态从不进入共享缓存。互动/评论只失效计数，不再反复删除作者信息。资料更新最多存在 CardTTL 的陈旧窗口，这一策略有测试，不宣称资料立即全局刷新。

热榜 active 与不可变游标快照有独立寿命。共享结果携带原始 active 截止时间，导入其他实例本地缓存时只缓存剩余时间，防止 fresh 首页拿到过期游标。

## 3. 热榜：移除重复全量聚合

旧路径每次 active 刷新都先 SQL 全量 SUM，再 Redis ZUNION 并比较，Redis 没有省掉这次 SQL。新路径为：

1. Kafka 行为事务提交分钟热度和持久版本；Redis 接收绝对桶值，只有连续版本才推进就绪水位。
2. 热榜复用 active 结果；需要刷新时，仅点查 SQL 版本，再校验 Redis 版本、窗口及所有 60 个桶的存在性。
3. 健康时使用 Redis ZUNION 结果，不运行全量 SQL 聚合。版本缺口、桶被逐出、首次启动或跨分钟缺覆盖时，读取一致性 SQL 窗口快照，供本次响应并重建 Redis。
4. 重建使用独立 generation，逐块原子附加 TTL，完成后原子发布；旧版本重建不得覆盖更新投影。每个空桶也有哨兵，allkeys-lru 丢桶不能被误当成“该分钟没有数据”。
5. 删除作品推进版本；一致性快照在 Top1000 截断前排除删除内容。已删除作品的晚到行为可持久记录，但不重新插入 Redis 候选。

这是分钟粒度最近一小时，仍是当前自然分钟＋前 59 桶。投影重建会扫描窗口持久桶；当前按需重建，不是完整后台历史回放平台。正常路径仍有轻量 SQL 版本点查及每页可见性检查。全局版本行会使行为事务在一点串行化，适合当前可靠性与可解释性目标，容量瓶颈需要后续测量；不以正确性换取未经验证的吞吐数字。

## 4. 审查与验证

源码和测试入口：

- [缓存实现报告](cache-policy-v2-report.md)：独立过期、抖动边界、载荷字段与 count-only 失效。
- [互动实现报告](reaction-commands-v2-report.md)：请求不改事实、版本、重试、冲突、删除、回滚及 202。
- [热榜审查](cache-hot-v2-review.md)：3 项发现、修复和范围复核；时间回归采用同一分钟内 20s/30s、t15 导入、t31 刷新，并验证旧行为 FAIL、新行为 PASS。
- [互动审查](reaction-v2-review.md)：后端检查与旧回执 UI 修复。
- [最终整合审查](upgrade-final-review.md)：跨模块协议、迁移与运行路径均通过，无阻塞性发现。
- [Linux race 原始输出](evidence/reliability-cache-race-2026-12-02.log)：全套 Go 测试在真实四中间件条件下执行，退出码 0；24 项真实服务测试实际 PASS。
- [机器可读验收摘要](evidence/reliability-cache-summary-2026-12-02.json)：测试、镜像、数据保留与真实投影恢复结果。

完整容量、长时间压力、任意崩溃/网络分区组合、跨机器时钟异常并未穷尽验证。本次没有性能提升百分比，健康路径“没有全量 SQL 聚合”的结论由调用计数测试支持，不能直接换算成生产 QPS。

最终迁移与运行镜像已实际验证，新增 smoke 作品 ID 6 通过完整命令/消息/热榜链路，见 [升级验收](verification.md) 和 [smoke 输出](evidence/reliability-cache-smoke-2026-12-02.log)。迁移注释分号解析缺陷已在真实升级中暴露并修复，平台和入口补跑 Linux race。没有用普通单元测试替代真实部署验证。

## 5. 升级与离线打包

迁移新增 `002_reaction_commands.sql` 和 `003_heat_projection.sql`，不清空应用数据。为避免新旧消费者对热度版本语义不同，本地升级应暂时停止四个应用进程，再迁移、替换并重启；四个基础设施和数据卷保留。

如果标准 Docker 构建缺少模块缓存，可使用已授权下载到本机的模块缓存编译，运行镜像使用 [Dockerfile.runtime](../Dockerfile.runtime)。以下是离线编译示例，路径包含中文时通过完整挂载参数传递：

```powershell
$taskProject=(Get-Location).Path
$taskModules=(go env GOMODCACHE).Trim()
$taskOutput=Join-Path $taskProject 'bin/runtime-v2'
New-Item -ItemType Directory -Path $taskOutput -Force | Out-Null
docker run --rm --pull=never --network none `
  --mount "type=bind,source=$taskProject,target=/src,readonly" `
  --mount "type=bind,source=$taskModules,target=/go/pkg/mod,readonly" `
  --mount "type=bind,source=$taskOutput,target=/out" `
  -w /src -e GOPROXY=off -e GOSUMDB=off -e GOTOOLCHAIN=local `
  -e GOFLAGS=-mod=readonly -e CGO_ENABLED=0 golang:1.27 `
  go build -trimpath -o /out/ ./cmd/api ./cmd/worker ./cmd/dispatcher ./cmd/consumer ./cmd/migrate ./cmd/replay
docker build --network=none --pull=false -f Dockerfile.runtime -t flowfeed-api bin/runtime-v2
```

随后为同一运行镜像加 `flowfeed-worker`、`flowfeed-dispatcher`、`flowfeed-consumer` 标签，使用 Compose 运行。测试库清理只限名称含 test 的独立库，不能将集成测试 DSN 指向应用数据库。GitHub Actions 的远程执行与真实服务工作流补齐仍单独后置；本轮没有暗自创建远程仓库。
