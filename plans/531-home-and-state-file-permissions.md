# Plan 531: 新建与打开时都收紧 FOREBRAIN_HOME 和 SQLite 状态文件权限

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch
> pkg/home/data.go pkg/home/data_test.go pkg/state/db.go pkg/state/db_test.go
> pkg/process/llm_models.go` 成功后，跑 `git diff --stat
> 1cec849d1a090429140ddbbfad421dbda2182030 -- <这五个文件>` 与
> `git status --porcelain -- <这五个文件>`。再逐条确认内容锚；
> **行号漂移不算，内容不一致才算 STOP**：
>
> ```bash
> grep -c 'if err := os.MkdirAll(root, 0o755); err != nil {' pkg/home/data.go                         # 实测 1
> grep -c 'if err := os.MkdirAll(filepath.Join(root, rel), 0o755); err != nil {' pkg/home/data.go    # 实测 1
> grep -c 'func Open(ctx context.Context, absSQLitePath string, opts \*OpenOptions)' pkg/state/db.go  # 实测 1
> grep -c 'dsn := sqliteDataSourceForStateFile(abs)' pkg/state/db.go                                   # 实测 1
> grep -c 'return filepath.Join(home, "state", "forebrain.state.sqlite")' pkg/state/db.go             # 实测 1
> grep -c 'os.MkdirAll(filepath.Join(rt.Home, "state"), 0o755)' pkg/process/llm_models.go             # 实测 1
> grep -c 'func TestEnsure_CreatesDirectories' pkg/home/data_test.go                                   # 实测 1
> grep -c 'func TestOpenFromConfigDefaultsToTheStateFile' pkg/state/db_test.go                         # 实测 1
> grep -c 'github.com/mattn/go-sqlite3 v1.14.52' go.mod                                                # 实测 1（只读版本锚，禁止改 go.mod）
> ```

## Status

- **Priority**: P2
- **Effort**: M
- **Risk**: MED——修改的是启动与数据库打开边界，必须同时证明旧数据、并发打开、
  sidecar 和只读语义不受影响。
- **Depends on**: none
- **Category**: security
- **Planned at**: commit `1cec849d`（dev），2026-12-18

## Why this matters

FOREBRAIN_HOME 含配置、模型凭据、渠道配置、transcript 与状态库。Unix 上 0755 目录和
0644 SQLite 文件使同机其它用户能够遍历或读取这些数据；只把新建模式改小又救不了既有
安装。本计划让新装从出生即为 0700/0600，并让正常可写打开原地迁移旧权限，不改数据库
内容或 schema。

## Current state

### home 与布局目录只按 0755 创建，从不迁移既有模式

`pkg/home/data.go:43-58` 原文：

```go
func Ensure(root string) error {
	if root == "" {
		return errors.New("empty root")
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	for _, rel := range layoutDirs {
		if err := os.MkdirAll(filepath.Join(root, rel), 0o755); err != nil {
			return err
		}
	}
	if err := seedWorkspace(root); err != nil {
		return err
	}
	return nil
}
```

`os.MkdirAll` 的模式只影响新建目录；对已存在目录不会把 0755 改为 0700。因此需要显式
`Chmod`，而不是只改字面量。

### 可写 SQLite 打开让驱动自行创建主库，读-only 是另一条契约

`pkg/state/db.go:29-62` 的 `Open` 先形成 `mode=rwc` DSN，再 `sql.Open`、
`PingContext`、迁移 schema；没有任何权限准备或 `Chmod`：

```go
	readOnly := opts != nil && opts.ReadOnly
	dsn := sqliteDataSourceForStateFile(abs)
	if readOnly {
		dsn = sqliteDataSourceForStateFileReadOnly(abs)
	}
	db, err := sql.Open(sqliteDriverName(), dsn)
	if err != nil {
		return nil, err
	}
	dbx.Register(db, dbx.SQLite)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
```

`pkg/state/db.go:227-229` 确认默认文件名：

```go
func StateDBPath(home string) string {
	return filepath.Join(home, "state", "forebrain.state.sqlite")
}
```

`pkg/state/db.go:37-40` 与 `pkg/process/config_db.go:717` 显示 `ReadOnly` 被实际用于
只读配置组合；`OpenReadOnly` 还被迁移读取外部快照。只读路径不得为了权限迁移而创建或修改
用户文件，本计划的迁移入口仅限正常可写 `Open`。

本机只读 `stat` 实测（未读取任何文件内容）为：

```text
drwxr-xr-x 755 .../.forebrain
drwxr-xr-x 755 .../.forebrain/state
-rw-r--r-- 644 .../.forebrain/state/forebrain.state.sqlite
-rw-r--r-- 644 .../.forebrain/state/forebrain.state.sqlite-wal
-rw-r--r-- 644 .../.forebrain/state/forebrain.state.sqlite-shm
```

这同时修正了「只需处理主库」的不足：WAL/SHM 也可能含密钥或 transcript，必须一起覆盖。

### SQLite 的既有机制可以复用，不需要平台专用 VFS

go.mod 当前使用 `github.com/mattn/go-sqlite3 v1.14.52`。其本地模块源码
`.../go-sqlite3@v1.14.52/sqlite3-binding.c:46635-46649` 说明：WAL 与普通 journal 创建时
会读取对应主库模式，并尽可能使用相同权限；`:46699-46700` 对 delete-on-close 文件使用
0600。因此根因修复是**在 SQLite 第一次打开前把主库准备为 0600，并迁移已存在的
sidecar**，不是新增定时 chmod、后台任务或平台分支。测试仍须实际证明新建与再次写入后的
WAL/SHM 都是 0600。

### 另一个生产创建入口必须复用同一个 home 布局入口

`pkg/process/llm_models.go:37-60` 的注释说明 `openStateForWrite` 可能先于任何 home 布局
运行，但 `:52` 仍自行执行：

```go
if err := os.MkdirAll(filepath.Join(rt.Home, "state"), 0o755); err != nil {
	return nil, err
}
```

其中的 0755 是本计划要消除的 sibling path。
该文件已经导入 `homepkg`，所以直接复用 `homepkg.Ensure(rt.Home)`，不要复制第二套目录
chmod 逻辑，也不新增 package import。

### 共享部署承诺是同身份共享，不是向其它 OS 用户公开

`docs/deploy/linux-host.md:206-212` 承诺多副本使用 MySQL/PostgreSQL + 所有实例共享一个
FOREBRAIN_HOME；`:14` 建议专用 `forebrain` 用户。`deploy/k8s/manifests/deployment.yaml:52-58`
固定 Pod `runAsUser: 10001`、`runAsGroup: 10001`、`fsGroup: 10001`，gateway 容器在
`:168-172` 也使用同一 UID。`Dockerfile:195-208` 同样固定非 root 身份。故 owner-only
0700/0600 不阻断文档中的副本共享；它们本来就必须能由同一运行身份读写。不要把 home 改成
组/其它用户可读来“兼容”多副本。

### Windows 与明确排除项

Go `os.Chmod` 文档明确：Unix 使用权限位；Windows 只使用 0o200 控制 read-only 属性，其它
位目前不参与 ACL。生产代码在三个平台执行**同一套** MkdirAll/OpenFile/Chmod 调用，不新增
`runtime.GOOS`、`_windows.go` 或 ACL 依赖。0700/0600 在 Windows 会保持文件可写，但**不得
宣称它们提供 Windows 用户隔离**；Windows ACL 加固是另一个需要原生安全描述符设计的后续。
测试在 Windows 仍执行新建、重开、内容保留、WAL/SHM 存在性、缺失只读路径与错误路径；
只能跳过 POSIX mode 数值断言，不得跳过存在性、功能或数据保留断言，更不得跳过整个测试。

渠道 secret 明文入库明确不在本计划 scope：`pkg/config/channels.go:93-96` 的读取注释说明
渠道 secret 可在表中是 plaintext；`pkg/process/dotenv_migrate.go:183-188` 的
`migrateChannelSecrets` 会把可解析引用替换为明文。加密涉及密钥管理、轮换、多数据库方言与
迁移/回滚，必须另立后续计划；本计划只修本地文件/目录权限，不设计加密方案，也不写任何
秘密值。

## Approach

1. `home.Ensure` 对 root 与 `layoutDirs` 新建时使用 0700，并对这些**已知目录本身**显式
   `Chmod(0700)`，每次调用都迁移既有安装；错误直接返回。不要递归遍历 home，不增加随
   transcript/日志体积增长的启动 I/O。
2. 新增包内 helper `prepareSQLiteStateFiles(abs string) error`，并在 `state.Open` 的可写
   SQLite 分支、任何 `sql.Open`/`PingContext` 之前调用：
   - 用 `os.OpenFile(abs, os.O_CREATE|os.O_RDWR, 0o600)` 预创建主库，绝不 trunc；
   - 对打开的主库文件调用 `f.Chmod(0600)`，检查并关闭句柄；
   - 对已经存在的 `-wal`、`-shm`、`-journal` 调 `os.Chmod(0600)`；仅 `os.IsNotExist`
     表示无需迁移，其它错误返回。
   这样新建主库不会先以驱动默认 0644 暴露，旧主库和 sidecar 也在 SQLite 读取前收紧。
3. `ReadOnly` 完全绕过上述准备，维持 `mode=ro` 的零创建/零修改契约。MySQL/PostgreSQL
   分支不经过此函数，不改网络数据库认证或权限。
4. `openStateForWrite` 用 `homepkg.Ensure(rt.Home)` 替换自己的 0755 `MkdirAll`，复用现有
   幂等布局与不覆盖用户内容的语义。

没有新 schema、迁移编号、定时器、后台 goroutine、递归 chmod 或生产平台分支。

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/home/data.go` | `Ensure` 新建 0700，并原地迁移 root 与 `layoutDirs` 的既有权限 |
| `pkg/home/data_test.go` | 新建与既有目录权限、重复 Ensure、用户内容不变测试 |
| `pkg/state/db.go` | 可写 SQLite 打开前的主库 0600 预创建/迁移与既有 sidecar 权限迁移 |
| `pkg/state/db_test.go` | 新建、旧安装、WAL/SHM、数据保留、只读不修改的回归测试 |
| `pkg/process/llm_models.go` | `openStateForWrite` 复用 `homepkg.Ensure`，删除 0755 sibling path |

**不改**：go.mod、SQLite 驱动、schema、部署清单、渠道 secret 存储格式、配置加解密。
不递归修改 workspace、logs、backups 内每个文件；0700 的父目录是它们的 Unix 访问边界。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins        # 必须空
CGO_ENABLED=1 go vet -tags fts5 ./...       # 必须静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 \
  ./pkg/home ./pkg/state ./pkg/process -count=1

# 改动前已由 Step 1 保存 /tmp/arch-531-before.txt；判据是无新增 FAIL，不要求既存 4 个变绿。
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 \
  | grep -E '^\s*--- FAIL' | sort > /tmp/arch-531-after.txt
diff -u /tmp/arch-531-before.txt /tmp/arch-531-after.txt   # 必须无输出
```

`pkg/process` 已经导入 `pkg/home`，本计划不新增 package import，不重跑
`scripts/package-graph.sh`。

## Steps

### Step 1 — 保存架构基线，并用新测试复现权限问题

先保存预存 FAIL 名单（已知有 4 个，实际以输出为准）：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 \
  | grep -E '^\s*--- FAIL' | sort > /tmp/arch-531-before.txt
```

在 `pkg/home/data_test.go` 增加 `TestEnsureCreatesAndMigratesPrivateDirectories`：
- 在 `t.TempDir()` 下使用尚不存在的 `home` 子目录；调用 Ensure 后逐一检查 root 与
  `layoutDirs`。
- 另建旧布局，显式 chmod 0755，放入含固定非秘密哨兵文本的既有文件；调用两次 Ensure，
  检查目录收紧且文件内容逐字不变。
- POSIX 上精确断言 0700；Windows 仍执行全部操作与内容断言，但不把 mode bits 当 ACL。

在 `pkg/state/db_test.go` 增加：
- `TestOpenCreatesPrivateSQLiteFiles`：可写 Open + `SessionStore.Ensure` 产生实际写入，
  在写句柄仍打开时先用 `os.Stat` 强制要求主库、`-wal`、`-shm` **三者都存在**，再逐一断言
  0600；不存在就是 FAIL，不能用「实际存在的 sidecar」跳过。关闭、重开、再次写入后重复
  同样的存在性 + 0600 断言。Windows 也只免 POSIX 数值，不免存在性和写入成功断言。
- `TestOpenMigratesExistingSQLiteFileModes`：先创建合法数据库并写入一行会话，保持第一个
  句柄打开以保留真实 WAL/SHM；先要求 WAL/SHM 存在，再把主库/WAL/SHM 显式 chmod 0644，
  以第二个可写 `Open` 打开同一文件，检查三者 0600，并查询原有 `fb_sessions` 行仍在。
- `TestReadOnlyOpenDoesNotChangeSQLiteFileMode` 分两个子测试：
  1. **missing**：对尚不存在的 SQLite 路径以 `OpenOptions{ReadOnly: true}` 打开，必须返回
     错误；随后 `os.Stat` 必须仍为 `IsNotExist`，证明只读路径没有创建文件。
  2. **live sidecars**：正常创建并写入数据库，保持第一个写句柄打开；先强制要求 WAL/SHM
     存在，POSIX 上把主库/WAL/SHM 设为 0644 并记录三者模式。只读打开必须成功，关闭只读
     句柄前后都检查三者仍存在且权限逐项不变；随后第二个正常可写 Open 才把三者迁为 0600，
     且原会话行仍可查询。Windows 仍执行 missing 错误/不创建、sidecar 存在、只读成功、
     数据保留，只跳过 mode 数值比较。

**Verify（修复前必须复现）**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/home ./pkg/state \
  -run 'TestEnsureCreatesAndMigratesPrivateDirectories|TestOpenCreatesPrivateSQLiteFiles|TestOpenMigratesExistingSQLiteFileModes|TestReadOnlyOpenDoesNotChangeSQLiteFileMode' -count=1
```

POSIX/默认 umask 下，新建断言应红；旧主库 0644 的迁移测试无论 umask 如何都必须红。
Windows 不因缺少 POSIX mode bits 而伪造红→绿结论，只记录功能结果。若旧库迁移测试在
Linux/macOS 上 PASS，STOP。

### Step 2 — 让 home.Ensure 同时负责新建与既有目录迁移

在 `pkg/home/data.go` 把新建模式改为 0700；每次 Ensure 对 root 和每个 `layoutDirs` 条目
执行 `os.Chmod(path, 0o700)` 并返回错误。保持 `seedWorkspace` 的原调用位置与语义，不递归
遍历，不吞掉 chmod 失败。

**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/home \
  -run 'TestEnsureCreatesAndMigratesPrivateDirectories|TestEnsure_' -count=1
gofmt -l pkg/home/data.go pkg/home/data_test.go    # 必须空
```

期望新测试转绿，既有 Ensure 测试全部通过。

### Step 3 — 在可写 SQLite Open 前准备主库并迁移 sidecar

在 `pkg/state/db.go` 实现 `prepareSQLiteStateFiles(abs string) error`，按 Approach 的顺序执行
OpenFile、主库 `f.Chmod`/Close、既有 `-wal`/`-shm`/`-journal` chmod。只从 `Open` 的
`!readOnly` 分支调用，且必须在 `sql.Open` 前。不要用 `os.WriteFile` 写数据库主文件（会截断
旧库），不要在只读分支调用，不要新增 post-write 定时修复。

同一步在 `pkg/state/db_test.go` 增加 helper 级
`TestPrepareSQLiteStateFilesMigratesExistingJournal`：
- 用普通固定哨兵字节分别创建主库与 `<db>-journal`，POSIX 上显式设为 0644；调用 helper 后
  要求二者仍存在、内容逐字不变且模式均为 0600。
- 同时让 `-wal`/`-shm` 缺失，验证 helper 将这两个 missing 当作正常情况返回 nil。
- 不把这个伪造的空 journal 交给 SQLite 打开；这里只测文件权限 helper，避免把无效 journal
  误当成数据库行为。Windows 仍检查调用成功、文件存在与内容不变，只跳过 0600 数值断言。

**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state \
  -run 'TestOpenCreatesPrivateSQLiteFiles|TestOpenMigratesExistingSQLiteFileModes|TestReadOnlyOpenDoesNotChangeSQLiteFileMode|TestPrepareSQLiteStateFilesMigratesExistingJournal|TestOpenFromConfigDefaultsToTheStateFile' -count=1
gofmt -l pkg/state/db.go pkg/state/db_test.go    # 必须空
```

期望全部 PASS；WAL/SHM 的存在性断言先于 0600，journal helper 非空转，第二个连接打开后
数据仍在，只读打开保持存活 sidecar 的原模式且 missing 路径仍不存在。

### Step 4 — 收敛 process 的 sibling 创建路径

在 `pkg/process/llm_models.go` 把 0755 的 `os.MkdirAll(filepath.Join(rt.Home, "state"), ...)`
替换为 `homepkg.Ensure(rt.Home)`，保留其前的 `ensureStartupConfigFile` 与其后的 database URL
读取、OpenStateFromHome。该文件已有 `homepkg` import；`os`/`filepath` 仍被本文件其它代码
使用，不要凭局部观感删除 import。

**Verify**：

```bash
grep -n 'MkdirAll(filepath.Join(rt.Home, "state")' pkg/process/llm_models.go   # 必须空
grep -c 'homepkg.Ensure(rt.Home)' pkg/process/llm_models.go                    # 期望 1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1
```

### Step 5 — 全套验证与范围核对

运行 `## Verification` 全部命令，并检查 diff 只含 Files to change 中的五个文件与允许的
计划索引更新。`pkg/architecture` 判据为 before/after FAIL 名单相同，不是强行全绿。

**Verify**：gofmt 空、vet 静默、三个涉及包 PASS、架构无新增 FAIL。

### Step 6 — 更新索引

若 reviewer 维护索引则跳过；否则把本计划行更新为 DONE，并记录 POSIX 权限测试、只读测试
和实际执行的包测试。Windows 若未在真实 Windows 运行，只能写「同一代码路径通过现有 CI/
本地功能测试」，不能写「已验证 ACL 隔离」。

**Verify**：计划状态与实际验证记录一致，没有声称运行过未运行的命令。

## Test plan

| 测试 | 文件 | 钉住什么 | 红→绿 |
|---|---|---|---|
| `TestEnsureCreatesAndMigratesPrivateDirectories` | `pkg/home/data_test.go` | 新目录 0700；旧 0755 目录在 Ensure 时迁移；幂等且内容不变 | POSIX 是 |
| `TestOpenCreatesPrivateSQLiteFiles` | `pkg/state/db_test.go` | 首次与重开后的实际写入都先强制 WAL/SHM 存在，再查主库/WAL/SHM 0600；不存在即 FAIL | 默认 umask 下是，且不得空转 |
| `TestOpenMigratesExistingSQLiteFileModes` | `pkg/state/db_test.go` | 旧主库与确认存在的真实 sidecar 在可写打开时收紧，数据保留 | 是，且不依赖 umask |
| `TestPrepareSQLiteStateFilesMigratesExistingJournal` | `pkg/state/db_test.go` | 既有 journal 确实存在且内容不变、权限收紧；缺失 WAL/SHM 正常 | 否，helper 级边界护栏 |
| `TestReadOnlyOpenDoesNotChangeSQLiteFileMode` | `pkg/state/db_test.go` | missing 返回错误且不创建；存活主库/WAL/SHM 在只读前后权限不变；可写打开才迁移 | 否，缺失/存活 sidecar 两类边界护栏 |
| `TestOpenFromConfigDefaultsToTheStateFile`（既有） | `pkg/state/db_test.go` | 默认路径和 schema 不变 | 必须继续 PASS |
| 既有 home/process/state 全套 | 三包 | 布局、模型写入、迁移、多 dialect 行为不回归 | 必须 PASS |

## Done criteria

- [ ] 新装 root/layout 为 0700；旧 0755 在下一次 `home.Ensure` 后变为 0700。
- [ ] 可写 SQLite Open 在驱动打开前预创建/迁移主库为 0600，并迁移既有 WAL/SHM/journal；
  `TestPrepareSQLiteStateFilesMigratesExistingJournal` 实际创建 journal、验证内容与权限，
  不是仅检查 missing 分支。
- [ ] 新建及重开后的实际写入都先强制主库/WAL/SHM 存在，再断言三者 0600；不存在即 FAIL，
  旧数据查询不变。
- [ ] ReadOnly 对 missing 路径返回错误且文件仍不存在；在 WAL/SHM 确认存活时，只读打开前后
  主库/WAL/SHM 权限逐项不变。正常可写 Open 才迁移；MySQL/PostgreSQL 路径未改。
- [ ] Windows 只跳过 POSIX mode 数值断言；上述存在性、missing 错误/不创建、打开成功与
  数据保留断言仍全部执行。
- [ ] `openStateForWrite` 复用 `homepkg.Ensure`，不再有 0755 的 home/state sibling path。
- [ ] 无递归遍历、无定时器、无生产平台分支、无秘密值、无渠道加密设计混入。
- [ ] Verification 全部满足；`pkg/architecture` 无新增 FAIL；没有改 go.mod。

## STOP conditions

1. 任一 drift 内容锚不匹配，或 `openStateForWrite` 已不再经过可写 SQLite `Open`；先报告
   新调用链，不要另选写入点。
2. Step 1 的旧库 0644 迁移测试在 Linux/macOS 上不红，说明实际打开链已改变。
3. 主库预创建为 0600 后，新建或重开写入的 WAL/SHM 不存在或仍非 0600；这推翻当前驱动/
   夹具前提，STOP 并报告。不得删除存在性断言、改为「存在才检查」、或用定时器/事后兜底
   掩盖。
4. 为通过测试需要修改只读打开、schema、数据库内容、go.mod、SQLite 驱动或新增平台专用
   生产实现。
5. 发现文档支持的副本实际上以不同 UID 访问同一 home，或某个已支持共享文件系统不允许
   同身份 chmod；STOP，先解决部署契约，不要静默忽略 chmod 错误。
6. 权限迁移导致数据损失、旧行不可读、第二个连接无法打开，或出现新增架构 FAIL。
7. Windows 工作被扩大成 ACL 实现；本计划只明确其 chmod 语义，不冒充完成 Windows 隔离。

## Maintenance

- 新增加载到 home 的顶层布局目录时，应加入 `layoutDirs`，从而继承新建与迁移权限；不要
  在调用方另写 0755 MkdirAll。
- 新增 SQLite sidecar 或备份机制时，审查它是否继承主库 0600；父目录 0700 是递归内容的
  Unix 边界，但不能替代直接暴露到别处的文件权限。
- 保持只读打开零写入；需要权限修复的运维/启动路径必须走正常可写 Open。
- 评审重点检查文件句柄在 Chmod 失败、Close 失败、Ping/迁移失败时都关闭，且 OpenFile 没有
  `O_TRUNC`。
- Windows ACL 隔离与渠道/模型 secret 的加密、轮换和既有明文迁移均是独立后续；不要在
  review 中把这两个大主题塞回本计划。

## Implementation Status

**VERDICT: APPROVE**（advisor 只派发与复核，2026-12-19）。**已 rebase 后 ff-only 合入 dev `480d91a9`，worktree 与同名分支已删除，未 push**。

- **Worktree/分支**: `.worktrees/exec-531-home-state-permissions`，分支 `exec-531-home-state-permissions`，基线 `4d7e1813`；已删除。
- **Commit**: `480d91a9` fix(home): keep the home and state files owner-only（5 文件，+401/−7）。
- **评审亲跑**: gofmt 空、vet 静默、`pkg/home`/`pkg/state`/`pkg/process` 全部 ok（process 59.7s）。实现：`home.Ensure` 新建/迁移 root 与 layoutDirs 为 0700；可写 SQLite 打开前预创建/迁移主库与 -wal/-shm/-journal 为 0600，只读打开不创建不修改；`pkg/process` 复用 `home.Ensure`。偏差：`pkg/process/llm_models.go` 中因替换 MkdirAll 而不再使用的 `path/filepath` import 已删除。Windows 仅跳过 POSIX mode 数值断言。
