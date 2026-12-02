# Linux race 与真实中间件组合补验

日期：2026-12-02，Asia/Shanghai。业务源码基线：`7b20402`；本次未修改业务代码。此前的真实服务测试和 Linux 离线 race 分开执行，本次将两者组合，补充验证证据。

## 环境与隔离

- 使用本机已存在的 `golang:1.27` 镜像，ID 为 `sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5`；`--pull=never`。
- 项目和已有模块缓存只读挂载，`GOPROXY=off`、`GOSUMDB=off`、`GOTOOLCHAIN=local`、`GOFLAGS=-mod=readonly`；没有下载镜像、工具或依赖。
- Linux 容器内启用 `CGO_ENABLED=1`，限制 `GOMAXPROCS=4`，通过现有 `flowfeed_default` 网络连接四个中间件。
- MySQL 只使用既有独立 `flowfeed_test` 数据库，测试会清理该库业务表；应用使用的 `flowfeed` 库不参与测试。
- Redis、RabbitMQ 使用唯一测试前缀；Kafka 使用独立测试 Topic/Group，没有重置应用消费进度。

## 实际执行命令

在项目根目录的 PowerShell 中执行。以下凭据为项目既有的本地开发默认值。

```powershell
$taskProject = (Get-Location).Path
$taskModules = (go env GOMODCACHE).Trim()
docker run --rm --pull=never --network flowfeed_default `
  --mount "type=bind,source=$taskProject,target=/src,readonly" `
  --mount "type=bind,source=$taskModules,target=/go/pkg/mod,readonly" `
  -w /src `
  -e GOPROXY=off -e GOSUMDB=off -e GOTOOLCHAIN=local `
  -e GOFLAGS=-mod=readonly -e CGO_ENABLED=1 -e GOMAXPROCS=4 `
  -e 'FLOWFEED_TEST_DSN=flowfeed:flowfeed_dev@tcp(mysql:3306)/flowfeed_test?charset=utf8mb4&parseTime=true' `
  -e FLOWFEED_TEST_REDIS=redis:6379 `
  -e 'FLOWFEED_TEST_RABBIT=amqp://flowfeed:flowfeed_dev@rabbitmq:5672/' `
  -e FLOWFEED_TEST_KAFKA=kafka:29092 `
  golang:1.27 go test -race -p=2 ./... -count=1 -v
```

## 结果

命令退出码 **0**。有测试的包均通过；没有报告 `WARNING: DATA RACE`。以下 14 项真实服务测试均实际执行并 PASS，没有因缺少环境变量被跳过。

| 服务 | 实际执行的测试 | 结果 |
| --- | --- | --- |
| MySQL | `TestIntegrationTransitionsAreAtomicAndIdempotent` | PASS |
| MySQL | `TestIntegrationRoutingPromotesAndRemainsSticky` | PASS |
| MySQL | `TestIntegrationDeleteUsesResourceFirstAndChecksOwner` | PASS |
| MySQL | `TestIntegrationConsumerDedupAndSignedCounterConverge` | PASS |
| MySQL | `TestIntegrationOutboxLeaseAndBehaviorIdentity` | PASS |
| MySQL | `TestIntegrationOutboxFailureExpiresAndPreservesDiagnostics` | PASS |
| MySQL | `TestIntegrationEnqueueRejectsConflictingImmutablePayload` | PASS |
| MySQL | `TestIntegrationCompositeCursorStableWithTiesAndDeletedRows` | PASS |
| MySQL | `TestIntegrationRejectedMutationLeavesNoOutboxEffects` | PASS |
| Redis | `TestRedisHeatIntegration` | PASS |
| RabbitMQ | `TestRabbitUnroutablePublicationIntegration` | PASS |
| RabbitMQ | `TestRabbitRetryAndDeadLetterIntegration` | PASS |
| RabbitMQ | `TestReplayUnroutableRetainsDeadMessageIntegration` | PASS |
| Kafka | `TestKafkaLateTopicRetryAndCommitIntegration` | PASS |

消息测试会主动制造暂时失败、永久失败、不可路由和坏数据；相应 ERROR 日志是测试输入的预期结果。测试最终验证重试、隔离或原死信保留，再返回 PASS。

## 结论边界

本次证明的是：现有全套 Go 测试在开启 race 检测并提供真实中间件的条件下执行通过。Go race 检测只能发现本次执行路径中的进程内数据竞态；不能证明数据库、消息队列与 Redis 之间的所有逻辑时序都正确，也不能覆盖所有崩溃、网络分区和重平衡组合。

真实 broker 测试中的部分业务处理器使用受控测试处理器，MySQL 效果另由真实数据库测试覆盖。本次没有新增跨整个业务链路的故障注入，没有重新跑容量实验，也没有触发 GitHub Actions。
