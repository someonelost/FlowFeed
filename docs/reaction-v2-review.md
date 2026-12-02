# 互动命令任务独立审查

> 历史阶段记录：本文涉及的 `web/*.js` 页面实现和 Node 测试属于 Vue 迁移前快照，旧文件已移除。当前正式源码为 `frontend/`，构建入口为 `web/dist/`；最新能力与验收边界见 [Vue 升级说明](vue3-product-upgrade.md) 和 [验证记录](verification.md)。

日期：2026-12-02。本代理没有实现互动模块；本次为只读源码审查，仅新增本报告。审查输入为设计文档、计划 Task 2、`reaction-commands-v2-report.md` 与 `.superpowers/reaction-v2-review.txt`，并核对当前源码以补足新文件与变化。

## 结论

- **设计符合性：后端核心符合；客户端终态收据处理存在一个缺口，需要修复。**
- **任务质量：需要修改，1 项 P2；未发现阻止采用该后端方案的结构性问题。**

主任务已报告本次 5 项真实 MySQL 命令测试全部 PASS，包括派生 Outbox 冲突回滚；core/HTTP/Node 既有测试通过。本代理没有重复运行这些检查，也不将它们写为独立执行证据。下述发现来自没有被现有测试覆盖的客户端分支。

## 发现

### P2：重试返回 superseded/rejected 收据时，客户端仍切换选中状态并调整计数

位置：`web/app.js:48`，`card()` 内互动按钮处理器。

`api()` 收到 `{accepted:true,command:{status:"superseded"/...}}` 后，只检查 `accepted`，随即清空请求、执行 `total+=active?-1:1;active=!active`。`accepted` 的含义是该历史命令曾被可靠接收，不能推导这条命令当前仍是有效意图。后端正确允许精确重试返回终态收据，因此这个分支可以发生。

具体时序：

1. 标签页 A 提交点赞命令，服务端接收成功，但响应丢失；A 保留稳定 request ID，界面尚未切换。
2. 标签页 B 提交取消命令，较新版本成为最新意图；A 的命令变为 superseded。
3. A 再次点击重试，后端返回原命令的 `202 accepted=true,status=superseded`。
4. A 将按钮切成已赞并加一，与最新状态相反。类似地，命令因作品删除被 rejected 时，精确重试仍使旧卡片展示操作成功。

建议：`pending` 可以展示已接收的乐观状态，`applied` 表示该命令的事实事务曾应用；对 `rejected` 或 `superseded` 不执行该次乐观切换，应提示终态并重新获取当前服务端状态。正常更新也应使用收据的目标 active，而不是盲目取本地反值。增加 Node 回归，分别返回 superseded/rejected 收据，断言不错误显示成功、请求身份可重新开始或正确恢复。

## 已核查的后端性质

| 性质 | 源码证据与判断 |
| --- | --- |
| 接收不等于事实落库 | `reaction_commands.go:41-107` 只写意图、命令与 Outbox；HTTP `handlers.go:318-324` 返回 202/Location，未调用同步 React。 |
| 身份冲突和重试 | `reaction_commands.go:45-58,78-92` 使用 actor 命名空间；同 ID 不同 video/kind/active 拒绝，精确重试复用原收据；在删除前检查已有收据保证重试可恢复。 |
| 版本顺序 | `reaction_commands.go:68-102` 在意图行锁下分配版本，并标记旧 pending 为 superseded。Worker 使用数据库中的 latest/version，消息乱序不会把旧期望覆盖回来。 |
| 消息真实性 | `reaction_commands.go:115-124` 从命令 ID 取 actor/video/kind/active/time 并与消息校验；消息不决定持久事实载荷。 |
| 重复执行 | `reaction_commands.go:132-146` 锁意图、命令并检查 pending；终态命令重复消费无副作用。 |
| 原子事实与派生 | `reaction_commands.go:148-174` 的事实、signed delta 对应派生 Outbox 和命令完成在同一事务；确定性 effect/heat ID。源代码清楚支持主任务所报告的冲突回滚测试。 |
| 删除处理 | Worker 与删除协调视频锁，最新 pending 遇非 published 为 rejected；不写 reactions，也不产生派生效果。物理删除当前未提供，不作为本任务假想输入。 |
| 私有覆盖 | `relations.go:140-162` 用单条 MVCC UNION 将 pending 意图覆盖事实；applied 后转读同事务提交的事实，rejected 不覆盖。 |
| 收藏列表 | `videos.go:79-83` 用同条查询里的 pending 覆盖，否则读事实；已删除内容仍由外层 published 过滤。 |
| 收据所有权 | `reaction_commands.go:34-38` 按命令 ID 和 actor 联合读取；HTTP 路由要求认证，未知/他人命令均不泄露。 |
| Worker 接线 | `processor.go:30-33` 调用窄命令接口；派生 reaction.changed 分支继续先幂等计数再失效 count cache 和通知。 |

## 边界与后续验证

入口仍有 MySQL 可靠命令写入；本方案没有承诺消除数据库写。最新状态合并可以跳过尚未物化的中间状态，报告已经明确。同步基线 `Core.React`/`Store.SetReaction` 留在内部接口，当前生产 HTTP 没有调用；后续若增加其他入口，必须继续遵守命令写路径。

实际发布前仍应由主任务确认新的真实 broker smoke、迁移、应用镜像和最终 race 结果；本报告不替代跨模块整体验证。命令终态客户端回归修复后，可对该一项做范围复核。

## 单项修复范围复核

2026-12-02，核对 `.superpowers/reaction-client-fix-review.txt`、实现报告附录以及当前 `reactionButton()` 和 Node 回归。本次只复核原 P2 及该修复引入的相关变化，没有重跑测试、没有修改业务代码。

**原 P2：已解决（ADDRESSED）。设计符合性通过，任务质量通过。**

- `superseded` / `rejected` 在修改 active 或计数前进入专门分支，清除历史请求身份、刷新当前列表并解释终态原因；不再盲目显示操作成功。
- `pending` / `applied` 使用 `command.active` 作为目标，仅在显示状态确实发生变化时调整计数，不再直接取本地反值。
- 网络失败或无效收据保留稳定 request ID；历史 applied 重试额外刷新当前状态，覆盖另一设备已经产生新意图的情况。
- 四项新增 Node 行为回归覆盖 superseded、rejected、显式目标状态及历史 applied 重试，并保留原两项导航竞态。主任务已独立确认共 6 项 PASS；本代理阅读断言与实际处理分支确认相符，没有将其写成自己重新执行。

未发现本次修复引入的新阻断问题。此前后端审查结论保持有效；原始“需要修改”结论由本节的范围复核结果更新。
