# Vue 3 + TypeScript 与产品能力升级

日期：2026-12-02。用户确认使用 Vue 3 + TypeScript，并要求在前述产品体验、媒体、社交、推荐、观测和工程质量维度追赶参考项目。业务代码独立实现，不克隆/复制参考仓库。忘记密码继续按用户要求后置；K8s 和业务微服务不作为本轮目标。

## 本轮目标与验收

| 维度 | 本轮交付 | 核心验收 |
|---|---|---|
| 正式用户端 | Vue 3 + TS、路由、Pinia、完整替换原生演示端 | 原注册/登录/安全/主页/关系/通知/发布/互动能力不倒退；旧实现验证迁移后删除 |
| Feed 消费 | 沉浸式单视频连续浏览、键盘/滚轮/触摸切换、连续分页、相邻预加载 | 只有当前视频播放；切页/隐藏时停止；请求取消及账号切换不串状态 |
| 媒体上传 | 持久上传会话、分片、校验、续传、幂等合并、过期清理 | 刷新后重新选择同一文件能恢复；跨账号拒绝；重复/冲突/丢响应不重复发布 |
| 发现与推荐 | 搜索、规则召回/排序、作者打散和曝光去重、稳定分页 | 不伪称机器学习；有可解释规则和真实数据测试，仍尊重内容可见性 |
| 社交与实时 | 分页私信、会话未读、SSE 通知与重连 | 本人隔离；游标恢复；鉴权失效关闭；重连不重复产生业务效果 |
| 监控与播放质量 | HTTP 延迟、队列积压/处理、播放 QoS、Prometheus/Grafana | 看板使用真实指标；本地绑定端口；拒绝任意标签/高基数字段 |
| 工程验收 | TS 类型检查、组件/行为测试、Go/真实服务/race、浏览器、CI 配置 | 记录命令、数据与限制；不把配置存在当作远程 CI 或生产容量通过 |

## 实现顺序与分工

1. 共享契约和 Vue 工程基础；保留旧端至替代端可运行。
2. 前端基础/账号社区 agent、媒体续传 agent、发现社交 agent 独立并行；主 agent 实现 Feed 播放与观测、负责共享接口和接入。
3. 构建新用户端，逐条验证原有业务；修复交叉审查发现。
4. 清理旧端与未接入代码，部署并运行真实服务、浏览器和最终回归。

## 依赖与下载授权

用户已批准本项目 Vue、TypeScript、Vite、Vue 插件、Vue Router、Pinia、vue-tsc、Vitest、Vue Test Utils、jsdom 及必要传递依赖；批准官方 Prometheus/Grafana 稳定镜像。使用现有 Node/包管理器，固定解析版本和锁文件。不包含参考仓库、新系统工具、其他镜像或服务。

## 共享集成边界

- 前端目录 `frontend/`；构建到 `web/dist/`；Go 同源提供页面、API、媒体与 SSE。
- 前端共同使用 `src/api.ts`（`api<T>(path, options)`，path 不含 `/api/v1`）、`src/types.ts` 和 `src/stores/auth.ts`（`user`、`epoch`、`ensure()`、`login()`、`logout()`、`setUser()`）。认证 Cookie 仅由服务器维护。
- 前端路由：`/`、`/following`、`/hot`、`/favorites`、`/users/:id`、`/publish`、`/notifications`、`/settings`、`/search`、`/messages/:id?`；详情使用 `/?video=<id>`，支持分享直达。
- 主 agent 独占共享 Go `server.go`、平台/指标/入口、构建与部署；子模块提供独立 `register…Routes(mux)`，避免多人覆盖路由文件。
- 新迁移顺序：媒体 `006_upload_sessions.sql`，发现/社交 `007_discovery_social.sql`；集成测试清理新表由主 agent 统一协调。

## 2026-12-02 当前交付

前端和 OpenAPI 版本为 **0.3.0**。Vue 用户端已接入真实 API 并构建进 Go 的 `web/dist/`；原生页面的 12 个源码/测试文件已移除，生产静态入口只保留 Vue 构建产物。当前以真实服务测试、Linux race 和 HTTP 冒烟为已执行证据。**新 Vue 浏览器验收未完成：初查发现并修复了 Go 嵌入遗漏下划线资源的问题，随后浏览器工具拒绝当前 URL，不能声称完整交互与窄屏验收通过。**

| 维度 | 已落地 | 明确边界 |
|---|---|---|
| 用户端 | Vue Router、Pinia、账号/安全/主页/关系/通知/发布/互动页面；中文提示与账号切换隔离 | 忘记密码按用户要求后置；没有管理员产品或审核运营后台 |
| Feed | 当前视频播放控制，键盘/滚轮/触摸切换，游标续页，相邻预加载，有限历史保留，请求取消与代际检查 | 实际设备播放策略、窄屏操作仍需最终浏览器验收；不是已证明的播放 SLO |
| 媒体 | 持久分片会话、SHA-256 校验、刷新后重新选择文件续传、幂等完成/发布、账号与全局额度、过期/孤儿清理 | 本地或共享卷；无对象存储、转码/CDN、自动封面、病毒扫描；浏览器整文件哈希仍可能占用最高 128MiB 缓冲 |
| 推荐与搜索 | 最近 1000 条候选规则排序、作者兴趣/关注加权、24 小时已曝光过滤、作者打散；5 分钟本人快照；字面 SQL 搜索 | 无机器学习、全库召回或效果 A/B 结论；搜索不是全文引擎，大数据量成本尚待测 |
| 私信与实时 | 互关后文本私信、请求幂等、方向性已读水位；Cookie 鉴权 SSE、持久恢复、Redis 唤醒、断线重连 | 无群聊、附件或端到端加密；持久消息与实时记录保留清理策略尚待补齐 |
| 观测 | HTTP 延迟直方图、Outbox 积压与新鲜度、播放 QoS、SSE/媒体可用性；18 个 Grafana 面板、6 条 Prometheus 规则 | 无 Alertmanager/外部通知，未接真实 Kafka offset lag 或 Rabbit DLQ 深度 exporter；单机非高可用 |
| 工程 | 四真实服务测试、真实服务 Linux race、Vue 类型检查/测试/构建、真实 HTTP smoke、全栈 CI 配置 | 远程 CI 未触发；短样本不代表容量；最终 Vue 浏览器验收待完成 |

详细协议与约束：[媒体续传](resumable-upload.md)、[发现与社交](discovery-social.md)、[监控](observability.md)。

## 固定依赖

`frontend/package.json` 与 `pnpm-lock.yaml` 固定本轮依赖，不自动追逐新版本：Vue **3.5.46**、TypeScript **5.9.3**、Vite **8.4.0**、`@vitejs/plugin-vue` **6.1.0**、Vue Router **4.6.5**、Pinia **3.0.4**、vue-tsc **3.3.14**、Vitest **4.1.12**、Vue Test Utils **2.6.0**、jsdom **31.0.1**、`@types/node` **24.19.4**；pnpm **11.25.0**。Node 要求 `>=24.15.0`，本机验收使用 **24.22.3**。监控镜像固定 Prometheus **v3.16.0**、Grafana **13.3.2**。

## 已执行验收与证据

- 全量 Go 真实服务测试和 Linux `go test -race -p=4 ./... -count=1 -v` 均成功退出；各有 **42 项真实服务集成 PASS、0 FAIL、0 SKIP**，race 未报告 `WARNING: DATA RACE`。使用真实 MySQL、Redis、RabbitMQ、Kafka，见 [集成日志](evidence/vue-upgrade-integration-2026-12-02.log) 与 [race 日志](evidence/vue-upgrade-race-2026-12-02.log)。这不证明所有分布式故障时序或容量。
- 最终已归档的 Vue 测试为 **15 个文件 / 52 项通过**，见 [前端日志](evidence/vue-upgrade-web-2026-12-02.log)；含新增的账号菜单私信入口/未读数回归，类型检查与 Vite 构建通过。Go 嵌入改为 `all:dist`，逐文件 HTTP 字节/MIME 与构建产物一致性回归保留 [红](evidence/vue-assets-embed-red-2026-12-02.log) / [绿](evidence/vue-assets-embed-green-2026-12-02.log) 证据。
- 真实 HTTP 冒烟 **9 组 PASS**：发布与主页关系、通知水位、持久续传/推荐/字面搜索、私信/SSE/跨进程唤醒、QoS 指标、完整发布关注互动/Kafka、耐久热榜、越权/删除/取关、会话与改密，见 [smoke 日志](evidence/vue-upgrade-smoke-2026-12-02.log)。
- 本机 Prometheus `/api/v1/targets` 实读 `api`、`worker`、`behavior-consumer` **3 个 target 全部 up、lastError 为空**；规则接口读到 6 条规则。看板 JSON 含 18 个面板，不能写成 18 套看板，也没有据此声称浏览器已逐面板验收。
- 最终 API 已使用缓存镜像和依赖离线重建部署；**17 个构建文件逐字节和 MIME 校验、11 条 SPA 深链接、3 类缺失资源 404、就绪与推荐接口**全部通过。实读 Grafana 已加载的看板为 18 个面板，见 [部署资源与监控证据](evidence/vue-runtime-assets-2026-12-02.log)。后续窄范围 Go test、vet、build、module verify 见 [最终检查](evidence/vue-final-checks-2026-12-02.log)。
- HTTP 热缓存记录：2000 请求、并发 8、错误 0，P50/P95/P99 为 **2.098 / 3.053 / 3.715ms**，但总时长仅 **0.5575387 秒**，见 [原始样本](evidence/vue-upgrade-http-sample-2026-12-02.json)。这是同机极短样本，**不报告持续 QPS，也不据此推导容量**。
- `.github/workflows/go.yml` 已配置四个真实服务、前端安装/测试/构建、Go race/vet/build/module verify 和 smoke；本项目未推送触发远程运行，**远程 CI 仍未验证**。

## 尚待验收与后续价值

代码、后端、重部署与 HTTP 资源/路由验收已有上列证据；旧端资源已清理。Vue 页面完整浏览器和窄屏验收因工具无法验证当前地址而受阻，保持未完成。随后优先做持续负载/积压恢复和故障实验、保留清理策略、缓存回源/SQL 与真实 broker lag 指标；对象存储、转码、审核/RBAC、管理端和高可用按明确需求继续推进。当前没有声称与任一参考项目全面持平，也不新造图片整体完成百分比。
