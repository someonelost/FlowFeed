# B 阶段验收记录

日期：2026-12-01，Asia/Shanghai。机器：Windows 11 / Go 1.27.4，24 个逻辑 CPU；Docker Desktop Linux 引擎分配约 7.61 GiB 内存、24 vCPU。MySQL 实际版本 8.4.13；Redis 7.4、RabbitMQ 4、Kafka 4.1.1。基础设施单节点，全部业务服务运行在同机，记录不能外推到生产容量。

## 对应图片五项要求

| 要求 | 实现位置 | 验证方式 |
|---|---|---|
| 时间＋ID 复合游标、联合索引 | feed/cursor.go；mysql/videos.go；migrations | 严格游标、同时间排序、真实 SQL 与十万行执行计划 |
| 索引/卡片/计数拆分、批量读取、热点合并 | feed/engine.go、cache.go | 多 viewer 热页回源合并、私有互动隔离与取消测试 |
| 普通作者推、大 V 拉、批次和回填 | feed/processor.go；mysql/routing.go | 指定拉取作者集合、sticky 分类、Inbox 唯一键、SQL 路由与 E2E 关注测试 |
| Rabbit 异步互动/分发、重试与幂等 | messaging/rabbit.go；mysql/outbox.go/consumers.go | 真 broker confirm/不可路由/重试/DLQ；SQL 重复消费与有符号计数 |
| Redis 分钟桶与滑动窗口分页 | feed/redis.go、hot.go | 真实 Redis 去重/跨分钟退出、SQL 降级、快照删除过滤与过期测试 |

热榜定义为当前自然分钟与之前 59 个自然分钟，有不足一分钟的桶粒度误差。每 15 秒至多刷新一次持久 SQL 检查点，Redis ZUNION 与检查点一致才采用，分页读取固定 60 秒快照。此实现没有宣称纯 Redis 热榜或跨系统 exactly-once。

## 实际执行

- `go test ./... -count=1 -cover`：通过；设置了真实 MySQL、Redis、RabbitMQ、Kafka 的四个测试环境变量。MySQL 使用独立 flowfeed_test 库，Redis/Rabbit 使用独立测试前缀，Kafka 使用独立测试 Topic/Group。
- `go vet ./...`、`go build ./cmd/...`、`go mod verify`：通过。
- Linux Go 1.27 容器 `GOPROXY=off GOTOOLCHAIN=local go test -race ./...`：通过。只读挂载源码和已授权下载的模块缓存，无网络。该 race 运行没有配置真实服务，不冒充真实 broker 的并发测试。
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

## 明确后置

A 的正式用户端与管理后台、审核运营、对象存储/CDN、视频转码、分片续传、K8s 和高可用集群没有计入 B 的完成项。扩展边界与开发验收见 extend-to-A.md。当前媒体 URL 公开、软删除不回收物理文件；单机部署凭据仅供本地；历史事件/会话/Outbox 的保留清理需要按重放窗口单独配置。
