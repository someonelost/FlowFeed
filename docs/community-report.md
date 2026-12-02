# 用户主页、作品与关系页交付记录

> 历史阶段记录：本文涉及的 `web/*.js` 页面实现和 Node 测试属于 Vue 迁移前快照，旧文件已移除。当前正式源码为 `frontend/`，构建入口为 `web/dist/`；最新能力与验收边界见 [Vue 升级说明](vue3-product-upgrade.md) 和 [验证记录](verification.md)。

日期：2026-12-02。业务代码与页面均在现有 FlowFeed 中独立实现；没有下载依赖、参考仓库、代码或图片。

## 本轮完成

- 用户名菜单可接入 `FlowFeedCommunity.openOwn()` 打开本人主页；作品卡片作者名称可接入 `open(userID)` 打开作者主页。具体入口由主 Agent 统一集成。
- 公开主页显示用户名、显示名称、个人介绍、已发布作品数、关注数、粉丝数和当前访问者的关注状态。
- 作品、关注和粉丝三个视图；关注/粉丝列表中可直接进入用户主页，也可返回上一位作者。
- 关注/取消关注与主页面共享 `state.following`，并触发 `onFollowChange`，避免主页与主信息流各自保留矛盾状态。
- 本人作品可删除，完全复用共享视频卡片的确认/删除请求；社区只用 `onDeleted` 回调更新主页作品数，主信息流刷新由共享卡片负责，避免重复请求和重复视频卡片实现。他人作品没有越权删除入口，最终权限由原有后端校验。
- 加载中、空列表、分页、错误提示和重试；关闭页面取消请求并暂停播放器。切换作者/视图后，旧请求即使忽略取消也不能覆盖新页面。
- 账号变更后可调用 `onAccountChange()` 重新读取公开资料与访问者关系；关注回执同时校验账号 ID 与 `state.sessionGeneration`，既隔离切换账号，也隔离同账号注销后重新登录，面板代次只控制界面写回。

## 接口

| 接口 | 响应 |
|---|---|
| `GET /api/v1/users/{id}/profile` | `user`、`published_count`、`following_count`、`follower_count`、`is_following` |
| `GET /api/v1/users/{id}/following?limit=12&cursor=42` | `items`、可选 `next_cursor`、`has_more` |
| `GET /api/v1/users/{id}/followers?limit=12&cursor=42` | 同上 |
| `GET /api/v1/users/{id}/videos` | 复用现有作品卡片与复合时间游标 |

关系页每项为 `{user,is_following}`。公开 `user` 不含密码摘要、邮箱、恢复凭证或会话。可匿名浏览；如果主动携带失效或空的会话 Cookie、无效 Bearer，则明确返回 401，不静默降为访客。

关系游标为严格正十进制用户 ID，按关联用户 ID 升序向后读取；禁止负数、前导零、溢出、重复参数、未知参数、空值、错误 URL 编码。每页 1～50 条，查询最多读取 51 条判定下一页。

这属于实时关系列表，不是固定快照。翻页期间新建立且 ID 早于当前游标的关系，需要刷新第一页才能看到。不存在目标账号返回 404，不与“存在但暂无关系”混淆。

## 查询与结构

- 公开主页使用一个 SQL 语句读取资料与三个统计，避免多个独立语句产生中间状态。
- 关注与粉丝列表使用既有 `(follower_id,active,author_id)` / `(author_id,active,follower_id)` 索引，并在同一条有界查询中 JOIN 公开用户字段及访问者关系；没有逐用户应用层查询。
- 新增 `domain.CommunityRepository` 可选扩展接口，不增加 Worker 对页面读模型的依赖。不更换原有数据表、计数机制、视频流或资料编辑逻辑。
- `internal/httpapi/community.go` 提供 `registerCommunityRoutes(mux)`，由 HTTP 主入口注册。`web/community.js` 以无依赖模块提供 UI；共享 HTML、CSS 与静态文件嵌入由主 Agent 集成。

## 验证

已执行并通过：`go test ./internal/core ./internal/httpapi ./internal/storage/mysql -run Community -count=1`（核心和 HTTP 测试通过；真实 MySQL 测试因未提供 `FLOWFEED_TEST_DSN` 明确跳过），`go vet ./internal/core ./internal/httpapi ./internal/storage/mysql`、`node --check web/community.js`、`node --test web/community_test.js`。

Node 共 11 项行为测试覆盖：作者快速切换旧回包、页签旧回包、带游标失败重试、连续关注/取消、共享卡片删除回调不重复发请求、关闭取消、访客本人页限制、同作者重复点击、账号切换后旧关注回包隔离、本人关注列表取消后移除与统计更新、同账号注销再登录的旧关注回包隔离。

HTTP 测试覆盖访客/登录状态差异、隐私字段、失效/空凭证、参数错误及 404，并已通过。最初一次执行受并行集成期间尚未落盘的静态文件引用暂时阻断，文件落盘后复跑通过，没有写入占位实现。

`TestIntegrationCommunityProfileAndConnections` 已编写，包含真实建号/关注/取消、升序分页、不泄露密码、删除作品后统计及不存在账号；所有清库型测试只允许专用名称包含 `test` 的数据库。本子任务未对真实服务执行清库，实际 MySQL 验收由主 Agent 汇总后串行运行，避免多个 Agent 相互清理同一测试库。
