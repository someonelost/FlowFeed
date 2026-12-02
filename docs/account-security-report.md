# 账号与安全补齐记录

> 历史阶段记录：本文涉及的 `web/*.js` 页面实现和 Node 测试属于 Vue 迁移前快照，旧文件已移除。当前正式源码为 `frontend/`，构建入口为 `web/dist/`；最新能力与验收边界见 [Vue 升级说明](vue3-product-upgrade.md) 和 [验证记录](verification.md)。

日期：2026-12-02。账号业务独立实现，沿用现有 PBKDF2 密码派生、服务端摘要会话、HTTP 鉴权与 CSRF 检查；没有引入第二套认证或额外依赖。

## 完成范围

- 用户菜单新增“账号与安全”入口，由主 agent 接入 `FlowFeedSecurity.create(context)`。
- 验证当前密码后修改密码；新旧密码必须不同，新密码按 UTF-8 计算 10～128 字节。
- MySQL 事务内同时更换密码摘要、删除本人全部会话。成功后清 HttpOnly Cookie，前端统一切回访客状态。
- 本人有效登录会话列表、当前会话标记、会话到期时间；支持退出其他会话、退出全部会话。
- 会话视图不包含令牌或完整令牌摘要，不虚构设备型号/IP。12 位显示编号只用于辨认，不能用于鉴权。
- 真实登录通过用户行锁与预期密码摘要匹配创建会话，阻止“旧密码已验证，但保存会话晚于改密”的并发穿透。
- 新建登录会话时清理本人过期会话，最多保留 20 个有效会话；超过后移除最早到期的会话。
- 用户切换/关闭面板时清空密码字段，并拒绝旧账号迟到的会话响应写回界面。
- 关闭面板只取消界面读取；已提交的改密/全部退出成功仍按提交时账号和登录代际清理当前登录，避免出现“Cookie 已失效但页面仍显示登录”。会话读取有独立序号与取消信号，旧刷新不能覆盖撤销后的列表。

用户本轮明确要求跳过忘记密码，因此没有找回按钮、邮箱/SMTP 配置、恢复接口、恢复表或未接入草稿。无需新 SQL 迁移。

## API

| 方法 | 路径 | 行为 |
|---|---|---|
| POST | `/api/v1/me/password` | `{old_password,new_password}`；成功后本人全部会话失效 |
| GET | `/api/v1/me/sessions` | `{items:[{id,expires_at,current}],max_sessions:20}` |
| POST | `/api/v1/me/sessions/revoke-others` | 保留本次请求会话，退出本人其他会话 |
| POST | `/api/v1/me/sessions/revoke-all` | 退出本人全部会话，并清浏览器 Cookie |

均要求现有身份鉴权。Cookie 写请求保留同源 Origin 检查；旧密码错误返回中文 400 `current_password_invalid`，不会误报登录过期。密码尝试有额外进程内限流。

## 验证

本模块实际执行：

- `go test ./internal/core ./internal/httpapi -run Account -count=1`：PASS（3 项核心规则测试、2 项 HTTP 组件测试）。
- `go vet ./internal/core ./internal/httpapi ./internal/storage/mysql`：PASS。
- `node --check web/security.js`：PASS。
- `node --test web/security_test.js`：8 PASS（含账号切换旧响应、确认密码校验、错误/成功改密、关闭后成功回执、同账号重登隔离与撤销后旧刷新）。
- MySQL 新增 `TestIntegrationAccountPasswordRevocationRejectsStaleLogin` 与 `TestIntegrationAccountSessionCapAndOwnerRevocation`。为避免多个 agent 并行清同一测试库，本模块未运行真实 SQL 测试；由主 agent 收齐后统一使用独立 `flowfeed_test` 库执行。没有设置 DSN 时明确 SKIP，不能计为联调成功。

会话撤销不取消已开始执行的请求，其他客户端会在下次鉴权时收到 401；本功能不宣称具备远程设备识别或分布式实时踢出推送。
