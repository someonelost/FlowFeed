# 迁移版本、校验和与失败恢复

日期：2026-12-02。本模块在现有标准库和 MySQL 驱动内独立实现，没有下载依赖、修改既有 SQL 文件或执行 Git 提交。应用 API/Worker 启动仍不自动修改表结构，迁移由显式 `migrate` 命令执行。

## 本轮改变

- 保持 `platform.Migrate(ctx, db)` 兼容，增加 `MigrateWithOptions` 与 `migrate -resume <version>`。
- 迁移命令取得一条专用 SQL 连接，用当前数据库名的摘要构造 MySQL `GET_LOCK` 名称。锁、DDL、账本和释放锁始终使用同一连接；正常池大小为 1 也可完成，不会占住连接后通过连接池自我等待。
- `schema_migrations` 保存数字版本、文件名、SHA-256、语句总数、已确认语句数、dirty 状态、开始/完成时间与最近错误。
- 执行每个新版本前先持久保存 dirty 标记；每条 SQL 成功后更新确认进度，全部确认后才标记 applied。
- 已记录文件改名、内容改动、缺失、在已记录版本之前插入新版本，都会在执行任何待运行 SQL 前被拒绝。版本可以有原本的空缺，例如 003 后接 005。
- 校验和将 UTF-8 BOM 和 CRLF/LF 检出差异规范化，其余源文件变化（包括注释）会改变校验和，避免 Windows 与 Linux 使用同一源文件却产生不同记录。
- 获取锁的响应不确定或释放锁失败时，丢弃物理连接，避免把可能持有命名锁的连接还给池。获取锁受调用 context 控制，默认服务端等待上限为 30 秒。

这仍是同一 MySQL 实例内、按数据库隔离的协作式迁移锁；未实现跨多主或跨实例的全局迁移协调。

## 首次采用已有数据库

当前旧库已经可能存在 001/002/003/005/006/007 创建的表，却没有历史版本账本。第一次运行新命令会：

1. 加锁并创建版本账本。
2. 按数字版本执行现有 `CREATE TABLE IF NOT EXISTS` 和两条 singleton `INSERT IGNORE`，补建缺失对象，不删除已有业务数据。
3. 为本次真正执行且全部确认的文件记录源文件身份与完成状态。

这证明这些文件在本次运行被执行成功，**不能倒推出旧库过去使用过哪个 checksum，也不能证明已有同名表的所有列与约束都与源码一致**。已有表被人工修改、应用后又被删除等 live schema drift，需要独立核验；账本不是完整结构比对器。备份恢复应同时恢复业务数据和迁移账本。

## 日常运行

使用当前构建出的 `migrate` 二进制，或在本项目依赖缓存已准备好时运行：

```powershell
go run ./cmd/migrate
```

连接仍由既有 `MYSQL_DSN`/`.env` 配置提供。成功后重复执行只校验历史并应用更高的新版本，不再次执行已经应用的 DML。命令不提供忽略 checksum 或自动清 dirty 的开关。

后续结构变化新增更高编号文件；不要改写已经记录的文件。文件名使用正整数版本加下划线，例如 `008_example.sql`，不同拼写不能重复使用相同数字版本。当前 SQL 格式继续限定为独立语句，不包含存储过程或字符串字面量中的分号；没有引入不完整的通用 SQL 解析框架。

## dirty 的处理

MySQL DDL 不作为一个可整体回滚的迁移事务。语句执行成功但进度写入失败、连接中断或进程退出时，当前语句的效果可能不确定；新命令会保留 dirty 并停止后续版本。

先在已授权的运维连接中查看：

```sql
SELECT version, file_name, checksum_sha256, statement_count,
       completed_statements, dirty, started_at, applied_at, last_error
FROM schema_migrations ORDER BY version;
```

`completed_statements` 是已确认完成的条数；下一条的序号是它加一。检查对应源文件、实际表结构及错误，修正外部原因后再决定恢复。例如 CREATE 因缺少被引用父表失败，需要先核对并处理引用关系。

显式恢复示例：

```powershell
go run ./cmd/migrate -resume 6
```

恢复仍要求源文件名、checksum、语句总数完全匹配，只接受指定的最高 dirty 版本。可以自动重放的当前语句仅限：

- 当前项目使用的 `CREATE TABLE IF NOT EXISTS ... ENGINE=InnoDB` 格式。
- 已知主键为 singleton 的两条热度版本/媒体预算初始化语句；不是把任意 `INSERT IGNORE` 当成幂等。
- 如果全部语句已经确认，只完成账本收尾。

普通 `ALTER`、普通 DML 或其他不确定语句会拒绝自动重放，保留错误与进度，要求人工制定针对实际状态的修复方案。不要直接把 dirty 改为 false，也不要修改 checksum 来跳过检查。本轮没有提供通用 `force`/`repair`，避免在无法确认 DDL 实际结果时给出虚假的自动恢复保证。

## 已执行验证

本机只使用主 agent 新建并独占分配的 `flowfeed_migration_opt_20261202_test`，通过 `FLOWFEED_MIGRATION_TEST_DSN` 指定；没有设置共享 `FLOWFEED_TEST_DSN`，没有修改业务库 `flowfeed`。测试拒绝非 migration/test 名称与共享 `flowfeed_test`。

```powershell
go test ./internal/platform -run 'TestMigration' -count=1 -v
go vet ./internal/platform ./cmd/migrate
```

结果：7 项真实 MySQL 集成用例、5 项新增单元回归及既有注释分号回归通过；没有在此次命令中宣称完成全工程 race。真实用例包括：

1. 旧 bootstrap 先创建表并写入用户，再采用账本；用户保留且重复命令不重复执行。
2. 全新库执行项目嵌入迁移，账本及 singleton 初始化完整。
3. 非幂等 DML 只执行一次；修改/缺失历史及补插旧版本被拒绝。
4. 真正失败的 FK DDL留下 dirty/错误；修正外部依赖后显式安全恢复。
5. 已执行一条 DML 后第二条失败，保存精确确认进度，并拒绝猜测重放。
6. 单连接池可执行迁移；随后 8 个独立、预先建立连接的池并发迁移，只有一次业务效果。
7. 被其他连接占锁时取消等待，再释放锁并重试，连接池与锁均可继续使用。

原始本机输出暂存 `bin/migrations-opt-native.log`（本地忽略文件），由主 agent 在最终统一验收时归档。当前没有对线上库运行新迁移命令；上线采用与完整系统验证由主 agent 统一执行。
