# 互动可靠命令实现与验证记录

> 历史阶段记录：本文涉及的 `web/*.js` 页面实现和 Node 测试属于 Vue 迁移前快照，旧文件已移除。当前正式源码为 `frontend/`，构建入口为 `web/dist/`；最新能力与验收边界见 [Vue 升级说明](vue3-product-upgrade.md) 和 [验证记录](verification.md)。

日期：2026-12-02。范围：本轮实施计划 Task 2。所有业务代码独立编写，没有下载依赖、镜像或参考源码；没有修改 Git 身份，也没有提交其他代理的文件。

## 最终行为

`PUT /api/v1/videos/{id}/reactions/{kind}` 必须提供：

```json
{"active": true, "request_id": "client-generated-stable-id"}
```

`request_id` 限制为 1～128 个 ASCII 字母、数字、下划线、连字符和点。网络重试保留同一个 ID；不同业务操作生成新的 ID。ID 在用户范围内命名空间隔离，同一 ID 改变视频、种类或 active 返回 409。

HTTP 返回 **202** 和 `Location`，正文为 `{ "accepted": true, "command": {...} }`。这只承诺命令及其 Rabbit Outbox 已在 MySQL 同一事务中可靠提交，**不承诺 reactions 事实或聚合计数已经完成**。`GET /api/v1/reaction-commands/{command}` 仅命令所有者可读，未知或其他用户的命令返回 404。

命令的状态为：

- `pending`：已可靠接收，等待 Worker。
- `applied`：事实事务已处理，计数、热度、通知的后续 Outbox 仍可能未消费。
- `superseded`：尚未处理的期望状态被新版本取代，不生成旧操作的通知或计数。
- `rejected`：执行时作品已经删除等业务约束阻止应用，不再重试成一条有效互动。

同一 ID 的精确重试能在作品后来删除之后查询并返回原收据；复用 ID 更改载荷仍返回 409。新 ID 的命令仍要求作品处于 published 状态。

## 持久化与并发规则

新增 `002_reaction_commands.sql` 两张表：`reaction_intents` 持有每个用户/视频/互动种类的最新期望状态和单调版本；`reaction_commands` 保存每条命令身份、载荷、版本和处理状态。

接收阶段在视频共享锁与意图行锁保护下串行分配版本，仅写意图、命令和 Outbox，**不写 reactions**。多个不同 ID 的同状态请求可以得到不同版本；相同 ID 的重试复用身份和版本。

Worker 收到 `reaction.requested` 后，从数据库取命令并校验消息 actor/video/kind/active/time，不信任消息载荷选择事实内容。按视频→意图→命令→事实的锁定顺序处理，过期版本不覆盖新状态。只有实际事实发生变化才生成 signed delta；事实、命令完成状态、确定性身份的 Rabbit/Kafka 派生 Outbox 在一个事务中提交。命令或派生事件重投不会重复产生这些效果。

取消操作可能先于尚未执行的点赞落地；采用**最新状态合并**，不承诺记录或通知每一个未物化的中间切换。已经物化的 +1/-1 仍由原有幂等计数链路处理。

本人卡片状态和收藏列表在同一 SQL 语句中覆盖最新 pending 意图，避免 Worker 恰好在两次查询之间提交而短暂隐藏本人写入。已拒绝意图不覆盖事实；作品可见性仍由原有 published 检查控制。公开计数仍是最终一致。

## 接口边界与兼容

增加窄接口 `domain.ReactionCommands`，包含 `AcceptReaction`、`ReactionCommand`、`ApplyReactionCommand`。生产 HTTP 使用 `core.SubmitReaction`，Worker 通过 `reaction.requested` 调用该接口。原 `Core.React` / `Store.SetReaction` 作为同步基线保留供旧内部测试与行为对照，没有生产 HTTP 调用；相关注释明确这一点。

Web 客户端为每次操作生成稳定请求 ID，在传输失败后保留用于重试；接受后提示后台更新，并用 tooltip 标明收据状态。Smoke 发送 ID，验证重复请求复用收据、本人收藏可见、最终状态为 applied。OpenAPI 同步新增 202、Location、收据结构及查询接口。

## 测试证据

测试前先新增真实 SQL 测试并运行：

```powershell
$env:GOPROXY='off'
$env:GOTOOLCHAIN='local'
go test ./internal/storage/mysql -run TestIntegrationReactionCommand -count=1
```

首次因 `AcceptReaction`、`ReactionCommand` 和命令类型不存在而编译失败。实现后设置已有独立测试库 DSN，运行相同筛选并加 `-v`，以下四项均实际执行 PASS：

1. `TestIntegrationReactionCommandAcceptsBeforeFactAndReadsOwnIntent`：接收后无 facts 写入、本人状态可读、重试身份稳定、载荷冲突、状态所有权、重复执行无重复派生。
2. `TestIntegrationReactionCommandsReverseDeliveryAndDeletion`：反向投递、旧状态覆盖防护、收藏意图、伪造消息拒绝、删除后拒绝、删除后精确重试仍得到原收据。
3. `TestIntegrationReactionCommandVersionsAndRejectedIntent`：8 个不同命令并发分配不重复的单调版本，乱序执行最终收敛；被拒绝的新意图不覆盖既有事实。
4. `TestIntegrationReactionCommandsConcurrentRetryAndFactTransitions`：8 个同身份重试只有一个版本，已物化 +1/-1 各生成一次派生。

随后增加 `TestIntegrationReactionCommandRollsBackFactWhenEffectsConflict`：预先制造派生 Outbox 不可变载荷冲突，要求事实、完成状态和部分派生全部回滚。新增时主任务正独占测试库执行全套 Linux race；本代理没有并发执行此测试，最终结果以主任务集中验证为准。

以下无外部服务组件检查已实际通过：

```powershell
go test ./internal/core ./internal/httpapi ./internal/feed ./cmd/smoke -count=1
node --check web/app.js
node --test web/app_test.js
```

新增 `TestReactionHTTPReturnsDurableAcceptanceAndOwnerStatus` 验证 202、Location、pending/applied 收据、匿名拒绝、缺少或非法 request_id 拒绝。Node 原有 2 项导航回归均通过。

MySQL 测试 fixture 已改为执行全部 SQL 迁移，按依赖顺序清理命令与意图表，并在存在 `heat_projection` 时把 singleton 水位清零。仅测试库执行这些清理；实际应用迁移、真实 broker smoke 和整套 race 由主任务统一负责。

## 已知边界

- 接收仍有 MySQL 命令日志与 Outbox 的持久写入，未声称零 SQL 或已经证明写入吞吐提升。
- Worker/MQ 不可用时命令保持 pending，需通过积压和死信诊断；本轮没有增加全套告警。
- 命令、意图及幂等记录尚无保留清理任务，不能无期限增长而不治理。
- 本人状态是已接收意图，不代表公开计数即时变化；Web 的计数为乐观展示，刷新后以服务端派生计数为准。
- 最新状态合并适合点赞/收藏的状态语义，不应直接复用于支付等必须逐条执行的命令。

## 客户端终态收据修复

独立审查发现：首次响应丢失后，旧请求 ID 的重试可能返回 superseded/rejected，而客户端仍盲目切换按钮。已把互动按钮处理提取为小函数 `reactionButton`，不再把它埋在一行卡片构建代码中。

- 传输错误继续保留请求 ID 和目标 active，重试使用同一身份。
- superseded/rejected 收据清除旧请求身份，不切换按钮、不改计数，刷新当前页面并显示终态原因；下一次操作生成新 ID。
- pending/applied 使用收据 active 作为展示目标，仅展示状态真正变化时调整一次乐观计数。
- 已 applied 的收据也是历史记录：若它来自丢失响应后的重试，刷新当前状态，避免另一个设备已经提交新意图时停留在旧状态。

先添加回归并运行，原代码因缺少可测试按钮处理入口导致 3 项新测试失败；提取并修复后执行：

```powershell
node --check web/app.js
node --test web/app_test.js
```

最终 **6 项通过，0 项失败**，包括原有 2 项导航竞态及 superseded、rejected、收据目标状态与计数、历史 applied 重试刷新 4 项新增行为回归。此修复只涉及 `web/app.js`、`web/app_test.js` 和本报告，没有修改后端或重跑数据库测试。
