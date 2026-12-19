# 本地监控与播放质量

监控读取真实进程指标，面向本地开发、演示与故障定位；没有样本时保留“无数据”，不制造成功数据或生产 SLA。

## 运行与配置

Compose 的 `observability` profile 固定 **Prometheus `prom/prometheus:v3.16.0`** 与 **Grafana `grafana/grafana:13.3.2`**。镜像已经存在且应用镜像构建完成后，在项目根目录运行：

```powershell
docker compose --profile app --profile observability up -d --no-build --pull never
```

Prometheus 仅绑定 `127.0.0.1:9090`；Grafana 仅绑定 `127.0.0.1:3000`。Grafana 用户为 `admin`，密码读取 `.env` 的 `STRATA_GRAFANA_PASSWORD`；示例默认值仅用于本地开发。已有 Grafana 数据卷初始化后，修改此变量不等于重置已有账号密码。不要为了改密码删除数据卷；对外部署前须明确配置凭据、TLS、访问控制和备份。

两者各设 512MiB 内存限额。Prometheus 保留 7 天或 1GB 的时序数据，使用独立持久卷；配置为只读挂载。Grafana 使用持久卷，关闭自行注册、分析/更新检查及插件预安装。配置入口：

- [Compose](../compose.yaml)：镜像、端口、环境变量和卷。
- [prometheus.yml](../deploy/observability/prometheus.yml)：5 秒抓取、15 秒规则评估。
- [alerts.yml](../deploy/observability/alerts.yml) 中配置了 13 条告警规则。
- [看板 JSON](../deploy/observability/grafana/dashboards/strata.json)：33 个面板。
- [数据源](../deploy/observability/grafana/provisioning/datasources/prometheus.yml) 与 [看板 provisioning](../deploy/observability/grafana/provisioning/dashboards/strata.yml)：固定 Prometheus 数据源，文件维护看板；不在 UI 编辑。

## 抓取与真实验收

| Prometheus job | 容器内 target | 内容 |
|---|---|---|
| `api` | `api:8080` | HTTP、播放 QoS、SSE、媒体写入、Outbox、SQL 池、缓存与 Feed 实际回源 |
| `dispatcher` | `dispatcher:9093` | 按目标投递、SQL 池、真实 Rabbit 队列深度与 Kafka offset lag |
| `worker` | `worker:9091` | Rabbit 任务处理与错误、SQL 池、缓存与 Feed 实际回源 |
| `behavior-consumer` | `consumer:9094` | Kafka 行为处理与错误、SQL 池和缓存投影 |

## 看板内容

看板名 **STRATA · 用户体验与可靠性**，UID `strata-overview`，默认近 30 分钟、5 秒刷新。

登录后首页直接显示这份项目看板，Compose 通过 `GF_DASHBOARDS_DEFAULT_HOME_DASHBOARD_PATH` 指向同一份只读 JSON，没有复制第二套看板。也可使用 `/d/strata-overview` 直达，或在 Dashboards → STRATA 中打开。个人若主动设置其他首页，可在个人首选项中恢复；不能把 Grafana 通用欢迎页当成项目监控页。

2026-12-02 的早期首页排查中，采集和原有 18 个查询正常，但登录入口仍是通用欢迎页；随后已修正默认首页。积压/错误/卡顿为 0 时，曲线贴近横轴通常是正常状态；没有播放事件时，播放耗时分位数可能没有有效样本，不能补造数据。浏览作品、互动后可观察最近几分钟的变化。

图例显示所选时间范围内最近一个有效值，并使用明确的指标/进程名称。错误比例、丢帧比例的坐标为 0～100%，进程抓取/媒体可用状态为 0～1，避免空闲时自动坐标把 0 显得像缺失数据。该显示不会补零或生成模拟业务；最近有效值也不代表当前时刻一定发生了播放事件。

| 类别 | 面板 |
|---|---|
| 在线接口 | API 请求速率、API P95 延迟、API 服务端错误率 |
| 可靠投递 | Outbox 待投递、Outbox 最老等待、Outbox 终态失败、Outbox 采样新鲜度 |
| 后台处理 | 后台任务处理速率、Kafka 行为处理速率、后台处理错误 |
| 播放体验 | 播放启动 P95、播放卡顿时长、视频丢帧比例、播放失败速率 |
| 运行边界 | 进程抓取状态、SSE 活跃连接、SSE 断开速率、媒体写入可用 |
| 投递诊断 | Dispatcher 成功/失败、按目标发布 P95、在途发布 |
| 数据库与缓存 | 四进程 SQL 池使用/等待、固定类别缓存命中/错误、Feed 合并后实际回源 |
| 代理积压 | Rabbit work/retry/dead 的 ready/unacked、Kafka lag/未提交分区、采样状态与新鲜度 |
| 消费与推荐 | Worker 完成时的事件年龄 P95，推荐达标观看率与净互动率 |

这是 **33 个面板的一套看板**。后台处理速率与真实积压分别展示；broker 数据通过已有驱动与管理 API 采样，没有新增 exporter 镜像。Feed 回源指标只覆盖实际接入的读取批次，不是整个应用 SQL QPS；尚未接入全量 SQL 追踪或分布式链路追踪。

Feed 回源标签 `recommendation` 表示实际执行的推荐候选读取，访客命中缓存及快照续页不会重复计数。`search` 按实际搜索窗口计数，一个窗口可能涉及多条 SQL。

## 告警规则

| 规则 | 条件 | 持续时间 |
|---|---|---|
| `STRATAProcessDown` | `up == 0` | 1 分钟 |
| `STRATAHTTPFailures` | API 5xx 比例超过 2%，5 分钟窗口，排除 SSE 与 QoS | 2 分钟 |
| `STRATAOutboxDelayed` | 最老待投递事件超过 60 秒 | 2 分钟 |
| `STRATATerminalEvents` | Outbox 终态失败数大于 0 | 1 分钟 |
| `STRATABacklogSampleStale` | Outbox 成功采样距今超过 30 秒 | 1 分钟 |
| `STRATAMediaWritesPaused` | API 媒体写入可用值为 0 | 15 秒 |
| `STRATABrokerSamplingFailed` | Dispatcher 观测的 broker 样本持续失败 | 1 分钟 |
| `STRATABrokerSamplingStale` | Dispatcher 的 broker 最近成功采样超过 60 秒 | 1 分钟 |
| `STRATARabbitDeadLetters` | 真实 Rabbit dead 队列 ready 大于 0 | 1 分钟 |
| `STRATAKafkaOffsetBlocked` | 消费偏移超出保留范围的分区数大于 0 | 30 秒 |
| `STRATANoTaskConsumers` | Rabbit 工作队列消费者为零 | 30 秒 |
| `STRATAReactionProcessingDelayed` | 最老待处理互动命令等待超过 30 秒 | 30 秒 |
| `STRATAKafkaLagPersistent` | Kafka 消费积压超过 1000 条 | 5 分钟 |

最后三条规则要求同一实例最近一次采样成功，且代理样本不超过 60 秒、API 积压样本不超过 30 秒。采样失效时查看采样告警，业务告警消失不代表积压已清空。在 `deploy/observability` 目录运行 `promtool test rules alerts.test.yml` 可复测这些条件。

规则可在 Prometheus 中观察 pending/firing；**没有部署 Alertmanager，也未配置邮件、短信、Webhook 或其他外部通知**。这些是本地起始阈值，尚无生产告警噪声和故障响应验证。

## 任务延迟与推荐质量

- Worker 成功处理任务后、发送 ACK 前记录 `strata_task_completion_age_seconds`。起点为原始事件时间，包含队列等待和处理时间。`reaction` 覆盖已处理的互动请求，可能包括已被取代的请求。`fanout_batch` 是单个分发任务，后续批次沿用原始发布时间。重投可能重复采样。此指标无法证明所有粉丝都已看见作品或客户端已经刷新。跨机部署需同步时钟。
- 推荐播放分母是同一窗口内 `strata_recommendation_watch_seconds_count` 的增长量。分子分别取达标观看和净互动计数的增长量。零样本时留空。客户端关闭可能丢失汇总，分享首条与非推荐频道不计入，互动以卸载时客户端状态为准。

## 读取指标时的边界

- HTTP 使用静态路由模式与状态类别作为标签，不使用用户 ID、视频 ID 或查询字符串。共享延迟桶为 5/10/25/50/100/250/500/1000/2500/5000/10000/30000ms 和 `+Inf`；直方图 P95 是桶估计，不能与短样本客户端排序分位数混为一谈。
- API 请求速率与错误率排除长连接 `GET /api/v1/events` 和 QoS 自上报接口，避免其影响普通业务接口的含义。
- Outbox 每 5 秒采样，SQL 超时 2 秒；失败时保留上次值，同时暴露最后成功时间与失败次数。先看采样新鲜度，再解读 backlog 为零。
- Dispatcher 和 API 均每 15 秒在后台采样 Rabbit/Kafka，两代理独立运行，单次总预算 5 秒。看板固定选择 Dispatcher，不能把两份样本求和。首次成功前不输出伪造的深度或 lag，失败保留旧值并标明失败及成功时间。Kafka 无提交 offset 依照本消费者 FirstOffset 策略计算，并额外暴露 missing_commits。
- `/statusz` 只读缓存，HTTP 200 表示报告生成成功，组件和能力须读 JSON；SQL/Redis 探测与 broker 样本分别有时间与语义边界，90 秒过期转 unknown。它不替代 `/readyz` 的关键 SQL 检查，详见 [能力诊断](optimization-health.md)。
- 播放 QoS 仅接收枚举事件及有界数值，匿名也有速率限制；没有视频/用户维度。它只用于观测，**不写权威行为或热度**。没有真实播放样本时图表可为空；冒烟合成上报只能验证链路，不构成用户体验 SLO。
- 指标保存在各进程内，重启会归零；短时间窗口可能样本不足。Prometheus 负责历史时序，不会使应用内计数变成耐久业务事实。
- SSE 断开不全是错误，切页、退出或浏览器休眠也会断开。媒体写入值为 0 表示清理失败后的保护状态，应查看 API 日志并处理存储原因。
- 本部署是单机监控，尚未提供高可用、远程存储、备份恢复或外部告警闭环。

可直接在 Prometheus 查询 `up`、`strata_outbox_oldest_seconds`、`time() - strata_backlog_last_success_seconds` 与 `strata_media_writes_available`；复杂速率和分位数表达式以已提交看板及告警文件为准，避免文档维护第二套相近公式。
