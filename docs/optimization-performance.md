# 持续负载与性能诊断工具 — 2026-12-02

本轮独立优化 `cmd/load`，让已有本地 GET 采样具备持续时间、节奏控制、真实完成数和可解释的退出原因。没有修改推荐/热榜 SQL、正确性锁、业务限流或线上数据，也没有引入依赖。测试使用本机临时 HTTP 服务；真实运行采样由主 agent 在集成后执行并单独归档。

## 已实现

- 保留原来的 `-n`、`-c`、`-url`、`-token`、`-out` 参数；单 URL 报告原有的请求数、错误数、吞吐和分位数名称仍保留。
- 新增 `-duration` 持续发起请求模式、全局 `-rate` 节奏、可重复的 `-url` 轮换、`-warmup`、`-timeout` 和 `-max-body`。
- 持续模式默认每秒 10 次、最多 100000 次；明确传 `-rate 0` 才不做节奏控制。队列没有无限缓冲，工作槽阻塞会降低实际速率，不进行延迟后的追赶突发。
- 记录全局及每目标的请求/失败数、HTTP 状态分布和 P50/P95/P99。失败分类是固定集合，不保留响应体或原始网络错误。没有样本的分位数为 `null`，不预填零。
- 预热单独计数，不进入测量时长、吞吐或分位数；遇失败停止后续测量，报告 `warmup_failed`。
- stdout 只输出一份 JSON；参数/执行错误写 stderr。令牌可通过 `FLOWFEED_LOAD_TOKEN` 传入，不出现在报告；URL 中常见的认证查询参数也被脱敏。

## 时间与工作量边界

| 参数 | 边界与含义 |
|---|---|
| `-n` | 1～100000，测量请求硬上限；普通模式默认 200，持续模式未指定时默认 100000 |
| `-c` | 1～200，全部目标共享的工作槽数量 |
| `-duration` | 0～10 分钟；0 按请求数量运行，正值限制发起请求的时间窗口 |
| `-rate` | 0 表示无节奏限制，正值 0.1～10000 次/秒；持续模式省略时为 10 |
| `-url` | 最多 16 个，按请求编号轮换；每个只允许 HTTP loopback |
| `-warmup` | 0～100 个顺序预热请求；整个预热阶段最多 30 秒 |
| `-timeout` | 每个请求总超时 10 毫秒～30 秒，默认 10 秒 |
| `-max-body` | 每个响应最多 1～16777216 字节，默认 2 MiB；流式丢弃，只额外读取 1 字节判断超限 |

即使是请求数量模式，发起请求也有 10 分钟硬上限。停止发起后会等待已在途请求完成，其尾部等待受单请求超时约束；父 context/中断信号会取消在途请求。因此 `elapsed_seconds` 是实际含收尾时间，`scheduling_elapsed_seconds` 单独记录发起窗口，不能把配置的 60 秒原样填成实际用时。

| `termination_reason` | 解释 |
|---|---|
| `request_limit` | 触及请求上限；若请求的是持续时间模式，会同时标记 `early_stop: true` |
| `duration_elapsed` | 发起窗口达到所请求时长，`duration_completed: true` |
| `time_limit` | 数量模式到达 10 分钟保护上限，尚未完成全部数量 |
| `canceled` | 父 context 或中断信号取消 |
| `warmup_failed` | 预热没有全部成功，测量未开始 |

退出码：正常完成且请求全部成功为 0；请求失败、提前停止或报告写入失败为 1；错误用法为 2；帮助输出为 0。GET 以 HTTP 200 且响应体完整、未超限作为传输成功，不承担业务内容或事务正确性证明。

## 本机请求约束

新增 [localhttp](../internal/localhttp/client.go)，供负载和冒烟工具复用：

- `ValidateURL(raw) (*url.URL, error)`：通过 URL 解析检查 scheme/主机/端口，拒绝 userinfo、非 loopback、fragment 和坏查询编码，错误不回显可能含凭据的输入。
- `NewClient(timeout, connections) *http.Client`：禁用环境代理；每个实际请求再次检查目的地；拨号仅允许 loopback，`localhost` 固定拨号 IPv4/IPv6 回环而不依赖外部 DNS/hosts 映射。
- `CheckRedirect(req, via) error`：最多 10 跳，且必须留在原始 origin；另一个本机端口也不能借重定向接收 Bearer token。

原来的字符串前缀校验可被 `http://localhost:8080@other-host/` 绕过，本次已通过实际客户端校验和拨号约束修正。主 agent 负责在 `cmd/smoke` 中采用同一 helper，本模块未越权修改冒烟源码。

## 主验收建议

先完成统一构建、迁移与应用重部署，再以已安装的 Go 和现有模块缓存运行。不要在这里自动下载工具。

```powershell
$env:GOPROXY='off'
$env:GOTOOLCHAIN='local'
go run ./cmd/load -duration 60s -rate 4 -c 4 -warmup 4 -n 100000 -url 'http://127.0.0.1:8080/api/v1/feed?limit=12' -url 'http://127.0.0.1:8080/api/v1/recommendations?limit=12' -url 'http://127.0.0.1:8080/api/v1/hot?limit=12' -url 'http://127.0.0.1:8080/api/v1/search?q=Vue&limit=12' -out docs/evidence/optimization-http-60s-2026-12-02.json
```

四个目标各约 1 次/秒，是低干扰运行观察，不是容量压测。当前推荐接口限流 2/s、搜索 1/s，后台共享来源或同时操作仍可能产生 429；报告必须保留这个事实。不要把策略性拒绝解释为服务崩溃，也不要为了让结果好看静默忽略失败。

与样本一同记录：可见作品数量、关注分布、数据库规模、缓存是否预热、并发后台任务、进程/容器资源与同机部署情况。观察 `/statusz`、SQL 池等待、Outbox 年龄、Dispatcher 成功/失败、Kafka lag/Rabbit 深度和缓存回源，才能解释延迟变化。

## 代码审查后的后续测量方向

- 推荐候选有 1000 条上限、兴趣读取有 200 条上限，仍须在明确数据分布下测 join、曝光排除和排序；结果数量上限不构成扫描成本或推荐效果结论。
- 标题/介绍目前是字面 `LIKE` 匹配，应在独立实验库比较数据规模、词分布及 `EXPLAIN ANALYZE`；没有执行计划证据时不直接增加搜索服务或宣称索引收益。
- 热榜全局版本、媒体额度、私信提交顺序的锁承担正确性职责。先测等待时间、吞吐与恢复，不通过删锁取得表面上的速度。
- 本工具不制造生产写流量，不暂停 broker，不证明死信恢复、重复消费、去重清理后的业务正确性；这些由专用集成、故障边界与主 agent 冒烟验收负责。

## 已执行验证

`cmd/load` 8 项顶层回归、`internal/localhttp` 4 项顶层回归，原生重复 20 次通过。覆盖持续窗口与请求上限区分、全局节奏/并发、混合状态和响应超限、预热隔离、取消/超时、JSON/退出码/凭据保护、URL authority 绕过和跨 origin 重定向。`go vet` 与限定范围 whitespace 检查通过。

日志为 `bin/load-opt-native.log`；另使用已存在的 Go 镜像、禁网和只读源码执行同两包 Linux race 重复 20 次通过，无竞态报告，日志 `bin/load-opt-linux-race.log`。尚未对运行中业务执行真实负载，不预填该部分结果。
