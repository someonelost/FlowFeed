# Vue 用户端基础与业务页面交付

2026-12-02，由前端基础 agent 独立实现；没有复制参考仓库、引入 UI 组件库或自行下载依赖，包版本/安装由主 agent 统一负责。

## 代码与职责

- `frontend/src/api.ts`：同源 Cookie、JSON/原始分片 body、中文错误、Abort 保留、请求会话代次。401 只使发起请求的当前会话失效。
- `stores/auth.ts` / `ui.ts`：身份初始化合并、账号代次、登录注册与退出、全局登录对话框与短提示；令牌不写 localStorage，不放 URL。
- `stores/activity.ts`：全站一条 EventSource；snapshot/notification/message 仅使权威查询失效；正常连接不轮询，断线使用 30 秒后备查询；隐藏页停止，显示时重连由 App 管理。
- `App.vue` / `router.ts`：路由、搜索、访客入口、账号菜单和键盘操作；访客隐藏通知/私信个人导航；私密页要求登录。
- 个人主页：公开资料与统计、作品/关注/粉丝分页、关注状态、本人删除后统计；复用主 agent 的 `VideoCard`，不另发删除请求。
- 资料与安全：资料修改、UTF-8 密码校验、会话列表/退出其他/退出全部。改密提交后离开页面也会应用全局撤销，同账号重新登录后的旧结果不能清掉新会话。
- 通知：分页、水位全部已读、单条已读、详情/作者跳转；旧列表不能恢复已读状态，账号变化立即清空私密结果。
- 搜索：服务端搜索与分页、取消旧查询、空/错/重试。
- 私信：会话列表、聊天历史与更早分页、互关注发送提示、稳定请求 ID 重试、按会话隔离草稿与请求、重放结果去重；单个对话发送不阻塞另一位对方的草稿。
- 原生 CSS、无外部字体/图片；暗色暖橙样式，桌面侧栏与窄屏底部导航。Vue 模板已按层级展开，未保留临时 stub。

## 共享契约

`api<T>(path, {method,body,signal,headers})` 的 path 不含 `/api/v1`；支持 JSON、Blob、ArrayBuffer、TypedArray 和 FormData。

`useAuthStore()` 提供 `user, epoch, ready, ensure(), login(username,password,displayName?), logout(), setUser(), requireUser()`；`useUIStore()` 提供 `authOpen, message, toast()`。

`VideoCard` 接收 `card`，发出 `open(card)`、`deleted(videoID)`，组件负责自身删除授权/请求/错误；页面只更新本地列表与统计。

## 本模块实际验证

最终集成更新：下方为模块开发阶段范围。全工程最终类型检查、15 个 Vitest 文件/52 项回归与 Vite 构建通过；API 已重建，17 个静态构建文件和深链接通过真实 HTTP 验证。详见 [前端日志](evidence/vue-upgrade-web-2026-12-02.log) 与 [运行日志](evidence/vue-runtime-assets-2026-12-02.log)。新 Vue 页面完整浏览器验收因工具无法验证地址而未完成，不借用旧原生页结果。

- 本地 `vue-tsc --noEmit` 通过（包含同工程已落盘的其他 Vue 模块）。
- 本模块 8 个 Vitest 文件、26 项行为回归通过：API 4、auth 3、activity 6、App 2、settings 4、profile 2、notifications 2、messages 3。
- 回归覆盖跨 realm Abort、二进制分片不被 JSON 化、旧身份失败/401、关闭后的改密回执、同账号重登、读版本、SSE 重放/后备查询/停止、主页和私信切换、发布者草稿隔离与稳定消息请求 ID。
- 此处是组件和状态行为验证，API 使用 mock；真实后端、镜像、浏览器和完整项目最终验证由主 agent 统一执行，不能写成上述组件测试已经证明端到端成功。

忘记密码按用户明确要求不包含在本轮，不保留空按钮或恢复机制草稿。
