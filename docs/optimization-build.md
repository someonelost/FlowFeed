# 统一、离线优先的可验证构建

日期：2026-12-02。本轮只使用现有 Node/Go 和已批准安装的依赖，没有新增包、系统工具、镜像或下载器。没有重建曾被安全软件删除的 `scripts/dev.ps1`。

## 问题与入口

原流程要求先手动构建 Vue，再编译 Go。直接执行 Go/Docker 构建可能将旧 `web/dist/` 嵌入新二进制；只验证磁盘与嵌入产物相同，也不能判断它们是否对应当前前端源码。

现在使用一个跨平台入口：

```text
node scripts/build.mjs
```

默认顺序：

1. 检查 Node 版本、运行构建入口自身回归并检查已安装的前端工具；缺依赖明确失败，不自动安装。
2. 前端 `vue-tsc --noEmit`、Vitest 行为测试。
3. Vite 在 `bin/` 下的临时目录构建，检查构建期间源码没有变化，生成清单。
4. 将完整候选替换到 `web/dist/`，保留旧目录作为回退副本。
5. 使用**本次新生成的产物**执行 Go tests、vet、module verify，再编译全部 `cmd/` 命令。
6. 再次核对前端来源、产物及 Go/迁移源文件没有在检查/编译期间变化。
7. 输出二进制清单，安全替换目标目录；成功后移除旧产物备份。Go 检查失败会恢复原 `web/dist/`。

子进程不经过 shell，路径含空格、中文及参数中的 shell 字符不会被拼成命令执行。子进程非零状态传递为构建失败，停止后续阶段。构建失败不自动部署、不重启服务。

## 可用命令

```text
# 原生平台：前后端检查、构建所有命令
node scripts/build.mjs

# 主机执行检查，最后交叉编译 Linux/amd64；沿用本地 runtime 镜像目录
node scripts/build.mjs --goos linux --goarch amd64 --output-dir bin/runtime-v2

# 在支持 race 的本机环境执行 Go race 检查
node scripts/build.mjs --race

# 只检查并构建前端，仍执行类型和行为测试
node scripts/build.mjs --frontend-only

# 只验证现有前端清单：不构建、不修改 dist
node scripts/build.mjs --verify-web

# 构建入口自身回归
node --test scripts/build.test.mjs
```

默认二进制目录为 `bin/<goos>-<goarch>/`。`--output-dir` 仅接受 `bin/` 的命名直接子目录，拒绝替换含缓存、子目录或其他无关文件的目录。已有无清单的目录只可包含本次目标命令；例如将 Linux 命令放进含 Windows `.exe` 的目录会明确失败。旧清单中已退休的命令会随完整目录替换移除。

`--race` 针对主机测试平台，需要主机已有 CGO/race 所需环境；交叉编译只作用于最终二进制，最终产物使用 `CGO_ENABLED=0`。脚本不会安装编译器。Windows 本机无需 race 时使用默认命令；Linux 的 race 可继续由现有容器或 CI 执行。

## 来源和产物证明

`web/dist/build-manifest.json` 保存：

- 清单格式与前端版本。
- 前端源码、配置、锁文件和构建入口的 SHA-256；文本输入将 CRLF 规范为 LF，避免 Git Windows/Linux 检出换行造成伪陈旧；二进制输入按原始字节。路径均为仓库相对路径，不记录本机用户名或绝对路径。不包含 `node_modules`、coverage 等缓存。
- 每个构建文件的相对路径、字节数与 SHA-256，包含下划线开头的 Vue 辅助 chunk。

清单不把自己递归纳入产物哈希，也不添加每次都变化的时间戳。`--verify-web` 会重新计算来源和完整文件集合，因此能发现源码/锁文件变化、产物损坏、缺文件及额外文件。这是可追溯和防陈旧检查，不是数字签名或供应链可信执行证明。

二进制目录的 `build-manifest.json` 另外记录目标平台、Node/Go 版本、前端清单哈希、Go/迁移源码摘要、各项检查及二进制摘要。只记录真实服务测试变量是否已配置，不记录 DSN、密码或令牌。`goTest: true` 表示测试命令成功退出；若真实服务环境未配置，集成用例仍可能按其契约跳过，不能把它当作真实服务已执行。

生成资源仍由现有 `//go:embed all:dist` 嵌入，现有 `web` 回归会校验构建文件的嵌入、HTTP 字节与 MIME。没有新增一套静态资源服务。

## 网络与缓存边界

Go 子进程设置 `GOPROXY=off`、`GOSUMDB=off`、`GOTOOLCHAIN=local`、`-mod=readonly`。缺少工具链或模块时失败，不触发自动工具链/模块下载；前端直接运行已经安装的受批准工具，不调用自动安装命令。

GitHub Actions 保留四个真实服务。依赖准备是可见的独立步骤：前端 frozen-lock 安装、`go mod download`；随后调用同一构建入口并启用 race，再使用目标目录运行四个进程和原 HTTP smoke。诊断产物增加两个构建清单。该配置尚未推送触发，不能声称远程 CI 已通过。

Dockerfile 未新增 Node 构建镜像，也没有自动拉取行为。完整脚本成功后，已有 `Dockerfile.runtime` 可使用 `bin/runtime-v2` 中的 Linux 命令构建镜像；镜像构建、启动和验收由主 agent 统一完成。直接绕开此入口执行裸 `go build`/Dockerfile，并不会自动获得本脚本的防陈旧检查。

## 本 agent 实际验证

- 构建脚本自身 9 项回归通过：依赖缓存排除/源码指纹、CRLF 与二进制区别、下划线 chunk、源码/产物漂移、不完整输出、发布恢复、后续 Go 失败的前端回退、不同平台/无关目录保护、含空格参数与退出码、参数冲突。
- `node scripts/build.mjs --help`、语法检查和差异空白检查通过。
- 未覆盖正式 `web/dist/`，未运行完整构建，避免与其他 agent 修改源码时竞争。最终类型/前端/Go/race、Linux 产物、部署和实际清单验收由主 agent 在源码冻结后统一执行。
