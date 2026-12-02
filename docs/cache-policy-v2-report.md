# 缓存治理实现报告

## 本轮交付

负责人范围：`internal/feed/engine.go`、新 `policy.go`/`policy_test.go`、平台配置与测试、API/Worker 装配、`.env.example`、Compose 环境传递。没有修改其他 agent 的互动命令或热榜投影代码，没有提交 Git，也没有下载工具、镜像或依赖。

| 配置 | 环境变量 | 默认最大寿命 | 接受范围 |
| --- | --- | --- | --- |
| 首页索引 | `CACHE_HEAD_INDEX_TTL` | 5s | 100ms～1m |
| 后续页索引 | `CACHE_PAGE_INDEX_TTL` | 30s | 100ms～10m |
| 作者元数据 | `CACHE_CARD_TTL` | 2m | 100ms～1h |
| 计数 | `CACHE_COUNT_TTL` | 5s | 100ms～1m |
| 热榜 active | `HOT_RESULT_TTL` | 15s | 100ms～1m |
| 热榜游标快照 | `HOT_SNAPSHOT_TTL` | 1m | 100ms～5m |

热榜 active 必须小于快照寿命。环境值使用 Go duration 格式；空串、负值、太短/太长和非 duration 值均使启动配置加载失败。Feed 包直接调用则为非法值提供有界默认值。

索引、作者、计数写入调用 `cacheTTL` 使用 0～10% 向下抖动；上表配置始终为最大寿命。使用 `math/rand/v2` 全局并发安全采样，私有测试 seam 可以固定样本，不额外引入依赖。

`e.load` 保持原签名用于兼容内部调用，并新增 `e.loadTTL(ctx,key,useCache,ttl,fn)`。发现/作者流根据是否有游标选择首页或后页寿命；关注/收藏继续绕开索引缓存，保证当前关系语义。热榜调用新 helper 和独立配置，由主 agent 负责接入。

## 精简与失效

- `card:v2:<videoID>` 仅保存 `{author: ...}`，不保存视频、计数或 viewer reaction。版本化键避免解析旧完整卡片格式。当前作者对象使用现有公开 User JSON 协议，密码字段始终不编码、回源也清除。
- 输出视频仍来自本次权威 SQL 可见性检查，组装时赋值。没有为减少数据库次数牺牲删除语义。
- `InvalidateCounts` 只删除计数键，不使作者元数据跟着每次互动失效；`Invalidate` 仍支持内容删除等完整失效。Worker 的调用位置由互动任务 agent 负责。
- 资料变更最多在作者 TTL 内可见，默认 2 分钟；没有新增跨视频枚举失效。该陈旧时间是明确产品边界，默认参数需后续负载与体验实验调整。

## 测试过程和实际结果

先新增测试，在未实现 Config 字段和 helper 时运行：

```text
go test ./internal/feed -run 'TestCachePolicy|TestLayered|TestMetadata' -count=1
FAIL: c.HeadIndexTTL undefined, c.PageIndexTTL undefined, jitterTTL undefined ...
```

同次编译也包含主 agent 正在添加的 HeatSnapshot/HeatUpdate 暂未定义错误；缓存缺口本身明确触发编译失败。随后实现并在 domain 稳定后重跑。

以下测试已执行通过：

- `TestCachePolicyDefaultsAndJitterBounds`：六类默认值、直接配置边界、抖动端点与范围。
- `TestLayeredCachesExpireIndependently`：可控时间下，首页、计数、后页和作者缓存依次独立过期。
- `TestMetadataPayloadContainsOnlyAuthorAndCountInvalidationPreservesIt`：载荷只有 author、版本化键、原始 viewer 状态隔离、计数失效不删除作者、完整失效有效。
- `TestMetadataProfileStalenessBoundedByCardTTL`：作者改名在 TTL 内可旧、到期刷新、缓存不泄露密码。
- `TestCacheDurationConfig`：六类默认及覆盖、所有非法 duration、热榜 active/快照关系。

实际命令均在 `GOPROXY=off GOTOOLCHAIN=local` 下运行：

```text
go test ./internal/feed -run 'TestCachePolicy|TestLayered|TestMetadata' -count=1 -v
PASS
go test ./internal/feed ./internal/platform ./cmd/api ./cmd/worker -count=1
ok flowfeed/internal/feed
ok flowfeed/internal/platform
ok flowfeed/cmd/api
ok flowfeed/cmd/worker
docker compose config --quiet
exit 0
git diff --check -- <owned files>
exit 0 (仅 Git LF/CRLF 提示)
```

本任务没有单独执行真实 Redis TTL 观察、Linux race 或端到端 smoke；由主任务合并后集中验证。独立 TTL 和 payload 的单元/组件测试不等同于已证明数据库负载降低或生产性能收益。
