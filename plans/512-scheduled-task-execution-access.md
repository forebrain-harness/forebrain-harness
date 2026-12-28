# Plan 512: Every scheduled task its own execution access — on by default, it runs with full access and asks nothing; off, it asks before it leaves the project

- **Generated and delivered by**: qoqo/Qwen4-Max@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

> **REJECTED（2026-12-27，owner 硬性要求评审，本技能范围）**：本计划加 `fb_cron_jobs.unattended` 列（schema 迁移）＋`OpenFire` 写会话 preset＋web 开关，是引擎＋schema＋web 改动。owner 本轮硬性要求「完全基于技能、禁止新增内置工具」且不允许引擎/schema 改动；纯技能做不到按任务预设 fire 会话的出生 preset（fire 会话在触发时才创建）。**owner「每个任务一个执行授权开关，新建默认开=full_access/YOLO，关=workspace_write，老行不回填，文案学 WorkBuddy」的裁决仍然有效**，记为 deferred 产品特性（需引擎改动），不由本技能交付。另：本计划的 v38→v39 迁移编号已废——`stateSchemaVersion` 在 plan 521E 重置为 facts-only 基线 0，现为 3（`pkg/state/schema_migrations.go:34`），若将来实施须按新编号重写迁移。不实施。

> **Executor instructions**: Follow this plan step by step. Every edit to an
> existing file is given as one **Find** block (text that occurs exactly once)
> and one **Replace with** block — Go, SQL, TypeScript and Vue alike. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan in
> `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **This plan sits on top of 497–511** — directly on
> [510](510-scheduler-hosts.md)、[508](508-detached-turns-engine.md) and
> [505](505-task-tools.md), and through them on the rest. Every **Find** block
> below is the text as it stands *after they have landed*. Step 0 refuses to
> start otherwise.
>
> **Drift check (run first)**:
> `git diff --stat 319ce5dd..HEAD -- pkg/state/schema.sql pkg/state/schema_mysql.sql pkg/state/schema_postgres.sql pkg/state/schema_migrations.go pkg/state/schema_migrations_test.go pkg/state/cron.go pkg/state/cron_test.go pkg/state/session_store.go pkg/process/cron_service.go pkg/process/cron_fire.go pkg/process/cron_fire_test.go pkg/process/manage_tasks.go pkg/process/manage_tasks_test.go pkg/run/manage_kinds.go pkg/gateway/api_extra.go pkg/gateway/api_extra_test.go frontend/src/lib/api.ts frontend/src/views/CronView.vue frontend/src/views/CronView.test.ts frontend/src/locales/index.ts`
> The lines may list every one of them: 497–511 create or change most of
> these files. Anything else means an in-scope file changed since this plan was
> written — run the signature checks in Step 0 and read "Current state" against
> the live code before proceeding; on a mismatch treat it as a STOP condition.
> An edit whose **Find** block does not occur exactly once is the same signal.
>
> **Do not widen this plan**: no column in the web task list, no switch in the
> terminal, no change to what any prompt says, no change to the two presets
> themselves, no argument to `/tasks`. Those are each a feature of their own.

## Status

- **Priority**: P1 — owner 2026-12-13 裁定：“forebrain的定时任务/自动化的每个任务的权限采用加一个”执行授权“开关，新建时默认开：开 = full access/完全访问/YOLO审批预设（无人值守，直接执行）；关 = workspace write审批预设；文案学 WorkBuddy，两句大白话加一个推荐标记。”
- **Effort**: M
- **Risk**: MEDIUM — 本仓库第一次由程序、而不是由人替一场对话选定审批预设。范围靠三件事收紧：开关只对新任务默认开，升级前就有的任务保持关；批准卡上永远写明是哪一种；批处理项目的任务不碰。另有一次 schema 迁移（v39），动的表一行一个任务，很小
- **Depends on**: [510](510-scheduler-hosts.md)、[508](508-detached-turns-engine.md)、[505](505-task-tools.md)
- **Category**: feature (agent capability)
- **Planned at**: commit `319ce5dd`, 2026-12-13
- **Advisor dry run 2026-12-13**（全部在仓库之外：`319ce5dd` 导出到仓库之外的一份干净树上，497–511 的文档依次回放，再把本计划叠上去；Go 用 `go test -overlay`，web 用一份带依赖的副本跑 vitest 和 vue-tsc；主检出零写入）：**干跑过，在一份干净的树上**。`319ce5dd` 导出到仓库之外，497–511 的十一份文档依次回放出它们的文件，再把本计划叠上去：55 处 Find / Replace 是从**组装后的这份文档**里原样抽出来的（Go、SQL、TypeScript、Vue 都有），每一处都恰好命中一次；Go 的每一处替换文本写出来就通过 `gofmt`；本计划动到的 20 个文件与测试所用副本逐字节相同。`go vet` 六个包 exit 0。用 `go test -overlay` 把十二份计划的 Go 文件和三个 `.sql` schema 一起叠加（schema 是嵌进二进制的，不叠它，新建的库就没有这一列）：`./pkg/state`、`./pkg/turn`、`./pkg/process`、`./pkg/run`、`./pkg/gateway`、`./pkg/tool`、`./pkg/safety`、`./pkg/architecture`、`./pkg/appserver` 九个包**全量**通过；`./pkg/tui` 全量只挂 `TestEveryBuiltInToolHasAnApprovalTitle`——它在运行时读真实的 TS 措辞表，overlay 覆盖不到（挂的是 497 那份计划的四个工具，本计划不碰那两张表）。存储 2 条、开一场运行的 1 条、任务工具 5 条、网关 1 条逐条 PASS；`TestStateMigrationMatchesFreshSchema`（从 v0 迁上来的库和新建的库逐个对象相同）照旧通过。web 在一份带依赖的副本上跑：`CronView.test.ts` 10 条通过（改动前 9 条），整个 `frontend` 的单测 210 个文件 1822 条全部通过，`vue-tsc --noEmit` exit 0。反证做过六次，都在这一版上：把一场运行拿到的预设对调，`TestAFireRunsUnderItsJobsExecutionAccess` 变红；把新建的默认值反过来，`TestTaskApplyAddRegistersTheDirectoryAndStoresTheJob` 变红；删掉扫描时读这一列的那一行，`TestJobExecutionAccessSurvivesTheStore` 变红；把迁移的默认值改成 1（等于回填），`TestStateV38UpgradesToV39AddsUnattended` 变红；把卡片上的话对调，`TestTaskAddIsSettledBeforeItIsAskedAbout` 变红；删掉保存时发开关的那一行，web 的新测试变红；六处改回去都绿。干跑抓到并修掉了这些问题：两处结构体的对齐（带注释的字段插进去之后前后的块要各自重新对齐）；预设的名字是具名的字符串类型，传给要字符串的函数要显式转一次；两处锚点文本抄错。**没有跑的**：MySQL 和 PostgreSQL 的迁移分支，以及比较三种方言 schema 的那条测试——没有配测试库，只跑了 SQLite 的分支（那两个函数是照 v33→v34 的同款抄的，字句只换了表名、列名和版本号）；`./...` 全量；一次真实的定时触发；以及 Test plan 一节的六条。

## Why this matters

[510](510-scheduler-hosts.md) 之后，定时任务在终端、编辑器窗口和 web 网关里都会到点就跑。但它那场对话用的是配置的默认预设：每一步超出项目目录的操作都弹一个关卡，这一轮就停下来，等人打开那场对话来回答。一个定在早上六点、本来就该没人在场时跑完的任务，这等于跑不完。

本计划之后：

- **每个定时任务有一个“执行授权”开关**，存在任务自己身上，三个界面读写的是同一条记录。
- **新建的任务默认开**：到点自己跑，完全不问——完全访问，也就是 YOLO 那一套语义，只有显式写下的拒绝规则还能拦它。
- **关掉的任务**：在项目目录里干活，超出范围之前先停下来问；问的时候这一轮停下，人从 `/tasks`（终端）或任务页的运行记录（web）进那场对话来回答。
- 用户对代理说“每天早上九点跑一次 `make test`”，批准卡上多一行，写明这个任务将带着哪一种权限跑——默认的那一种也写。批准一个任务，就是批准给它这么多权限。
- web 的任务表单里是一个开关，旁边两句话说明开关各是什么意思，开着的那一句带“推荐”。

## 设计裁定（执行时不要重开）

| 裁定 | 理由 |
| --- | --- |
| **开关存在任务行上**：`fb_cron_jobs.unattended`，`state.CronJob.Unattended`，JSON 里是 `unattended` | 权限是任务的属性，跟着任务走。web 表单、网关的接口、代理用的任务工具读写同一个字段，不需要第二份状态 |
| **新建默认开；升级前就有的任务是关**（迁移不回填） | “新建时默认开”是 owner 的裁定。升级不悄悄给已有的任务完全访问：它们昨天遇到关卡就是停下来等人，升级后还是这样，要开就在任务页打开 |
| **开 = `full_access`，关 = `workspace_write`**，就是选择器里的那两个预设，不另造 | owner 的裁定。两个预设的语义（沙箱、问不问）都是现成的，一处定义 |
| **落实的方式是给这一场对话写它自己的预设记录**（`SaveSessionPermissionPreset`），在第一轮开始之前；不在运行时另写一套权限判断 | 那一行是终端、web、`/permissions` 共用的机制。一轮开始时 `injectSessionPermission` 读它；之后关卡、设置写入、补丁读的都是同一个答案。三个宿主都走 508 的 `OpenFire`，在那里写，一处就覆盖网关、编辑器窗口和终端 |
| **这一行记成来源 `task`**（新常量 `SessionPresetSourceTask`） | 看得出这场对话的预设是任务定的，不是人挑的。来源只进后端和日志，今天没有任何界面拿它当标签，本计划也不加 |
| **批处理项目的任务不写这一行** | 它的姿态是项目类型给的——批处理任务从不被问任何事——一行预设描述不了。给一场批处理对话写上 `workspace_write` 反而会把它关进项目目录的沙箱里 |
| **这场对话之后被人打开、接着聊，仍在同一个预设下** | 预设是对话的。要换，`/permissions` 和 web 的下拉就在那场对话里，和任何一场对话一样 |
| **没有沙箱的机器、`--yolo` 启动的进程照旧压过一切** | 机器没有沙箱时每一场对话都是完全访问，那一行不写也不读；`--yolo` 是环境给的。这两条都不是本计划引入的，本计划也不改 |
| **卡片上永远写明**，默认的也写 | 完全访问是一份授权。人在批准一个任务，卡片不写就等于没告诉人批的是什么 |
| **文案：两句大白话加一个推荐标记**，中文、英文、给模型看的描述三处同一个意思 | owner 的裁定。句式学 WorkBuddy 的任务表单——一句说开是什么、一句说关是什么、推荐的那一边带标记；字句是这里自己写的，第三方的原文不进本仓库（[495](495-forebrain-guide-skill.md) 的规矩） |
| **web 只在表单里加开关**，任务列表不加一列 | owner 要的是开关。列表上一眼看出每个任务是哪一种、以及从那一行直接改，是另一件有用的事，见 Maintenance notes |
| **不碰定时任务运行时的提示词** | 这一轮里模型该知道“没人在场”，那是提示词的事，和权限是两回事；见 Maintenance notes |

## Current state

### 一个任务的开关今天放在哪里（都没有这个字段）

- `state.CronJob`（`pkg/state/cron.go:25`）和表 `fb_cron_jobs`（`schema.sql:504`、`schema_mysql.sql:432`、`schema_postgres.sql:459`）：名称、计划、提示词、投递、是否启用、次数上限。
- 写入：`cronJobInsertSQL`（`:113`）、`cronJobUpdateConfigSQL`（`:127`）、`InsertJob`（`:278`）、`UpdateJobConfig`（`:307`）；读取：`cronJobSelect`（`:820`）和 `scanCronJobs`（`:845`），按 id、按项目、到期的查询都走它们。
- 引擎：`CronJobInput`（`pkg/process/cron_service.go:378`），指针字段是编辑可以不带的；`CreateJob`（`:404`）定默认值，`UpdateJob`（`:462`）只动带了的那几项。
- 代理的工具：`run.TaskSpec`（`pkg/run/manage_kinds.go:216`）和 `kindFields` 里任务那几行（`:321`）；`pkg/process/manage_tasks.go` 的 `taskEntry`（`:70`）、`taskAddInput`（`:81`）、`taskUpdated`（`:103`）、`taskEditInput`（`:127`）、`taskChanges`（`:141`）、`planAdd`（`:264`）。
- 网关：`cronJobRequest` 和它的 `input()`（`pkg/gateway/api_extra.go:6788`、`:6803`）；两个处理器直接把 `state.CronJob` 写成 JSON。
- web：`CronJobRecord`、`CronJobBody`（`frontend/src/lib/api.ts:1263`、`:1302`）；表单在 `frontend/src/views/CronView.vue`（提示词框在 `:138`，表单的状态在 `:272` 起，`openEditor` 在 `:296`，`save` 在 `:314`）；文案是扁平的键 `'cron.…'`（`frontend/src/locales/index.ts`，中文 `:98` 附近，英文 `:2821` 附近）；表格里暂停用的那个开关只发 `{ enabled }`。

### 一场对话的审批预设立今天怎么生效（都不改，只接上去）

- 表 `fb_session_permission_state` 每场对话一行：预设、来源、更新时间。`(SessionStore).SaveSessionPermissionPreset(ctx, sessionID, presetID, source)`（`pkg/state/session_store.go:4544`）写它，前提是这场对话存在且属于本代理。今天有两个写入者：选择器（`/permissions`、web 的下拉，来源 `picker`）和 `--yolo`（来源 `yolo`）。来源只是后端和日志里的记号。
- 一轮开始时 `Runner.injectSessionPermission`（`pkg/run/permissions.go:1067`）读这一行，把预设变成这场对话自己的审批模式和沙箱模式。三个界面都经过 `RunContent`，所以一样。
- 之后每一处判断读的都是同一个答案：`fullAccessEnabled(sessionID)`（`permissions.go:868`）；运行器 `actionHook` 里“完全访问就不问”的那一支（`pkg/run/runner.go:601`，只留显式的拒绝规则和“退出计划模式”）；497 的设置和管理工具的 `askForSettingsChange`（`pkg/run/settings_tools.go:353`，完全访问时不弹卡片）。
- 预设的名字：`appcfg.ApprovalPresetWorkspaceWrite`（`workspace_write`，默认）和 `appcfg.ApprovalPresetFullAccess`（`full_access`，YOLO 的语义）。它们是 `appcfg.ApprovalPresetID` 类型，传给要字符串的函数要显式转一次。
- 508 的 `CronService.OpenFire`（`pkg/process/cron_fire.go:34`）是三个宿主开一场定时任务对话的共同入口：`EnsureAt` 建会话（`:62`），绑项目，预热运行器；批处理项目再建一次执行。

### 迁移的写法（照 v33→v34 那一次）

- `const stateSchemaVersion = 38`（`pkg/state/schema_migrations.go:23`），注册表的最后一项是 38（`:130` 附近）。
- 加一列的迁移每个方言一个函数，先查列在不在，再 `ALTER TABLE … ADD COLUMN`；PostgreSQL 把 CHECK 单独加、带上名字，两个语句各有各的存在性检查（`migrateStateV33ToV34Postgres`，`:1806` 起，是本计划照抄的样板）。
- 现成的测试样板：`TestStateV33UpgradesToV34AddsSubagentAllowed`（`schema_migrations_test.go:4143`，删列、降版本号、迁移、读、再跑一遍迁移不报错）。
- `TestStateMigrationMatchesFreshSchema` 把一个从 v0 迁上来的库和新建的库逐个对象比较：v0 的路是用当前的 `schema.sql` 整表重建的，所以三个 schema 文件和迁移必须一起改。

### 本计划改动的位置（497–511 落地之后的行号）

| 位置 | 是什么 | 本计划做什么 |
| --- | --- | --- |
| `pkg/state/schema.sql:512`、`schema_mysql.sql:440`、`schema_postgres.sql:467` | 三个方言里任务表的定义 | `enabled` 之后多一列 `unattended`；PostgreSQL 的表级 CHECK 列表多一项 |
| `pkg/state/schema_migrations.go:23`、`:130` | 版本号和迁移注册表 | 38 → 39；注册 v39 |
| `pkg/state/schema_migrations.go:2139` 之前 | 迁移函数 | 多三个函数：v39 的 SQLite、MySQL、PostgreSQL |
| `pkg/state/cron.go:25`、`:113`、`:127`、`:278`、`:307`、`:820`、`:845` | 任务记录和它的读写 | 多一个字段，插入、更新、查询、扫描各带上它 |
| `pkg/state/session_store.go:4526` | 预设来源的常量 | 多一个 `SessionPresetSourceTask` |
| `pkg/process/cron_service.go:378`、`:404`、`:462` | 任务入参、新建、编辑 | `Unattended *bool`：新建留空是开，编辑留空是保持 |
| `pkg/process/cron_fire.go:62` | `OpenFire` 建会话之后 | 写这一场对话的预设记录 |
| `pkg/run/manage_kinds.go:216`、`:321` | 任务的工具入参和 describe | 多 `Unattended *bool` 和一行说明 |
| `pkg/process/manage_tasks.go` 七处 | 任务工具的入参、预览、卡片、结果 | 带上它；新建的卡片永远写一行；多一个 `taskAccessWords` |
| `pkg/gateway/api_extra.go:6788`、`:6803` | 网关的任务请求 | 多 `Unattended *bool` |
| `frontend/src/lib/api.ts:1263`、`:1302` | web 的任务类型 | 两个类型各多一个可选字段 |
| `frontend/src/views/CronView.vue:138`、`:272`、`:305`、`:323` | 任务表单 | 多一个开关和两句话；打开时读任务自己的；保存时发出去 |
| `frontend/src/locales/index.ts:98`、`:2821` | 文案 | 中英文各多四个键 |

### 本计划调用的函数（都不改）

| 函数 | 位置 | 用途 |
| --- | --- | --- |
| `(SessionStore).SaveSessionPermissionPreset`、`SessionPermissionPreset` | `pkg/state/session_store.go:4544`、`:4606` | 写和读一场对话的预设记录 |
| `(SessionStore).EnsureAt` | 508 在 `OpenFire` 里已经调了 | 预设记录要求对话存在，它先建好 |
| `Runner.injectSessionPermission`、`fullAccessEnabled`、`askForSettingsChange` | `pkg/run/permissions.go:1067`、`:868`；`settings_tools.go:353` | 一轮开始时读那一行，之后每一处判断读同一个答案 |
| `migrateStateSchema`、`requireSchemaVersion`、`writeDialectSchemaVersion`、`readDialectSchemaVersion` | `pkg/state` | 迁移测试用的脚手架 |
| `CronStore.GetJob`、`DueJobs`、`UpdateJobConfig` | `pkg/state/cron.go` | 迁移测试和存储测试读回这一列 |

## Commands you will need

全部在隔离 worktree 里跑，Go 的测试一律用一次性 home。先从主检出复制 `third_party/`；web 的测试要先在 `frontend/` 里装好依赖。

| 用途 | 命令 | 成功时 |
| --- | --- | --- |
| 存储的新测试 | Step 1 的那一条 | 2 条，全部 `--- PASS` |
| 引擎和工具的新测试 | Step 2、Step 3 的那两条 | Step 2 1 条、Step 3 5 条，全部 `--- PASS` |
| 网关的那一条 | Step 4 的那一条 | `--- PASS` |
| web 的那几条 | Step 5 的第一条 | `CronView.test.ts` 全部通过，比改动前多一条 |
| web 的类型 | Step 5 的第二条 | exit 0 |
| 九个包全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety ./pkg/state ./pkg/architecture ./pkg/appserver -count=1` | 全部 `ok` |
| 格式 | `gofmt -l pkg/state pkg/process pkg/run pkg/gateway` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/state pkg/process pkg/run pkg/gateway` | exit 0 |
| 全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1` | 全部 `ok` |
| 范围 | `git status --porcelain` | 只列 Scope 里的路径 |

## Scope

**In scope**（只允许改这些）：

- `pkg/state/schema.sql`、`pkg/state/schema_mysql.sql`、`pkg/state/schema_postgres.sql`
- `pkg/state/schema_migrations.go`、`pkg/state/schema_migrations_test.go`
- `pkg/state/cron.go`、`pkg/state/cron_test.go`、`pkg/state/session_store.go`（一个常量）
- `pkg/process/cron_service.go`、`pkg/process/cron_fire.go`、`pkg/process/cron_fire_test.go`
- `pkg/process/manage_tasks.go`、`pkg/process/manage_tasks_test.go`
- `pkg/run/manage_kinds.go`
- `pkg/gateway/api_extra.go`、`pkg/gateway/api_extra_test.go`
- `frontend/src/lib/api.ts`、`frontend/src/views/CronView.vue`、`frontend/src/views/CronView.test.ts`、`frontend/src/locales/index.ts`
- `plans/README.md`（状态行）

**Out of scope**（看着相关也不要动）：

- 两个预设本身的含义，`pkg/safety` 里预设怎么变成审批模式和沙箱模式。
- 定时任务运行时的提示词：告诉模型“没人在场”是另一件事。
- 心跳（一场已有对话里的周期任务）：它跑在那场对话自己的预设下，本来就该如此。
- web 任务列表加一列、从列表那一行直接改；终端里改这个开关（对代理说一句就行，505 的工具认这个字段）。
- VS Code 的 webview：它用的就是 web 的任务页，不用另改。
- `pkg/tui`：[510](510-scheduler-hosts.md) 的提示语、`/tasks`、停下和提问那一套，一个字不碰。

## Git workflow

- 在派发者的隔离 worktree 里工作，通常是 `.worktrees/512-scheduled-task-execution-access`，从**已经合入 497–511** 的提交创建。
- 第一次改动之前先记下 `BASE="$(git rev-parse HEAD)"`。
- 用 Conventional Commits 提交并带 `git commit -s`；不 push、不合并、不碰别的分支。
- 不要 `git stash`，也不要回滚：主检出里有其他 agent 未提交的工作。

## Steps

本计划没有新文件：每一处改动都是对现有文件的 **Find** / **Replace with**。先确认 **Find** 里的文本在文件里恰好出现一次，再整段替换。不要润色，不要“顺手修正”。Go 的每个 **Replace with** 都写成了 `gofmt` 的样子——照抄即过格式门禁，不要在替换之后再跑 `gofmt -w` 去改别的行。几处 **Replace with** 看起来只是把前面的几行又抄了一遍、空格却不一样：那是 `gofmt` 的对齐，字段表里插进一个带注释的字段之后，前后的块要各自重新对齐。照抄。

步骤的次序有讲究：先是存储（Step 1，谁都不依赖），然后是引擎（Step 2），再是读它的工具（Step 3）和网关（Step 4），最后是 web 的表单（Step 5）。前五步做完，每个包都能编译、测试都绿。

### Step 0: 漂移检查与改动前的基线

```bash
git diff --stat 319ce5dd..HEAD -- pkg/state/schema.sql pkg/state/schema_mysql.sql pkg/state/schema_postgres.sql pkg/state/schema_migrations.go pkg/state/schema_migrations_test.go pkg/state/cron.go pkg/state/cron_test.go pkg/state/session_store.go pkg/process/cron_service.go pkg/process/cron_fire.go pkg/process/cron_fire_test.go pkg/process/manage_tasks.go pkg/process/manage_tasks_test.go pkg/run/manage_kinds.go pkg/gateway/api_extra.go pkg/gateway/api_extra_test.go frontend/src/lib/api.ts frontend/src/views/CronView.vue frontend/src/views/CronView.test.ts frontend/src/locales/index.ts
wc -l pkg/state/schema.sql pkg/state/schema_mysql.sql pkg/state/schema_postgres.sql pkg/state/schema_migrations.go pkg/state/schema_migrations_test.go pkg/state/cron.go pkg/state/cron_test.go pkg/state/session_store.go pkg/process/cron_service.go pkg/process/cron_fire.go pkg/process/cron_fire_test.go pkg/process/manage_tasks.go pkg/process/manage_tasks_test.go pkg/run/manage_kinds.go pkg/gateway/api_extra.go pkg/gateway/api_extra_test.go frontend/src/lib/api.ts frontend/src/views/CronView.vue frontend/src/views/CronView.test.ts frontend/src/locales/index.ts
grep -c 'const stateSchemaVersion = 38' pkg/state/schema_migrations.go
grep -c 'Unattended' pkg/state/cron.go pkg/state/schema.sql pkg/process/cron_service.go pkg/process/cron_fire.go
grep -cF 'json:"unattended"' pkg/gateway/api_extra.go pkg/run/manage_kinds.go frontend/src/lib/api.ts
grep -c 'editorUnattended' frontend/src/views/CronView.vue
grep -cF 'cron.access' frontend/src/locales/index.ts
grep -c 'func (c \*CronService) OpenFire(' pkg/process/cron_fire.go
grep -c 'func taskWords(job state.CronJob) string {' pkg/process/manage_tasks.go
grep -c 'case "tasks":' pkg/turn/executor.go
grep -cF 'SessionPresetSourceObserved = "observed"' pkg/state/session_store.go
ls third_party/libtokenizers third_party/pdfium third_party/silk
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state ./pkg/process ./pkg/run ./pkg/gateway -count=1
```

**Verify**：

- 第一条：二十个文件都可以出现在里面——497–511 建了或改了其中大部分。多出来了，按“现状”一节逐行比对；对不上的按 STOP 处理。
- 第二条依次是 `832`、`742`、`753`、`4855`、`4593`、`917`、`493`、`4698`、`593`、`112`、`125`、`362`、`250`、`926`、`9642`、`11736`、`5425`、`413`、`255`、`5521`。
- 第三条返回 `1`。
- 第四条四行都是 `0`：这个字段还不存在。
- 第五条三行都是 `0`，第六、第七条各是 `0`：接口、工具、web 都还不认它。
- 第八到第十一每条都返回 `1`：508 的 `OpenFire`、505 的 `taskWords` 在本计划要接的位置上；510 的 `/tasks` 落地了（关掉的任务停在关卡上时，人从它进那场对话）；预设来源的常量表在。
- 第十二条列出三个目录。缺任何一个，从主检出复制 `third_party/` 进来。
- 最后一条四行 `ok`。

### Step 1: 存储

`pkg/state/schema.sql`，任务表里 `enabled` 的后面多一列：

`pkg/state/schema.sql`：

**Find**（恰好出现一次）：

```sql
  enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
  repeat_limit INTEGER NOT NULL DEFAULT 0,
```

**Replace with**：

```sql
  enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
  unattended INTEGER NOT NULL DEFAULT 0 CHECK (unattended IN (0, 1)),
  repeat_limit INTEGER NOT NULL DEFAULT 0,
```



`pkg/state/schema_mysql.sql`，同一列，MySQL 的类型：

`pkg/state/schema_mysql.sql`：

**Find**（恰好出现一次）：

```sql
  enabled BIGINT NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
  repeat_limit BIGINT NOT NULL DEFAULT 0,
```

**Replace with**：

```sql
  enabled BIGINT NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
  unattended BIGINT NOT NULL DEFAULT 0 CHECK (unattended IN (0, 1)),
  repeat_limit BIGINT NOT NULL DEFAULT 0,
```



`pkg/state/schema_postgres.sql`，两处。同一列——PostgreSQL 的 CHECK 写在表的末尾，不写在列上：

`pkg/state/schema_postgres.sql`：

**Find**（恰好出现一次）：

```sql
  enabled BIGINT NOT NULL DEFAULT 1,
  repeat_limit BIGINT NOT NULL DEFAULT 0,
```

**Replace with**：

```sql
  enabled BIGINT NOT NULL DEFAULT 1,
  unattended BIGINT NOT NULL DEFAULT 0,
  repeat_limit BIGINT NOT NULL DEFAULT 0,
```



表级 CHECK 的列表里多一项：

**Find**（恰好出现一次）：

```sql
  CHECK (enabled IN (0, 1)),
  CHECK (last_status IN ('', 'ok', 'failed', 'running', 'delivery_failed'))
```

**Replace with**：

```sql
  CHECK (enabled IN (0, 1)),
  CHECK (unattended IN (0, 1)),
  CHECK (last_status IN ('', 'ok', 'failed', 'running', 'delivery_failed'))
```



这三个文件是嵌进二进制的（`pkg/state/db.go` 的 `//go:embed schema.sql`），改了文件就生效，没有别的步骤。

`pkg/state/schema_migrations.go`，三处。版本号：

`pkg/state/schema_migrations.go`：

**Find**（恰好出现一次）：

```go
const stateSchemaVersion = 38
```

**Replace with**：

```go
const stateSchemaVersion = 39
```



迁移注册表的末尾：

**Find**（恰好出现一次）：

```go
	{
		version:       38,
		apply:         migrateStateV37ToV38,
		applyMySQL:    migrateStateV37ToV38MySQL,
		applyPostgres: migrateStateV37ToV38Postgres,
	},
}
```

**Replace with**：

```go
	{
		version:       38,
		apply:         migrateStateV37ToV38,
		applyMySQL:    migrateStateV37ToV38MySQL,
		applyPostgres: migrateStateV37ToV38Postgres,
	},
	{
		version:       39,
		apply:         migrateStateV38ToV39,
		applyMySQL:    migrateStateV38ToV39MySQL,
		applyPostgres: migrateStateV38ToV39Postgres,
	},
}
```



三个函数，放在 `migrateStateV37ToV38Postgres` 之后、`rewriteStoredConfigV28` 之前。写法照 v33→v34 那一次：先查列在不在，再 `ADD COLUMN`；PostgreSQL 的 CHECK 单独加、带上名字，两个语句各有各的存在性检查：

**Find**（恰好出现一次）：

```go
// rewriteStoredConfigV28 removes the paths from one stored section and writes
```

**Replace with**：

```go
// migrateStateV38ToV39 gives a scheduled job its execution access (owner
// 2026-12-13, plan 512): 1 = each fire runs with full access and asks nothing,
// 0 = it runs on the workspace-write preset and a gate waits for the person. A
// job added after this migration starts at 1 — the service's default — and
// every job that already exists keeps 0, which is what it had: a fire used to
// ask. Nothing is backfilled, because turning the access on for every job an
// upgrade finds would grant full access to work nobody chose it for. The
// table holds one row per job, so the statement touches nothing large.
//
// SQLite allows ADD COLUMN with a non-NULL default, so it is a single
// statement; a database whose table already carries the column (a fixture
// built from the current schema.sql with a lowered user_version) skips it
// instead of failing on a duplicate.
func migrateStateV38ToV39(ctx context.Context, conn *sql.Conn) error {
	var present int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_table_info('fb_cron_jobs') WHERE name='unattended'`).Scan(&present); err != nil {
		return err
	}
	if present > 0 {
		return nil
	}
	if _, err := conn.ExecContext(ctx,
		`ALTER TABLE fb_cron_jobs ADD COLUMN unattended INTEGER NOT NULL DEFAULT 0 CHECK (unattended IN (0, 1))`); err != nil {
		return fmt.Errorf("add fb_cron_jobs.unattended: %w", err)
	}
	return nil
}

// migrateStateV38ToV39MySQL is the same column in MySQL's types; the column is
// checked in information_schema, then added.
func migrateStateV38ToV39MySQL(ctx context.Context, conn *sql.Conn) error {
	var present int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'fb_cron_jobs' AND column_name = 'unattended'`).Scan(&present); err != nil {
		return err
	}
	if present > 0 {
		return nil
	}
	if _, err := conn.ExecContext(ctx,
		`ALTER TABLE fb_cron_jobs ADD COLUMN unattended BIGINT NOT NULL DEFAULT 0 CHECK (unattended IN (0, 1))`); err != nil {
		return fmt.Errorf("add fb_cron_jobs.unattended: %w", err)
	}
	return nil
}

// migrateStateV38ToV39Postgres is the same column in PostgreSQL's types. The
// constraint carries the name schema.sql's table-level CHECK gets, so an
// upgraded database and a fresh one hold the same objects. The two ALTERs are
// separate statements and each gets its own existence test, as in v34: a
// retry between them adds the check instead of skipping on the column.
func migrateStateV38ToV39Postgres(ctx context.Context, conn *sql.Conn) error {
	var present int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = CURRENT_SCHEMA() AND table_name = 'fb_cron_jobs' AND column_name = 'unattended'`).Scan(&present); err != nil {
		return err
	}
	if present == 0 {
		if _, err := conn.ExecContext(ctx,
			`ALTER TABLE fb_cron_jobs ADD COLUMN unattended BIGINT NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("add fb_cron_jobs.unattended: %w", err)
		}
	}
	var checked int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pg_constraint WHERE conname = 'fb_cron_jobs_unattended_check' AND conrelid = 'fb_cron_jobs'::regclass`).Scan(&checked); err != nil {
		return err
	}
	if checked > 0 {
		return nil
	}
	if _, err := conn.ExecContext(ctx,
		`ALTER TABLE fb_cron_jobs ADD CONSTRAINT fb_cron_jobs_unattended_check CHECK (unattended IN (0, 1))`); err != nil {
		return fmt.Errorf("add fb_cron_jobs.unattended check: %w", err)
	}
	return nil
}

// rewriteStoredConfigV28 removes the paths from one stored section and writes
```



`pkg/state/schema_migrations_test.go`，文件末尾追加一条测试：

`pkg/state/schema_migrations_test.go`：

**Find**（恰好出现一次）：

```go
	return true
}
```

**Replace with**：

```go
	return true
}

// TestStateV38UpgradesToV39AddsUnattended pins the execution access's
// migration (owner 2026-12-13, plan 512): a v38 database's jobs all read as
// asking — the column lands with default 0 and no backfill, because turning
// the access on for every job an upgrade finds would grant full access to work
// nobody chose it for — the store writes the column now, and running the
// migration against a table that already carries the column (a fixture built
// from the current schema with a lowered version) skips instead of failing on
// a duplicate.
func TestStateV38UpgradesToV39AddsUnattended(t *testing.T) {
	ctx := context.Background()
	db := openStateDB(t)
	dialect := dbx.DialectOf(db)

	if _, err := db.ExecContext(ctx, `ALTER TABLE fb_cron_jobs DROP COLUMN unattended`); err != nil {
		t.Fatalf("drop fb_cron_jobs.unattended: %v", err)
	}
	// A job the v38 table already holds: it must migrate as asking, without a
	// backfill statement touching it.
	if _, err := db.ExecContext(ctx,
		`INSERT INTO fb_cron_jobs (id, agent_id, project_id, schedule, prompt, created_at, updated_at) VALUES ('cron_v38_row', 'main', 'prj-1', 'every 1h', '', 1, 1)`); err != nil {
		t.Fatalf("insert the pre-migration job: %v", err)
	}
	if dialect == dbx.SQLite {
		if _, err := db.ExecContext(ctx, `PRAGMA user_version = 38`); err != nil {
			t.Fatalf("lower user_version: %v", err)
		}
	} else if err := writeDialectSchemaVersion(ctx, db, dialect, 38); err != nil {
		t.Fatalf("lower the version row: %v", err)
	}

	if err := migrateStateSchema(ctx, db, ""); err != nil {
		t.Fatalf("%s migrate to v%d: %v", dialect, stateSchemaVersion, err)
	}
	if dialect == dbx.SQLite {
		requireSchemaVersion(ctx, t, db, stateSchemaVersion)
	} else {
		version, err := readDialectSchemaVersion(ctx, db, dialect)
		if err != nil {
			t.Fatalf("read %s schema version: %v", dialect, err)
		}
		if version != stateSchemaVersion {
			t.Fatalf("%s schema version = %d, want %d", dialect, version, stateSchemaVersion)
		}
	}

	cron := &CronStore{DB: db}
	job, err := cron.GetJob(ctx, "cron_v38_row")
	if err != nil || job == nil {
		t.Fatalf("read the migrated job: %+v (%v)", job, err)
	}
	if job.Unattended {
		t.Fatal("a job the migration did not touch must read unattended=false")
	}
	// The store writes the column now: turning the access on survives a re-read.
	job.Unattended = true
	if err := cron.UpdateJobConfig(ctx, *job); err != nil {
		t.Fatalf("turn the access on for the migrated job: %v", err)
	}
	if job, err = cron.GetJob(ctx, "cron_v38_row"); err != nil || job == nil || !job.Unattended {
		t.Fatalf("re-read after the change: %+v (%v)", job, err)
	}

	// A table that already carries the column skips the ALTER rather than
	// failing on a duplicate.
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	switch dialect {
	case dbx.SQLite:
		err = migrateStateV38ToV39(ctx, conn)
	case dbx.MySQL:
		err = migrateStateV38ToV39MySQL(ctx, conn)
	case dbx.Postgres:
		err = migrateStateV38ToV39Postgres(ctx, conn)
	}
	if err != nil {
		t.Fatalf("re-run over the existing column: %v", err)
	}
}
```



`pkg/state/cron.go`，九处。任务记录多一个字段：

`pkg/state/cron.go`：

**Find**（恰好出现一次）：

```go
	Enabled bool   `json:"enabled"`
	// RepeatLimit caps how many times the job may fire, 0 for unlimited. A
```

**Replace with**：

```go
	Enabled bool   `json:"enabled"`
	// Unattended is the job's execution access: its conversations run with
	// full access, asking nothing — the default for a new job — rather than on
	// the workspace-write preset, which asks before anything leaves the
	// project (plan 512).
	Unattended bool `json:"unattended"`
	// RepeatLimit caps how many times the job may fire, 0 for unlimited. A
```



插入和更新两条语句（SQLite 和 MySQL 一套占位符，PostgreSQL 一套编号——**整段替换**，三个方言都在里面）：

**Find**（恰好出现一次）：

```go
	cronJobInsertSQL = dbx.SQL{
		SQLite: `
INSERT INTO fb_cron_jobs (id, agent_id, project_id, name, schedule, prompt, deliver, enabled, repeat_limit,
  run_count, next_run_at, last_run_at, last_status, last_error, last_output, failure_streak, created_at, updated_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		MySQL: `
INSERT INTO fb_cron_jobs (id, agent_id, project_id, name, schedule, prompt, deliver, enabled, repeat_limit,
  run_count, next_run_at, last_run_at, last_status, last_error, last_output, failure_streak, created_at, updated_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		Postgres: `
INSERT INTO fb_cron_jobs (id, agent_id, project_id, name, schedule, prompt, deliver, enabled, repeat_limit,
  run_count, next_run_at, last_run_at, last_status, last_error, last_output, failure_streak, created_at, updated_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)`,
	}
```

**Replace with**：

```go
	cronJobInsertSQL = dbx.SQL{
		SQLite: `
INSERT INTO fb_cron_jobs (id, agent_id, project_id, name, schedule, prompt, deliver, enabled, unattended, repeat_limit,
  run_count, next_run_at, last_run_at, last_status, last_error, last_output, failure_streak, created_at, updated_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		MySQL: `
INSERT INTO fb_cron_jobs (id, agent_id, project_id, name, schedule, prompt, deliver, enabled, unattended, repeat_limit,
  run_count, next_run_at, last_run_at, last_status, last_error, last_output, failure_streak, created_at, updated_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		Postgres: `
INSERT INTO fb_cron_jobs (id, agent_id, project_id, name, schedule, prompt, deliver, enabled, unattended, repeat_limit,
  run_count, next_run_at, last_run_at, last_status, last_error, last_output, failure_streak, created_at, updated_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)`,
	}
```



**Find**（恰好出现一次）：

```go
	cronJobUpdateConfigSQL = dbx.SQL{
		SQLite: `
UPDATE fb_cron_jobs
SET project_id=?, name=?, schedule=?, prompt=?, deliver=?, enabled=?, repeat_limit=?, next_run_at=?, updated_at=?
WHERE id=? AND agent_id=?`,
		MySQL: `
UPDATE fb_cron_jobs
SET project_id=?, name=?, schedule=?, prompt=?, deliver=?, enabled=?, repeat_limit=?, next_run_at=?, updated_at=?
WHERE id=? AND agent_id=?`,
		Postgres: `
UPDATE fb_cron_jobs
SET project_id=$1, name=$2, schedule=$3, prompt=$4, deliver=$5, enabled=$6, repeat_limit=$7, next_run_at=$8, updated_at=$9
WHERE id=$10 AND agent_id=$11`,
	}
```

**Replace with**：

```go
	cronJobUpdateConfigSQL = dbx.SQL{
		SQLite: `
UPDATE fb_cron_jobs
SET project_id=?, name=?, schedule=?, prompt=?, deliver=?, enabled=?, unattended=?, repeat_limit=?, next_run_at=?, updated_at=?
WHERE id=? AND agent_id=?`,
		MySQL: `
UPDATE fb_cron_jobs
SET project_id=?, name=?, schedule=?, prompt=?, deliver=?, enabled=?, unattended=?, repeat_limit=?, next_run_at=?, updated_at=?
WHERE id=? AND agent_id=?`,
		Postgres: `
UPDATE fb_cron_jobs
SET project_id=$1, name=$2, schedule=$3, prompt=$4, deliver=$5, enabled=$6, unattended=$7, repeat_limit=$8, next_run_at=$9, updated_at=$10
WHERE id=$11 AND agent_id=$12`,
	}
```



绑定参数的两处：

**Find**（恰好出现一次）：

```go
strings.TrimSpace(job.Sched), job.Prompt, strings.TrimSpace(job.Deliver), boolToInt(job.Enabled),
		job.RepeatLimit, job.RunCount, job.NextRunAt, job.LastRunAt, job.LastStatus, job.LastError,
```

**Replace with**：

```go
strings.TrimSpace(job.Sched), job.Prompt, strings.TrimSpace(job.Deliver), boolToInt(job.Enabled), boolToInt(job.Unattended),
		job.RepeatLimit, job.RunCount, job.NextRunAt, job.LastRunAt, job.LastStatus, job.LastError,
```



**Find**（恰好出现一次）：

```go
		strings.TrimSpace(job.Deliver), boolToInt(job.Enabled), job.RepeatLimit, job.NextRunAt, time.Now().Unix(),
```

**Replace with**：

```go
		strings.TrimSpace(job.Deliver), boolToInt(job.Enabled), boolToInt(job.Unattended), job.RepeatLimit, job.NextRunAt, time.Now().Unix(),
```



查询列表和扫描——按 id、按项目、到期的查询共用这一条：

**Find**（恰好出现一次）：

```go
SELECT id, agent_id, project_id, name, schedule, prompt, deliver, enabled, repeat_limit, run_count,
```

**Replace with**：

```go
SELECT id, agent_id, project_id, name, schedule, prompt, deliver, enabled, unattended, repeat_limit, run_count,
```



**Find**（恰好出现一次）：

```go
		var j CronJob
		var enabled int
```

**Replace with**：

```go
		var j CronJob
		var enabled, unattended int
```



**Find**（恰好出现一次）：

```go
&j.Name, &j.Sched, &j.Prompt, &j.Deliver, &enabled,
```

**Replace with**：

```go
&j.Name, &j.Sched, &j.Prompt, &j.Deliver, &enabled, &unattended,
```



**Find**（恰好出现一次）：

```go
		j.Enabled = enabled != 0
```

**Replace with**：

```go
		j.Enabled = enabled != 0
		j.Unattended = unattended != 0
```



`pkg/state/cron_test.go`，文件末尾追加一条测试：

`pkg/state/cron_test.go`：

**Find**（恰好出现一次）：

```go
		t.Fatalf("records left after the delete = %d, want the 3 living fires", left)
	}
}
```

**Replace with**：

```go
		t.Fatalf("records left after the delete = %d, want the 3 living fires", left)
	}
}

// TestJobExecutionAccessSurvivesTheStore pins a job's execution access through
// the store (plan 512): it is written with the job and read back with it — by
// the id lookup and by the due query the scheduler fires from — and an edit
// that carries the job's configuration carries it too. A job written without
// it, the way an older build wrote every job, reads as asking.
func TestJobExecutionAccessSurvivesTheStore(t *testing.T) {
	ctx := context.Background()
	store := &CronStore{DB: openStateDB(t)}

	next := time.Now().Unix()
	for _, job := range []CronJob{
		{ID: "job-alone", Ag: "main", ProjectID: "prj-1", Sched: "every 1h", NextRunAt: &next, Unattended: true},
		{ID: "job-asks", Ag: "main", ProjectID: "prj-1", Sched: "every 1h", NextRunAt: &next},
	} {
		if err := store.InsertJob(ctx, job); err != nil {
			t.Fatal(err)
		}
	}
	// What a v38 table held: no column of the sort.
	if _, err := store.DB.Exec(`INSERT INTO fb_cron_jobs (id, agent_id, project_id, schedule, prompt, created_at, updated_at)
VALUES ('job-old', 'main', 'prj-1', 'every 1h', '', 1, 1)`); err != nil {
		t.Fatalf("insert a job the older shape wrote: %v", err)
	}

	want := map[string]bool{"job-alone": true, "job-asks": false, "job-old": false}
	for id, unattended := range want {
		job, err := store.GetJob(ctx, id)
		if err != nil || job == nil {
			t.Fatalf("read %s: %+v (%v)", id, job, err)
		}
		if job.Unattended != unattended {
			t.Fatalf("job %s reads unattended=%v, want %v", id, job.Unattended, unattended)
		}
	}
	due, err := store.DueJobs(ctx, "main", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 2 {
		t.Fatalf("due jobs = %d, want the two that are scheduled", len(due))
	}
	for _, job := range due {
		if job.Unattended != want[job.ID] {
			t.Fatalf("the due query reads job %s unattended=%v, want %v", job.ID, job.Unattended, want[job.ID])
		}
	}

	// An edit carries the access with the rest of the job's configuration.
	for _, id := range []string{"job-asks", "job-alone"} {
		job, err := store.GetJob(ctx, id)
		if err != nil || job == nil {
			t.Fatalf("read %s: %+v (%v)", id, job, err)
		}
		job.Unattended = !job.Unattended
		if err := store.UpdateJobConfig(ctx, *job); err != nil {
			t.Fatalf("edit %s: %v", id, err)
		}
		job, err = store.GetJob(ctx, id)
		if err != nil || job == nil || job.Unattended != !want[id] {
			t.Fatalf("after the edit job %s reads %+v (%v), want unattended=%v", id, job, err, !want[id])
		}
	}
}
```



`pkg/state/session_store.go`，预设来源的常量多一个（来源这一列是自由文本，不需要迁移）：

`pkg/state/session_store.go`：

**Find**（恰好出现一次）：

```go
	SessionPresetSourceObserved = "observed"
```

**Replace with**：

```go
	SessionPresetSourceObserved = "observed"
	// SessionPresetSourceTask marks the row a scheduled job wrote for the
	// conversation one of its fires runs in (plan 512): the job's execution
	// access, full access when the job runs unattended and the workspace-write
	// preset when it asks.
	SessionPresetSourceTask = "task"
```



**Verify**：

```bash
gofmt -l pkg/state
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/state
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -count=1 -run 'TestJobExecutionAccess|TestStateV38UpgradesToV39' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -count=1
```

- 第一条无输出；第二条 exit 0；第三条 2 条 `--- PASS` 加一行 `ok`；最后一条一行 `ok`。
- 最后一条里有 `TestStateMigrationMatchesFreshSchema`：一个从 v0 迁上来的库和新建的库逐个对象相同。三个 schema 文件和迁移必须一起改，就是为它。
- MySQL 和 PostgreSQL 的两个分支在这里跑不到：没有配测试库（`FOREBRAIN_TEST_DATABASE_URL` 一类，见 `pkg/state/db_test.go`）时那几条测试直接跳过。它们是照 v33→v34 的同款函数抄的，字句只换了表名、列名和版本号。

### Step 2: 引擎

`pkg/process/cron_service.go`，三处。任务的入参多一个指针字段：

`pkg/process/cron_service.go`：

**Find**（恰好出现一次）：

```go
	DeliverSet  bool
	Enabled     *bool
	RepeatLimit int
```

**Replace with**：

```go
	DeliverSet bool
	Enabled    *bool
	// Unattended is the job's execution access: on, each fire runs with full
	// access and asks nothing; off, it runs on the workspace-write preset and
	// a gate waits for the person. Nil is on for a new job (owner 2026-12-13,
	// plan 512) and keeps the stored one on an edit.
	Unattended  *bool
	RepeatLimit int
```



新建的默认值：

**Find**（恰好出现一次）：

```go
		Enabled:     in.Enabled == nil || *in.Enabled,
		RepeatLimit: in.RepeatLimit,
```

**Replace with**：

```go
		Enabled:     in.Enabled == nil || *in.Enabled,
		Unattended:  in.Unattended == nil || *in.Unattended,
		RepeatLimit: in.RepeatLimit,
```



编辑只动带了的那几项：

**Find**（恰好出现一次）：

```go
	if in.Enabled != nil {
		job.Enabled = *in.Enabled
	}
	if in.RepeatLimit != 0 {
```

**Replace with**：

```go
	if in.Enabled != nil {
		job.Enabled = *in.Enabled
	}
	if in.Unattended != nil {
		job.Unattended = *in.Unattended
	}
	if in.RepeatLimit != 0 {
```



`pkg/process/cron_fire.go`，两处。读预设的名字要多一个包：

`pkg/process/cron_fire.go`：

**Find**（恰好出现一次）：

```go
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
```

**Replace with**：

```go
	"strings"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
```



`OpenFire` 里，会话建好之后、绑项目之前，写下这一场对话的预设记录：

**Find**（恰好出现一次）：

```go
	if err := c.env.deps().SessionStore.EnsureAt(ctx, fire.SessionID, fire.Title, birth); err != nil {
		return err
	}
	// The project store's binding lists the conversation under the project,
```

**Replace with**：

```go
	if err := c.env.deps().SessionStore.EnsureAt(ctx, fire.SessionID, fire.Title, birth); err != nil {
		return err
	}
	if p.ProjectType != state.ProjectTypeBatch {
		// The job's execution access is the posture the fire's conversation
		// runs under (plan 512): a job that runs unattended opens its
		// conversation with full access, and one that asks opens it on the
		// workspace-write preset. It is written as the conversation's own
		// stored preset — the row a picker writes — so the turn's entry
		// applies it on every surface alike, and the conversation keeps it
		// when a person opens it later. A batch project's fire keeps the
		// posture of its project type, which no row describes.
		preset := appcfg.ApprovalPresetWorkspaceWrite
		if fire.Job.Unattended {
			preset = appcfg.ApprovalPresetFullAccess
		}
		if _, err := c.env.deps().SessionStore.SaveSessionPermissionPreset(ctx, fire.SessionID, string(preset), state.SessionPresetSourceTask); err != nil {
			return err
		}
	}
	// The project store's binding lists the conversation under the project,
```



`pkg/process/cron_fire_test.go`，文件末尾追加一条测试：

`pkg/process/cron_fire_test.go`：

**Find**（恰好出现一次）：

```go
	require.Equal(t, "", c.AgentID(), "a closed process hosts no scheduler")
}
```

**Replace with**：

```go
	require.Equal(t, "", c.AgentID(), "a closed process hosts no scheduler")
}

// The job's execution access is the posture its conversation runs under (plan
// 512): a job that runs unattended opens its conversation with full access
// stored, and one that asks opens it on the workspace-write preset. It is the
// conversation's own stored preset — the row a picker writes — stored before
// the first turn, so the turn's entry applies it and the conversation keeps
// it when a person opens it later.
func TestAFireRunsUnderItsJobsExecutionAccess(t *testing.T) {
	ctx := context.Background()
	f := newFireFixture(t)
	sessions := f.env.deps().SessionStore

	for _, tc := range []struct {
		sessionID  string
		unattended bool
		preset     string
	}{
		{"cron-asks-1", false, "workspace_write"},
		{"cron-alone-1", true, "full_access"},
	} {
		fire := f.fire(tc.sessionID)
		fire.Job.Unattended = tc.unattended
		require.NoError(t, f.env.Cron().OpenFire(ctx, fire), tc.sessionID)

		preset, source, _, stored, err := sessions.SessionPermissionPreset(ctx, tc.sessionID)
		require.NoError(t, err)
		require.True(t, stored, "%s: the conversation carries its posture before its first turn", tc.sessionID)
		require.Equal(t, tc.preset, preset)
		require.Equal(t, state.SessionPresetSourceTask, source)
	}

	// A batch project's fire keeps the posture of its project type — a batch
	// task is never asked anything, and no row describes that — so none is
	// written, whatever the job says.
	batchRoot := filepath.Join(f.env.Root, "batch")
	require.NoError(t, os.MkdirAll(batchRoot, 0o755))
	batch, err := f.store.Create(ctx, state.CreateProjectInput{Name: "batch", Root: batchRoot, ProjectType: state.ProjectTypeBatch})
	require.NoError(t, err)
	batchFire := f.fire("cron-batch-1")
	batchFire.Job.ProjectID, batchFire.Job.Unattended = batch.ID, true
	require.NoError(t, f.env.Cron().OpenFire(ctx, batchFire))
	_, _, _, stored, err := sessions.SessionPermissionPreset(ctx, "cron-batch-1")
	require.NoError(t, err)
	require.False(t, stored, "a batch fire writes no preset row")
}
```



**Verify**：

```bash
gofmt -l pkg/process
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/process
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestAFireRunsUnderItsJobsExecutionAccess' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- 第一条无输出；第二条 exit 0；第三条 1 条 `--- PASS` 加一行 `ok`。

### Step 3: 工具

`pkg/run/manage_kinds.go`，两处。任务的入参多一个字段，描述给模型看，和 web 表单上是同一个意思：

`pkg/run/manage_kinds.go`：

**Find**（恰好出现一次）：

```go
	Enabled  *bool   `json:"enabled,omitempty" jsonschema_description:"false pauses the task; leave it out to keep"`
}
```

**Replace with**：

```go
	Enabled  *bool   `json:"enabled,omitempty" jsonschema_description:"false pauses the task; leave it out to keep"`
	// Unattended is the task's execution access: on, each fire runs with full
	// access and asks nothing; off, it runs on the workspace-write preset and
	// a gate parks the run until someone answers it in the task's conversation.
	Unattended *bool `json:"unattended,omitempty" jsonschema_description:"Execution access. true (recommended): each fire runs with full access and asks nothing. false: it works inside the project and asks before anything else, and waits until someone opens the task's conversation. Leave it out for the recommended one when adding, and to keep on an update"`
}
```



describe 的回答里多一行：

**Find**（恰好出现一次）：

```go
		{"field": "task.enabled", "means": "false pauses the task; leave it out to keep"},
```

**Replace with**：

```go
		{"field": "task.enabled", "means": "false pauses the task; leave it out to keep"},
		{"field": "task.unattended", "means": "execution access: true (the default when adding, and recommended) runs each fire with full access and asks nothing; false runs it on the workspace-write preset, which asks before anything leaves the project and waits for the answer in the task's conversation; leave it out to keep"},
```



`pkg/process/manage_tasks.go`，七处。列表里的每一条带上它：

`pkg/process/manage_tasks.go`：

**Find**（恰好出现一次）：

```go
		"enabled": job.Enabled, "deliver": job.Deliver, "project_id": job.ProjectID,
```

**Replace with**：

```go
		"enabled": job.Enabled, "unattended": job.Unattended, "deliver": job.Deliver, "project_id": job.ProjectID,
```



新增和编辑把它交给引擎：

**Find**（恰好出现一次）：

```go
	in.Enabled = spec.Enabled
	if in.Prompt == "" {
```

**Replace with**：

```go
	in.Enabled = spec.Enabled
	in.Unattended = spec.Unattended
	if in.Prompt == "" {
```



**Find**（恰好出现一次）：

```go
	in.Enabled = spec.Enabled
	return in
}
```

**Replace with**：

```go
	in.Enabled = spec.Enabled
	in.Unattended = spec.Unattended
	return in
}
```



编辑的预览和卡片：

**Find**（恰好出现一次）：

```go
	if spec.Enabled != nil {
		after.Enabled = *spec.Enabled
	}
	return after
}
```

**Replace with**：

```go
	if spec.Enabled != nil {
		after.Enabled = *spec.Enabled
	}
	if spec.Unattended != nil {
		after.Unattended = *spec.Unattended
	}
	return after
}
```



**Find**（恰好出现一次）：

```go
	if job.Enabled != after.Enabled {
		out = append(out, run.SettingsChange{Path: prefix + "enabled", Before: job.Enabled, After: after.Enabled})
	}
	return out
}
```

**Replace with**：

```go
	if job.Enabled != after.Enabled {
		out = append(out, run.SettingsChange{Path: prefix + "enabled", Before: job.Enabled, After: after.Enabled})
	}
	if job.Unattended != after.Unattended {
		out = append(out, run.SettingsChange{Path: prefix + "execution access", Before: taskAccessWords(job.Unattended), After: taskAccessWords(after.Unattended)})
	}
	return out
}
```



一句话把两种权限说成大白话，卡片和结果都用它：

**Find**（恰好出现一次）：

```go
	return job.Sched
}

// conversationKindAdmin is a kind whose entries depend on which conversation
```

**Replace with**：

```go
	return job.Sched
}

// taskAccessWords is a task's execution access as its card says it. Two
// plain sentences, the recommended one first (owner 2026-12-13).
func taskAccessWords(unattended bool) string {
	if unattended {
		return "runs on its own with full access, asking nothing (recommended)"
	}
	return "asks before acting outside the project"
}

// conversationKindAdmin is a kind whose entries depend on which conversation
```



新增的卡片永远写一行——默认的也写：

**Find**（恰好出现一次）：

```go
	if in.Enabled != nil {
		changes = append(changes, run.SettingsChange{Path: prefix + "enabled", After: *in.Enabled})
	}
	if !found {
```

**Replace with**：

```go
	if in.Enabled != nil {
		changes = append(changes, run.SettingsChange{Path: prefix + "enabled", After: *in.Enabled})
	}
	// The card always says the access the task will run with, defaulted or
	// named: it is a grant of full access, and a person approving the task
	// is approving that.
	unattended := in.Unattended == nil || *in.Unattended
	changes = append(changes, run.SettingsChange{Path: prefix + "execution access", After: taskAccessWords(unattended)})
	if !found {
```



`pkg/process/manage_tasks_test.go`，五处，都落在 505 的测试里。**前两处改的是它钉下的两张卡片**：卡片多了一行，那两张跟着多一行，其余不变。后三处是新加的段落。

`pkg/process/manage_tasks_test.go`：

**Find**（恰好出现一次）：

```go
		{Path: "task:lint prompt", After: "Run make lint and summarize the failures"},
		{Path: "project", After: "register " + f.dir + " as a project of main"},
```

**Replace with**：

```go
		{Path: "task:lint prompt", After: "Run make lint and summarize the failures"},
		{Path: "task:lint execution access", After: "runs on its own with full access, asking nothing (recommended)"},
		{Path: "project", After: "register " + f.dir + " as a project of main"},
```



**Find**（恰好出现一次）：

```go
		{Path: "task:report enabled", After: false},
		{Path: "project", After: "register " + f.dir + " as a project of main"},
```

**Replace with**：

```go
		{Path: "task:report enabled", After: false},
		{Path: "task:report execution access", After: "runs on its own with full access, asking nothing (recommended)"},
		{Path: "project", After: "register " + f.dir + " as a project of main"},
```



**Find**（恰好出现一次）：

```go
	for _, tc := range map[string]struct {
		op    run.KindOperation
		words string
```

**Replace with**：

```go
	// The access is on the card defaulted or named, in two plain sentences
	// with the recommended one first: it is a grant of full access the person
	// is approving.
	plan = f.plan(t, f.op(run.ManageOpTaskAdd, "quiet", &run.TaskSpec{Schedule: "daily at 9:00", Prompt: "Run make lint", Unattended: &off}))
	require.Equal(t, []run.SettingsChange{
		{Path: "task:quiet schedule", After: "daily at 9:00"},
		{Path: "task:quiet prompt", After: "Run make lint"},
		{Path: "task:quiet execution access", After: "asks before acting outside the project"},
		{Path: "project", After: "register " + f.dir + " as a project of main"},
	}, plan.Changes)

	for _, tc := range map[string]struct {
		op    run.KindOperation
		words string
```



**Find**（恰好出现一次）：

```go
	require.Equal(t, "Run make lint and summarize the failures", entry["prompt"])
```

**Replace with**：

```go
	require.Equal(t, "Run make lint and summarize the failures", entry["prompt"])
	require.True(t, jobs[0].Unattended, "a task added with no access named runs unattended")
	require.Equal(t, true, entry["unattended"], "the entry says so too")
```



**Find**（恰好出现一次）：

```go
	require.Equal(t, "Run make lint", job.Prompt, "a field the edit left empty keeps its value")
}
```

**Replace with**：

```go
	require.Equal(t, "Run make lint", job.Prompt, "a field the edit left empty keeps its value")

	// The execution access moves only when the edit names it, and the card
	// says which way, in the same words as an add's.
	plan = f.plan(t, f.op(run.ManageOpTaskUpdate, id, &run.TaskSpec{Unattended: &off}))
	require.Equal(t, []run.SettingsChange{{
		Path:   "task:" + id + " execution access",
		Before: "runs on its own with full access, asking nothing (recommended)", After: "asks before acting outside the project",
	}}, plan.Changes)
	outcome = f.apply(t, f.op(run.ManageOpTaskUpdate, id, &run.TaskSpec{Unattended: &off}))
	require.Equal(t, false, outcome.Entry["unattended"])
	require.False(t, f.jobs(t)[0].Unattended, "the task asks from now on")

	// An edit that leaves the access out keeps it.
	plan = f.plan(t, f.op(run.ManageOpTaskUpdate, id, &run.TaskSpec{Prompt: "Run make lint and the tests"}))
	require.Equal(t, []run.SettingsChange{{Path: "task:" + id + " prompt", Before: "Run make lint", After: "Run make lint and the tests"}}, plan.Changes)
}
```



**Verify**：

```bash
gofmt -l pkg/process pkg/run
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/process ./pkg/run
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestTask' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/tool -count=1
```

- 第一条无输出；第二条 exit 0；第三条 5 条 `--- PASS` 加一行 `ok`；最后一条两行 `ok`。

### Step 4: 网关

`pkg/gateway/api_extra.go`，两处。请求多一个字段——指针，和 `enabled`、`deliver` 同一个道理：编辑不带它，任务自己的就不动：

`pkg/gateway/api_extra.go`：

**Find**（恰好出现一次）：

```go
	Deliver     *string `json:"deliver"`
	Enabled     *bool   `json:"enabled"`
	RepeatLimit int     `json:"repeat_limit"`
```

**Replace with**：

```go
	Deliver *string `json:"deliver"`
	Enabled *bool   `json:"enabled"`
	// Unattended is a pointer for the same reason: an edit that does not
	// name the execution access leaves the job's own alone.
	Unattended  *bool `json:"unattended"`
	RepeatLimit int   `json:"repeat_limit"`
```



**Find**（恰好出现一次）：

```go
		Enabled:     r.Enabled,
		RepeatLimit: r.RepeatLimit,
```

**Replace with**：

```go
		Enabled:     r.Enabled,
		Unattended:  r.Unattended,
		RepeatLimit: r.RepeatLimit,
```



两个处理器不用改：它们把 `state.CronJob` 直接写成 JSON，新字段自己就出来了。

`pkg/gateway/api_extra_test.go`，往那条现成的往返测试里加三句：

`pkg/gateway/api_extra_test.go`：

**Find**（恰好出现一次）：

```go
	if job.ID == "" || job.NextRunAt == nil {
		t.Fatalf("a created job must be scheduled: %#v", job)
	}
```

**Replace with**：

```go
	if job.ID == "" || job.NextRunAt == nil {
		t.Fatalf("a created job must be scheduled: %#v", job)
	}
	if !job.Unattended {
		t.Fatal("a job created with no access named runs unattended: that is the default (plan 512)")
	}
```



**Find**（恰好出现一次）：

```go
	if pausedJob.NextRunAt != nil {
		t.Fatal("a paused job must have no next fire, or the scheduler would still pick it up")
	}
```

**Replace with**：

```go
	if pausedJob.NextRunAt != nil {
		t.Fatal("a paused job must have no next fire, or the scheduler would still pick it up")
	}
	if !pausedJob.Unattended {
		t.Fatal("an edit that does not name the execution access must keep the job's own")
	}

	// Naming it moves it, and nothing else does.
	asking := cronRequest(t, s, http.MethodPut, "/api/projects/"+pid+"/cron/jobs/"+job.ID, map[string]any{"unattended": false}, s.handleCronJob, "id", pid, "jobId", job.ID)
	var askingJob state.CronJob
	if err := json.Unmarshal(asking.Body.Bytes(), &askingJob); err != nil || askingJob.Unattended {
		t.Fatalf("turning the execution access off must be stored: %+v (%v)", askingJob, err)
	}
```



**Verify**：

```bash
gofmt -l pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 -run 'TestCronJobsRoundTripThroughTheAPI' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- 第一条无输出；第二条一条 `--- PASS` 加一行 `ok`。

### Step 5: web 的任务表单

都在 `frontend/` 里。先装依赖：`pnpm install --frozen-lockfile`。

`frontend/src/lib/api.ts`，两个类型各多一个可选字段：

`frontend/src/lib/api.ts`：

**Find**（恰好出现一次）：

```ts
  enabled: boolean
  repeatLimit?: number
```

**Replace with**：

```ts
  enabled: boolean
  /** Execution access: on, each fire runs with full access and asks nothing; off, it asks before anything leaves the project. */
  unattended?: boolean
  repeatLimit?: number
```



**Find**（恰好出现一次）：

```ts
  enabled?: boolean
  repeat_limit?: number
```

**Replace with**：

```ts
  enabled?: boolean
  unattended?: boolean
  repeat_limit?: number
```



`frontend/src/views/CronView.vue`，四处。提示词框的下面多一个开关和两句话（批处理项目的任务页不显示它）：

`frontend/src/views/CronView.vue`：

**Find**（恰好出现一次）：

```vue
        <Textarea v-model="editorPrompt" rows="3" class="forebrain-field min-h-0 w-full" data-testid="cron-prompt" />
      </label>

      <div class="mt-3 grid gap-3 sm:grid-cols-2">
```

**Replace with**：

```vue
        <Textarea v-model="editorPrompt" rows="3" class="forebrain-field min-h-0 w-full" data-testid="cron-prompt" />
      </label>

      <!-- 执行授权 (plan 512): on, each fire runs with full access and asks nothing — the posture a
           scheduled task needs, since nobody is at the screen when it fires. Off, it asks before
           anything leaves the project and waits in its conversation until someone answers. Both ways
           are always on screen in plain words; the one in force is the brighter, and it carries the
           recommendation when it is on. A batch project's runs keep their project type's posture, so
           the switch is not offered there. -->
      <div v-if="!batchProject" class="mt-3">
        <div class="flex items-start justify-between gap-4">
          <div>
            <div class="flex items-center gap-1.5 text-[12px] text-[var(--forebrain-text-2)]">
              <span>{{ t('cron.accessLabel') }}</span>
              <BadgeComponent v-if="editorUnattended" variant="success" data-testid="cron-access-recommended">{{ t('cron.accessRecommended') }}</BadgeComponent>
            </div>
            <p
              class="mt-1 text-[11px]"
              :class="editorUnattended ? 'text-[var(--forebrain-text-2)]' : 'text-[var(--forebrain-muted-text)]'"
              data-testid="cron-access-on"
            >{{ t('cron.accessOnHint') }}</p>
            <p
              class="text-[11px]"
              :class="editorUnattended ? 'text-[var(--forebrain-muted-text)]' : 'text-[var(--forebrain-text-2)]'"
              data-testid="cron-access-off"
            >{{ t('cron.accessOffHint') }}</p>
          </div>
          <SwitchComponent
            v-model="editorUnattended"
            :aria-label="t('cron.accessLabel')"
            data-testid="cron-unattended"
          />
        </div>
      </div>

      <div class="mt-3 grid gap-3 sm:grid-cols-2">
```



表单记住它：

**Find**（恰好出现一次）：

```vue
const editorRepeatLimit = ref(0)
```

**Replace with**：

```vue
const editorRepeatLimit = ref(0)
// The execution access, on for a new task: nobody is at the screen when a
// scheduled task fires (plan 512).
const editorUnattended = ref(true)
```



打开编辑器时读任务自己的：

**Find**（恰好出现一次）：

```vue
  editorRepeatLimit.value = job?.repeatLimit ?? 0
```

**Replace with**：

```vue
  editorRepeatLimit.value = job?.repeatLimit ?? 0
  editorUnattended.value = job?.unattended ?? true
```



保存时发出去：

**Find**（恰好出现一次）：

```vue
      repeat_limit: editorRepeatLimit.value > 0 ? editorRepeatLimit.value : 0,
    }
```

**Replace with**：

```vue
      repeat_limit: editorRepeatLimit.value > 0 ? editorRepeatLimit.value : 0,
      // A batch project's runs keep their project type's posture, so the switch
      // is neither offered there nor sent.
      ...(batchProject.value ? {} : { unattended: editorUnattended.value }),
    }
```



`frontend/src/locales/index.ts`，中文和英文各四个键：

`frontend/src/locales/index.ts`：

**Find**（恰好出现一次）：

```ts
  'cron.repeatLimitHint': '0 表示不限制',
```

**Replace with**：

```ts
  'cron.repeatLimitHint': '0 表示不限制',
  'cron.accessLabel': '执行授权',
  'cron.accessRecommended': '推荐',
  'cron.accessOnHint': '开：任务到点自己跑，全程不问你。',
  'cron.accessOffHint': '关：任务只在项目目录里动手，超出这个范围时先停下来问你。',
```



**Find**（恰好出现一次）：

```ts
  'cron.repeatLimitHint': '0 means no limit',
```

**Replace with**：

```ts
  'cron.repeatLimitHint': '0 means no limit',
  'cron.accessLabel': 'Execution access',
  'cron.accessRecommended': 'Recommended',
  'cron.accessOnHint': 'On: the task runs on its own when it is due and asks nothing.',
  'cron.accessOffHint': 'Off: it works inside the project and stops to ask before anything else.',
```



`frontend/src/views/CronView.test.ts`，四处。样例里的两个任务各带一种权限：

`frontend/src/views/CronView.test.ts`：

**Find**（恰好出现一次）：

```ts
    enabled: true,
    nextRunAt: 1_700_000_000,
```

**Replace with**：

```ts
    enabled: true,
    unattended: true,
    nextRunAt: 1_700_000_000,
```



**Find**（恰好出现一次）：

```ts
        enabled: false,
        nextRunAt: undefined,
```

**Replace with**：

```ts
        enabled: false,
        unattended: false,
        nextRunAt: undefined,
```



一条新测试：

**Find**（恰好出现一次）：

```ts
  it('reads the history in a modal over the table', async () => {
```

**Replace with**：

```ts
  it('gives a task an execution-access switch, on by default, and sends its way with the task', async () => {
    const wrapper = await mountView()

    // A new task starts with the access on: nobody is at the screen when a
    // scheduled task fires. Both ways are said in plain words, and the one in
    // force carries the recommendation.
    await wrapper.find('[data-testid="cron-new"]').trigger('click')
    await flushPromises()
    const fresh = wrapper.find('[data-testid="cron-unattended"]')
    expect(fresh.attributes('role')).toBe('switch')
    expect(fresh.attributes('aria-checked')).toBe('true')
    expect(fresh.attributes('aria-label')).toBe('执行授权')
    expect(wrapper.find('[data-testid="cron-access-on"]').text()).toBe('开：任务到点自己跑，全程不问你。')
    expect(wrapper.find('[data-testid="cron-access-off"]').text()).toBe('关：任务只在项目目录里动手，超出这个范围时先停下来问你。')
    expect(wrapper.find('[data-testid="cron-access-recommended"]').exists()).toBe(true)
    // The builder's own preview is debounced; let it run while its answer is mocked.
    await new Promise((resolve) => setTimeout(resolve, 450))
    await flushPromises()
    await wrapper.find('[data-testid="cron-editor"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="cron-editor"]').exists()).toBe(false)

    // An edit opens on the task's stored access, and the switch's way is what
    // the save sends.
    await wrapper.find('[data-testid="cron-edit-j2"]').trigger('click')
    await flushPromises()
    const asking = wrapper.find('[data-testid="cron-unattended"]')
    expect(asking.attributes('aria-checked')).toBe('false')
    expect(wrapper.find('[data-testid="cron-access-recommended"]').exists()).toBe(false)
    await asking.trigger('click')
    expect(wrapper.find('[data-testid="cron-unattended"]').attributes('aria-checked')).toBe('true')
    expect(wrapper.find('[data-testid="cron-access-recommended"]').exists()).toBe(true)
    await new Promise((resolve) => setTimeout(resolve, 450))
    await flushPromises()
    await wrapper.find('[data-testid="cron-save"]').trigger('click')
    await flushPromises()
    expect(forebrainApi.cronUpdate).toHaveBeenCalledWith('p1', 'j2', {
      name: 'Cleanup',
      schedule: 'every monday 9am',
      prompt: 'run it',
      deliver: '',
      repeat_limit: 0,
      unattended: true,
    })

    // The switch in the 启用 column says nothing about the access, so pausing a task keeps it.
    await wrapper.find('[data-testid="cron-toggle-j1"]').trigger('click')
    await flushPromises()
    expect(forebrainApi.cronUpdate).toHaveBeenLastCalledWith('p1', 'j1', { enabled: false })
  })

  it('reads the history in a modal over the table', async () => {
```



批处理项目那条现成的测试多三句：

**Find**（恰好出现一次）：

```ts
    expect(wrapper.find('[data-testid="cron-deliver-batch-hint"]').text()).toContain('结束通知由项目设置里的「任务通知」负责')
```

**Replace with**：

```ts
    expect(wrapper.find('[data-testid="cron-deliver-batch-hint"]').text()).toContain('结束通知由项目设置里的「任务通知」负责')
    // A batch run keeps its project type's posture, so the execution-access
    // switch is neither offered nor sent (plan 512).
    expect(wrapper.find('[data-testid="cron-unattended"]').exists()).toBe(false)
    await wrapper.find('[data-testid="cron-save"]').trigger('click')
    await flushPromises()
    expect(vi.mocked(forebrainApi.cronUpdate).mock.lastCall?.[2]).not.toHaveProperty('unattended')
```



**Verify**（在 `frontend/` 里）：

```bash
npx vitest run src/views/CronView.test.ts
npx vue-tsc --noEmit
```

- 第一条 `Tests 10 passed`（改动前是 9 条）。输出里会有一条 `not contained inside HTMLBodyElement` 的告警，来自下拉框的传送门，改动前就有，不是失败。
- 第二条 exit 0。

### Step 6: 收尾验证

```bash
gofmt -l pkg/state pkg/process pkg/run pkg/gateway
CGO_ENABLED=1 go vet -tags fts5 ./pkg/state pkg/process pkg/run pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety ./pkg/state ./pkg/architecture ./pkg/appserver -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1
git status --porcelain
```

- 第一条无输出；第二条 exit 0。
- 第三条九个包全部 `ok`。`./pkg/tui` 只允许挂 `TestEveryBuiltInToolHasAnApprovalTitle`，报的是 497 那一份计划的四个工具在 TS 措辞表里没有名字——和本计划无关，本计划不碰那两张表。**其它任何一条失败都按 STOP 处理。**
- 第四条全部 `ok`。
- `git status --porcelain` 只列 Scope 里的路径。

再做六次反证，证明新测试真的在量它们守着的东西。

第一次，在 `pkg/process/cron_fire.go` 里找到这一行（**以 `preset = appcfg.ApprovalPresetFullAccess` 开头，整个文件里只有这一处**），把 `FullAccess` 临时改成 `WorkspaceWrite`，跑：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestAFireRunsUnderItsJobsExecutionAccess'
```

应当 `FAIL`——一个无人值守的任务，它的对话拿到的是“要问”的预设。

第二次，在 `pkg/process/cron_service.go` 里找到这一行（**以 `Unattended:  in.Unattended == nil` 开头，整个文件里只有这一处**），把 `== nil ||` 临时改成 `!= nil &&`，跑：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestTaskApplyAddRegistersTheDirectoryAndStoresTheJob'
```

应当 `FAIL`——没说权限的新任务变成了“要问”，默认值反了。

第三次，在 `pkg/state/cron.go` 里找到这一行（**以 `j.Unattended = unattended != 0` 开头，整个文件里只有这一处**），把它临时删掉，跑：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -count=1 -run 'TestJobExecutionAccessSurvivesTheStore'
```

应当 `FAIL`——写进去的开，读出来永远是关。

第四次，在 `pkg/state/schema_migrations.go` 的 `migrateStateV38ToV39` 里找到 `ADD COLUMN unattended INTEGER NOT NULL DEFAULT 0 CHECK`（**整个文件里只有这一处**），把其中的 `DEFAULT 0` 临时改成 `DEFAULT 1`，跑：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -count=1 -run 'TestStateV38UpgradesToV39AddsUnattended'
```

应当 `FAIL`——升级把已有的任务全改成了完全访问，这正是裁定里不许的事。

第五次，在 `pkg/process/manage_tasks.go` 里找到这一行（**以 `changes = append(changes, run.SettingsChange{Path: prefix + "execution access"` 开头，整个文件里只有这一处**），把其中的 `taskAccessWords(unattended)` 临时改成 `taskAccessWords(!unattended)`，跑：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestTaskAddIsSettledBeforeItIsAskedAbout'
```

应当 `FAIL`——卡片把要批的权限说反了。

第六次，在 `frontend/src/views/CronView.vue` 里找到这一行（**以 `...(batchProject.value ? {} : { unattended: editorUnattended.value }),` 开头，整个文件里只有这一处**），把它临时删掉，在 `frontend/` 里跑：

```bash
npx vitest run src/views/CronView.test.ts
```

应当 `FAIL`——开关拨了，保存时没发出去。

六处都改回去之后六条都通过。把十二次结果记进 Implementation Status。

## Test plan

自动化之外，这些需要一个人在真实安装上看一眼（本计划干跑没有覆盖）：

1. web 的任务页，点新建：提示词下面有“执行授权”，开关是开的，旁边带“推荐”；两句话都在，开着的那一句亮。拨到关：推荐消失，关着的那一句亮。保存，再编辑：开关停在保存时的位置。在列表里暂停再恢复，再编辑：位置没变。
2. 在终端里对代理说“每天早上九点跑一次 `make test`，把失败的汇总给我”。批准卡上多一行 `execution access`，写的是 `runs on its own with full access, asking nothing (recommended)`——你没有说权限，它也写。批准。到点：任务跑完，全程没有任何提问；`/tasks` 打开那场对话，`/permissions` 显示的是完全访问。
3. 再建一个，说“这个任务不要完全访问”。卡片那一行是 `asks before acting outside the project`。让它做一件需要批准的事：到点后这一轮停下来，屏幕上一行“is waiting for your approval”；`/tasks` 打开那场对话，终端当场问。
4. 升级前就有的一个任务：升级后第一次触发，遇到关卡照旧停下来等人（它是关的）。在 web 的任务页把它的开关打开、保存，下一次触发不再问。
5. 一个批处理项目：任务页的表单里没有这个开关。
6. VS Code 的 webview 里，任务页和 web 一样。

## Done criteria

全部必须成立。

- [ ] `grep -c 'const stateSchemaVersion = 39' pkg/state/schema_migrations.go` 返回 `1`
- [ ] `grep -c 'Unattended' pkg/state/cron.go` 返回 `5`；`grep -c 'unattended' pkg/state/schema.sql` 返回 `1`
- [ ] `grep -c 'SaveSessionPermissionPreset' pkg/process/cron_fire.go` 返回 `1`
- [ ] `grep -c 'taskAccessWords' pkg/process/manage_tasks.go` 返回 `4`
- [ ] `grep -cF 'json:"unattended"' pkg/gateway/api_extra.go` 返回 `1`
- [ ] `grep -c 'editorUnattended' frontend/src/views/CronView.vue` 返回 `7`；`grep -cF 'cron.access' frontend/src/locales/index.ts` 返回 `8`
- [ ] Step 1 的 2 条、Step 2 的 1 条、Step 3 的 5 条、Step 4 的 1 条、Step 5 的新测试全部 PASS；505 其余的任务测试、508 的 `OpenFire` 测试照旧通过
- [ ] Step 6 的六次反证做过：改坏后红，恢复后绿
- [ ] `gofmt -l pkg/state pkg/process pkg/run pkg/gateway` 无输出
- [ ] `go vet` 对四个包 exit 0；`vue-tsc --noEmit` exit 0
- [ ] Step 6 第三条列出的九个包全量 exit 0；`./...` 全量 exit 0
- [ ] `git status --porcelain` 只列 Scope 里的路径
- [ ] `plans/README.md` 的状态行已更新

## STOP conditions

以下任何一条出现，停下并上报，不要自行绕过：

- Step 0 的十一个签名检查里任何一条不是预期值，改动之前那四个包不是全绿。这是需要重新计划的信号，不是改内联代码来适配的信号。
- 某个 **Find** 块在文件里出现的次数不是恰好一次。用 `grep -n -F` 确认后原样上报。
- `TestStateMigrationMatchesFreshSchema` 报任何一个对象不同，或者 `./pkg/architecture` 报任何一条。
- 你想回填（给升级前就有的任务打开开关）、想改两个预设里任何一个的含义、想在运行时另写一套“定时任务不问”的判断。前两个是重开 owner 的裁定；第三个会留下两套答案。
- 你想给批处理项目的任务也写预设记录，或者想在卡片上省掉默认的那一行。
- 某一步的验证在合理修正一次之后第二次仍然失败。

## Maintenance notes

给落地之后拥有这块代码的人：

- **开关只有一个，在任务行上。** web 的表单、网关的接口、代理用的 `task_add` / `task_update`、`/tasks` 背后的那一场对话，读写的都是 `fb_cron_jobs.unattended`。别再为它造第二份状态。
- **“默认开”只在新建那一刻由服务决定**（`CreateJob`：入参留空就是开）。编辑留空是保持。任何新的调用方只要不传这个字段，新建就是开、编辑就是不动——加调用方的时候想清楚这是不是你要的。
- **权限是在 `OpenFire` 里落到对话上的，不是在运行时判断的。** 要改“一场定时任务的对话用什么预设”，改那一处；三个宿主（网关、编辑器窗口、终端）都经过它。别在运行器里加“如果是定时任务就……”的分支——`injectSessionPermission` 读的那一行就是答案。
- **一场对话的预设是对话的。** 任务跑完之后人进来接着聊，用的还是任务给它的那一种；要换，`/permissions` 或 web 的下拉就在那场对话里。来源记着 `task`，日志里看得出这一行不是人挑的；没有任何界面把它当标签显示，别加。
- **升级不回填。** 迁移把已有的任务留在关。要给老任务打开，在任务页里拨开关，或者让代理改。
- **批处理项目的任务不碰这套。** 它们的姿态是项目类型给的。
- **卡片永远写明。** `planAdd` 那一行不在 `if in.Unattended != nil` 里面，是故意的：默认的完全访问也是一份授权，人得看见批的是什么。`taskAccessWords` 是卡片、编辑预览共用的两句大白话，改措辞只改它。
- **明确推迟的后续项**：
  1. web 的任务列表里看出每个任务是哪一种，并且从那一行直接拨（现在要打开编辑器）。
  2. 定时任务运行时的提示词里说一句“没人在场”——让模型不去问用户、自己拿主意。权限和这件事是两回事。
  3. 升级后在任务页上提示“你有 N 个老任务是关着的”。
  4. `/tasks` 的列表里标出每一场是带着哪种权限跑的。

## Implementation Status

（执行者完成后填写：提交哈希、Step 6 六次反证的各两次结果、九个包的结果、`./...` 全量的结果、vitest 和 vue-tsc 的结果。）
