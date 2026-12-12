# 持久分片上传与恢复

本模块独立实现，复用既有 MySQL 驱动、媒体适配器和发布幂等协议；没有新增 Go 依赖、FFmpeg、对象存储或参考仓库代码。前端使用本轮获准的 Vue 3 + TypeScript 工程。

## 使用流程

选择视频后，浏览器计算整文件 SHA-256，提交上传元数据。相同账号、文件类型和整文件指纹会复用已有会话；页面刷新后重新选择同一个原文件，服务器会返回已接收分片，客户端只发送缺少的部分。

视频支持 MP4/WebM，最大 128 MiB；可选封面支持 JPG/PNG/WebP，最大 5 MiB。两者采用同一个分片协议，每片 4 MiB，最后一片必须精确等于剩余大小。视频最多 32 片，封面最多 2 片。文件名称仅作显示，不参与文件系统路径。

每个账号最多同时保留 3 个尚未回收的接收任务。接收会话从创建起有效 24 小时；每次传片不会无限延长过期时间。完成收据继续保留，同文件可复用已完成媒体；文件已丢失时，重新选择原文件会以同一会话 ID 重新接收，修复后媒体路径保持一致。发布成功与否由独立的 `/videos` 请求及其稳定 `request_id` 决定，合并完成不等于作品已发布。

## API

全部接口使用现有身份鉴权与同源写入规则。上传 ID 是服务器生成的 32 位随机十六进制字符串；分片编号从 **0** 开始。

| 方法 | 路径 | 输入 / 输出 |
|---|---|---|
| POST | `/api/v1/uploads` | `{filename,kind:"video"或"cover",mime,size,sha256}` → `Upload`，新建或复用返回 201 |
| GET | `/api/v1/uploads/{upload}` | 本人会话与 `received_parts:[{number,size,sha256}]` |
| GET | `/api/v1/me/uploads` | `{items:[Upload]}`，至多 3 个未完成/待清理会话；列表不读取逐片明细，恢复使用创建/详情响应 |
| PUT | `/api/v1/uploads/{upload}/parts/{part}` | 原始二进制，`Content-Type: application/octet-stream`、`X-Chunk-SHA256` → `{number,size,sha256}` |
| POST | `/api/v1/uploads/{upload}/complete` | 无需请求体 → `{media_path,kind,status:"completed"}` |
| DELETE | `/api/v1/uploads/{upload}` | 取消未完成会话与临时分片；完成媒体返回 409，不能被此接口删除 |

`Upload` 另含 `id,user_id,filename,kind,mime,size,sha256,chunk_size,part_count,status,created_at,expires_at,media_path?`。其他账号访问返回 404；无效分片/校验/格式返回中文 400；超过单片上限返回 413；配额冲突为 409 `upload_quota`；过期为 410 `upload_expired`，包含接收超时及 `expiring` / `expired`，在 GET/PUT/complete 上统一。`cancelled` 可读，不能再写或完成。已有片的相同内容可重复提交，不同内容返回冲突或校验失败。

## 持久性和并发边界

- `upload_sessions` 和 `upload_parts` 是持久元数据。创建时锁介质预算行，约束配额和同指纹创建；所有分片、合并、取消及过期清理都锁会话行，因此多个 API 进程不会同时修改同一个上传。纯分片写不持有全局预算锁。
- 网络请求体先在事务外读取为最多 4 MiB 缓冲，慢速客户端不会在接收网络字节时持有数据库事务。随后在会话锁内写入、同步并原子重命名临时分片。
- 磁盘成功但 SQL 提交失败时，重试会验证已有片并补上元数据。合并采用由会话 ID 派生的固定媒体名称，校验整文件大小/摘要和实际 MIME 后再原子重命名；SQL 提交失败后再次合并会校验并复用这个相同的完成文件。
- 最终合并最多处理 128 MiB，校验和文件同步只持有该上传的会话锁；之后以短事务按预算锁、会话锁的顺序登记资产。若最后登记未提交，重试可复用已校验的固定路径；取消或过期只在该路径未登记且无作品引用时删除，并在清理成功后归还预算。这是单机/共享媒体卷下的明确取舍；多主机无共享存储并不受此方案支持。
- 清理只删除媒体根目录内的 `.uploads/<owner>/<session>`，目录与会话标识严格验证，拒绝符号链接和遍历。完成媒体位于公开拥有者目录，不会被取消或过期清理删除。

取消和过期采用两阶段清理：先提交 `cancelling` / `expiring`，再删临时文件，最后提交 `cancelled` / `expired` 并释放预留。进程退出或 SQL 提交失败会留下可重试的待清理状态，不会把已删分片继续宣称为可接收；预留也不会提前释放。

API 生命周期调用 `Core.CleanupExpiredUploads(ctx, files, limit)`，启动后立即执行、随后每 10 分钟执行一批（最多 100），并随应用上下文退出。主 agent 接入生命周期。取消/过期状态元数据和完成收据目前保留；历史元数据的长期保留期仍需独立治理。

## 介质预算与孤儿回收

`media_budget`、`media_usage`、`media_assets` 共同记录接收预留与已完成媒体。默认开发阈值为每账号 **1 GiB / 1024 个对象**、全局 **8 GiB / 8192 个对象**；不是可宣称的生产容量结论。创建接收会话即预留整文件字节与一个对象，完成只把预留转成 asset，不重复计费。因此循环上传完成但不发布也不会逃逸字节/对象预算。

预算变更统一先锁全局预算行，再锁会话/asset，事务内维护账号和全局账本。发布事务必须在写视频前调用 `protectPublicationMedia`，并与垃圾回收共用同一预算锁；缺少有效 asset 的路径不能发布。未发布完成媒体超过 24 小时可被回收，任何 `videos` 行仍引用的媒体（包括软删除作品）都受到保护。回收事务重新检查时间、状态和引用，旧候选不会删除刚刚重新完成的文件。

旧 `/media` 接口也必须先 `CheckMediaAdmission` 做不预留的最低额度检查，保存后经 `AdoptMedia` 纳入账本；失败补偿使用 `ReleaseMedia`，而不是绕过 SQL 引用检查直接删文件。该预检与正式预留复用同一预算比较规则。旧媒体由维护命令显式预览后再登记；已有数据超过开发阈值时保留原文件、阻止新准入，不通过删除旧数据伪造可用空间。`CleanupUnpublishedMedia` 回收未发布的完成 asset。主 agent 负责把这些契约接入旧接口、生命周期和失败降级；补偿失败后必须停写并维护，不能靠重复重试积累未计账文件。

预算衡量已承诺的持久介质，不把合并临时副本当作零成本；需要额外磁盘余量。HTTP 层使用同一全进程两个工作槽约束分片缓冲、合并和旧上传；分片进入缓冲前先验证身份、会话和摘要。多 API 进程各有本地工作槽，不能把它当成跨集群并发限制。文件系统或 SQL 故障时需保守保留账本与待清理状态，不宣称坏磁盘仍能强行释放空间。

## Vue 客户端

`useUpload` 管理文件指纹、服务器确认进度、缺片补传、合并、发布与暂停；`UploadView` 只组织表单和交互。分片进度代表服务器已确认字节，不把浏览器已写入网络缓冲当作上传完成。

跨页面只在本机保存账号对应的发布载荷摘要和随机操作编号，不保存密码、Cookie、令牌或 File 对象。重新选择相同文件可从服务器恢复；重新输入相同发布信息可重试同一发布意图。若浏览器禁用/耗尽本地存储，客户端在第一次发布请求前明确阻止并提示原因，避免刷新后以新编号重复发布。上传本身已完成的媒体仍保留。

账号/会话代次变化会取消旧任务，迟到的成功、失败和任务列表不会污染新账号。暂停后保留表单与服务器已确认分片。浏览器无法永久替用户保留文件权限，刷新后需要重新选择原文件；不是自动读取用户磁盘。

整文件指纹使用 Web Crypto，需读取最多 128 MiB 的文件内容，内存占用有界但并非恒定 4 MiB。当前只做大小、摘要与 MIME 嗅探，不冒充完整容器解码、恶意内容扫描、转码、自动封面生成或 CDN 治理。

## 实际检查

主 agent 最终补验：本模块下面记录的是独立开发阶段；后续全量真实 MySQL/Redis/RabbitMQ/Kafka 测试与 Linux race 已通过，包含这里列出的 7 项真实上传/账本用例，0 SKIP。真实 HTTP 也通过分片恢复、重放/冲突/归属、合并与发布幂等。证据见 [全量集成](evidence/vue-upgrade-integration-2026-12-02.log)、[race](evidence/vue-upgrade-race-2026-12-02.log)、[HTTP 冒烟](evidence/vue-upgrade-smoke-2026-12-02.log)。新 Vue 上传页面的完整浏览器验收仍未完成，不能用协议通过代替页面验收。

### 模块开发阶段记录

- `go test ./internal/core ./internal/media ./internal/httpapi ./internal/storage/mysql -count=1`：PASS。新增媒体 4 项、HTTP 3 项，真实 SQL 在缺少 DSN 时明确跳过。
- `go vet ./internal/core ./internal/media ./internal/httpapi ./internal/storage/mysql`：PASS。
- 前端 `node node_modules/vue-tsc/bin/vue-tsc.js --noEmit`：PASS。
- `node node_modules/vitest/vitest.mjs run src/composables/useUpload.test.ts`：10 PASS。覆盖缺片恢复、完成复用、响应丢失后跨页面保留发布编号、输入变化、并发提交、暂停、同账号重登、迟到列表及本地存储不可用。
- 待主 agent 统一真实 SQL 验收：7 项上传/介质预算用例，覆盖并发传片/合并、配额及过期、FS 成功 SQL 回滚恢复、缺文件同 ID 修复、全局并发预算、24 小时回收/发布引用栅栏、取消删 FS 后提交失败恢复。本模块没有自行清理测试库或业务库。

测试库清理必须先删 `upload_parts`、再删 `upload_sessions`，并在 `users` 前删 `media_assets` / `media_usage`；`media_budget` 保留 singleton=1，重置 `used_bytes/object_count`。
