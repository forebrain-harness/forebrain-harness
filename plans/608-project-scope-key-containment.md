# Plan 608: 收紧 ProjectScope 与 ProjectStore 的 project_key 单段校验（F14）

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise. Do not edit `plans/README.md` or this plan file (the reviewer
> maintains their status).
>
> **Drift check (run first)**: `git status --porcelain -- pkg/memory/scope.go pkg/memory/scope_test.go pkg/state/project_store.go pkg/state/project_store_test.go`
> and read `pkg/memory/scope.go` + `pkg/state/project_store.go` against
> `Current state` below (line numbers may move; the quoted function bodies and
> comments must match). A clean worktree cut from `7d193fea` lacking the main
> tree's uncommitted Excerpt fix (`pkg/memory/recall.go` / `pkg/tui` /
> `frontend`) is **expected** — this plan touches none of those files.
> `Depends on` is none, so no prior-plan change is expected in these four
> files. Content mismatch → STOP 1.

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW（只在构造处与两个写入入口加了「单段」谓词，不改表结构、不改 SQL 字面量、不迁移旧数据、不改空 key 既有语义；回滚 = 回退提交）
- **Depends on**: none
- **Category**: security
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树含简报说明的前置补丁）

## Owner decisions（本批已定死的契约，不给执行器留二选一）

1. **单段键规则（逐字）**：`ProjectScope(key)` 与 `ProjectStore` 的写入口只接受**单个非特殊路径段**，拒绝集合精确为：空（含仅空白）、`.`、`..`、含路径分隔符 `/` 或 `\`、含 NUL `\x00`。**不得**额外收紧字符白名单：真实派生键 `state.ProjectKeyForRoot(root)` → `denseProjectKey` 把 `/`、`\`、`:` 映射为 `-`，产出形如 `-Users-ada-work-app`、`-Users-ada-工作区-项目` 的键（以 `-` 开头、含点与 Unicode），必须 100% 继续通过。
2. **错误文本（逐字，不改词）**：非法 key 的拒绝错误为 `fmt.Errorf("invalid project_key %q: must be a single path segment", key)`，其中 `key` 是 `strings.TrimSpace` 之后的值；英文小写、不暴露内部字段名以外的任何东西。在两个写入口（`Create`、`FindOrCreateByRoot`）里**都在任何数据库写入之前**返回该错误，不产生半行。
3. **分层约束**：`pkg/state` **不得** import `pkg/memory`（`memory` 已 import `state`，反向 import 成环且违反层表）。谓词以未导出小函数 `isProjectKeySegment(key string) bool` 在 `pkg/memory/scope.go` 与 `pkg/state/project_store.go` 各写一份，注释写明两处同规则（与 `canonicalStatePath` 注释里「mirrors safety.CanonicalPath，pkg/state 不能 import」的先例同形）。
4. **空 key 不派生，`Create` 保持现状**：`Create` 对空／全空白的 `ProjectKey` 仍 trim 后落 `""`，**不**回退为 `ProjectKeyForRoot(root)`；只有非空 key 才校验。理由（实测，见 Root cause 复现）：`pkg/gateway/memories_api_test.go:426-430`（`TestMemoriesFilesProjectScopeBoundaries`，是兄弟计划 610 的 In scope 文件，本计划不能改）钉住「没有 key 的项目没有独立记忆作用域，`scope=project` 回 400」；在 `Create` 里派生 key 后该用例实际收到 `200` 而变红（作者在 `/tmp` 树实测 `expected: 400, actual: 200`）。空 key 在 `ProjectScope` 处本来就返回 `false`，不是越界通道，保持原样不影响 F14 的围堵；空 key 派生的既有位置只有 `FindOrCreateByRoot`（`:661-664`），不动它。
5. **网关层不改**：`pkg/gateway/memories_api.go` 不在本计划 In scope。`handleMemoriesReset` 的 `scope=project`（`:195-199`）与 `resolveMemoriesScope` 的 `scope=project`（`:284-288`）对 `ProjectScope(...)` 返回 `false` 已有 `400 "this project has no independent memory scope"` 分支——本计划修完后，库里已有的坏 `project_key` 行在这两个网关入口一律 400，不再触碰文件。

## Why this matters

记忆重置与记忆文件管理是 owner 日常维护动作，`project_id` 直接来自网页与接口。只要 `fb_projects.project_key` 里某一行变成 `../..`，一次常规的「清空这个项目的记忆」就会静默删光这个 agent 的**整个工作区**（`plans/`、`skills/`、`state/`、其它项目的记忆）或工作区的父目录，还返回 `200 {"ok":true}`，没有报错、没有备份；同一越界根也会被记忆文件 CRUD 当成「项目记忆根」读写。修复后这种 key 在构造处就被拒绝：`ProjectScope` 返回 `false`，网关回 400，写入侧（`Create` / `FindOrCreateByRoot`）也不再可能把这种 key 落库。

## Root cause and evidence（发现编号 F14）

**因果链（逐环源码，基线 `7d193fea`）**

1. `pkg/memory/scope.go:55-61` `ProjectScope(key string) (Scope, bool)` 只判 `strings.TrimSpace(key) == ""`，其余一律 `return Scope{Kind: ScopeProject, Key: key}, true`。
2. `Scope.dir()`（`scope.go:83-88`）拼 `"projects/" + s.Key`；`Scope.stateSegment()`（`scope.go:94-99`）直接返回 `s.Key`。
3. `Roots.Scope(scope)`（`scope.go:148-154`）`MemoryRoot: filepath.Join(r.workspaceRoot, MemoryDirName, filepath.FromSlash(scope.dir()))`；`Root.stateScopeRoot()`（`scope.go:201-203`）`filepath.Join(r.StateRoot, stateMemoriesDir, r.scope.stateSegment())`。`filepath.Join` 会 Clean：key=`"../.."` 时 `ws/memories/projects/../..` → `ws`（整个工作区根）；key=`"../../.."` → `filepath.Dir(ws)`（工作区父目录）。
4. 写入口不校验：`pkg/state/project_store.go:586-634` `Create` 把 `strings.TrimSpace(in.ProjectKey)` 原样进 `Project{ProjectKey: …}`（`:614`）并 INSERT（`:624`）；`FindOrCreateByRoot`（`:641-699`）只在 `key == ""` 时派生（`:661-664`），非空原样落库（`:678` / `:688`）。
5. 消费端：`pkg/gateway/memories_api.go:195`（`handleMemoriesReset` `scope=project`）与 `:284`（`resolveMemoriesScope` `scope=project`）拿**库里存的** `project.ProjectKey` 调 `memory.ProjectScope`；`clearScope`（`:131-136`）随后 `memory.Clear(roots.Scope(target))`。`pkg/memory/control.go:54-65` 的 `Clear` 只做 `validateClearRoot`（`:37-50`，仅拒空／`.`／符号链接根）就 `ClearRootContents(root.MemoryRoot)`（`:10-35`，对根下每个条目 `os.RemoveAll`）与 `clearScopeState(root)`。
6. 症状：`POST /api/memories/reset {"scope":"project","project_id":"<坏行 id>"}` 返回 `200 {"ok":true,"scope":"project"}`，同时删光整个 agent 工作区（含 `plans/`、`skills/`、`state/`、`memories/`）或工作区父目录；`GET/PUT /api/memories/files` 与 `POST /api/memories/files/delete` 的 `scope=project` 也把越界后的 `MemoryRoot` 当项目记忆根读写。

**复现（作者在 `/tmp` 隔离树实跑，与主控/调查员结论一致）**

- `ProjectScope("../..")` → `ok=true`，`ResolveRootsForAgent(ws)` 的 `roots.Scope(scope).MemoryRoot == ws`，`stateScopeRoot() == ws`。
- `ProjectScope("../../..")` → `MemoryRoot == filepath.Dir(ws)`。
- 用 key `"../.."` 调 `Clear(roots.Scope(scope))` 后：预置的 `ws/plans/608.md` 与 `ws/state/memories/other/x.txt` 都被删（`stat …: no such file or directory`）。
- `ProjectStore.Create(ctx, CreateProjectInput{Name: "bad", Root: tmp, ProjectKey: "../.."})` → `err=<nil>`，`Get` 回来 `ProjectKey="../.."`；`FindOrCreateByRoot(ctx, tmp, CreateProjectInput{ProjectKey: "../.."})` → `err=<nil>`，落库 `"../.."`。（同一探针顺带看到 `Create` 不传 `ProjectKey` 落 `""`——这是既有行为，本计划**保持**它，理由见 Owner decisions 4 与下面的反证。）
- **反证：在 `Create` 里给空 key 派生会打坏兄弟计划的测试**：把 `Create` 改成空 key 回退 `ProjectKeyForRoot(root)` 后，`pkg/gateway/memories_api_test.go:426-430` 的 `TestMemoriesFilesProjectScopeBoundaries` 变红——`expected: 400, actual: 200`（无 key 的项目从「没有独立记忆作用域」变成可解析出派生 scope）。该文件不在本计划 In scope，故不采用派生。

**可达性边界（如实，不夸大成 HTTP 远程洞）**

标准 HTTP 创建项目 `POST /api/v1/projects`（`pkg/gateway/api_routes.go:251-253` → `handleProjectsCreate`，`pkg/gateway/api_extra_projects.go:331-337`）硬编码 `ProjectKey: state.ProjectKeyForRoot(root)`，而 `denseProjectKey`（`pkg/state/project_store.go:284-293`）把 `/`、`\`、`:` 全映射成 `-`，永不产出分隔符或 `..`；网关的 `sessionProjectKey`/`projectKeyForSession`（`pkg/gateway/server.go:590-608`）也从不读存储的 `project_key`，而是从 `project.Root` 现算 `state.ProjectKeyForRoot`。所以**不能**从标准 HTTP 项目创建接口注入 `..`：要进入必须先有 Go 调用方直接调 `ProjectStore.Create`／`FindOrCreateByRoot` 传入非法 `ProjectKey`，或手工改库／导入异常的 `project_key`。这是纵深防御，但一旦进入，爆炸半径是整个工作区及上级目录。

**竞争解释与排除**

- 「`Clear` 自己该加白名单」——`validateClearRoot` 的契约是「传进来的是本作用域的记忆根」，它同样要放行 `GlobalScope()` 的 `ws/memories/global`；在 `Clear` 加路径白名单是放错层的症状补丁，坏的是构造 `Scope` 的入口（`ProjectScope`）。
- 「`filepath.Join` 的 bug」——不是，Clean 是文档行为；错在把未校验的 key 当路径段。
- 「只有 `Create` 一条写入口」——实测 `FindOrCreateByRoot` 的非空 `defaults.ProjectKey` 也原样落库（见上），同一列 `fb_projects.project_key`、同一不变量，本计划一并封住。

## Current state

目标文件角色：`pkg/memory/scope.go` 定义 `Scope`/`Root`/`Roots` 与唯一的 scope 构造入口 `ProjectScope`；`pkg/state/project_store.go` 是 `fb_projects` 的读写层，含 `ProjectKeyForRoot` 与两个写入口 `Create` / `FindOrCreateByRoot`；`pkg/memory/scope_test.go` 基线不存在（本计划新建）；`pkg/state/project_store_test.go` 是 project store 的测试。

- `pkg/memory/scope.go:45-61`（逐字）：
  ```go
  // ProjectScope builds the scope of one project from its identity
  // (memories.ProjectKey). It is the only way a project scope should be
  // constructed: ok is false for an empty key, and every caller must turn
  // project-scoped behaviour off in that case rather than substitute a shared
  // scope.
  //
  // The check lives here because an empty key does not fail loudly downstream —
  // it collapses: the scope directory "projects/" + "" joins to the projects
  // parent directory itself, so an unchecked empty key would quietly write one
  // session's memory on top of the folder that holds every project's.
  func ProjectScope(key string) (Scope, bool) {
  	key = strings.TrimSpace(key)
  	if key == "" {
  		return Scope{}, false
  	}
  	return Scope{Kind: ScopeProject, Key: key}, true
  }
  ```
- `pkg/memory/scope.go:82-99`（逐字）：
  ```go
  // dir is the scope's subdirectory under the memories root.
  func (s Scope) dir() string {
  	if s.Kind == ScopeProject {
  		return "projects/" + s.Key
  	}
  	return "global"
  }

  // stateSegment is the scope's subdirectory name under per-scope state
  // directories (rollout evidence, the consolidation marker). Unlike dir it is a
  // single path segment: state layout does not mirror the memories/projects/
  // nesting, it only needs one folder per scope.
  func (s Scope) stateSegment() string {
  	if s.Kind == ScopeProject {
  		return s.Key
  	}
  	return "global"
  }
  ```
- `pkg/memory/scope.go:146-154`、`:201-203`（逐字）：
  ```go
  // Scope resolves the concrete Root for one scope within this agent's memory
  // footprint.
  func (r Roots) Scope(scope Scope) Root {
  	return Root{
  		MemoryRoot: filepath.Join(r.workspaceRoot, MemoryDirName, filepath.FromSlash(scope.dir())),
  		StateRoot:  filepath.Join(r.workspaceRoot, rolloutEvidenceState),
  		scope:      scope,
  	}
  }
  ```
  ```go
  func (r Root) stateScopeRoot() string {
  	return filepath.Join(strings.TrimSpace(r.StateRoot), stateMemoriesDir, r.scope.stateSegment())
  }
  ```
- `pkg/memory/control.go:10-35` `ClearRootContents` 与 `:37-65` `validateClearRoot` / `Clear`（只读参考，**不改**）：
  ```go
  func validateClearRoot(root, label string) error {
  	root = filepath.Clean(strings.TrimSpace(root))
  	if root == "" || root == "." {
  		return fmt.Errorf("%s is required", label)
  	}
  	info, err := os.Lstat(root)
  	if err == nil && info.Mode()&os.ModeSymlink != 0 {
  		return fmt.Errorf("refusing to clear symlinked %s %s", label, root)
  	}
  	if err != nil && !os.IsNotExist(err) {
  		return err
  	}
  	return nil
  }
  ```
  ```go
  func Clear(root Root) error {
  	if err := validateClearRoot(root.MemoryRoot, "memories root"); err != nil {
  		return err
  	}
  	if err := validateClearRoot(root.stateScopeRoot(), "scope state root"); err != nil {
  		return err
  	}
  	if err := ClearRootContents(root.MemoryRoot); err != nil {
  		return err
  	}
  	return clearScopeState(root)
  }
  ```
- `pkg/state/project_store.go:266-293`（逐字，键派生；测试要用的是 `ProjectKeyForRoot`）：
  ```go
  // ProjectKeyForRoot is a project's memory and plan-file identity: the project
  // root itself, canonical, with separators and colons turned into dashes. It
  // never walks up to a git root — a subdirectory is its own project (owner
  // 2026-10-11).
  func ProjectKeyForRoot(root string) string {
  	root = strings.TrimSpace(root)
  	if root == "" {
  		return ""
  	}
  	canonical, err := canonicalStatePath(root)
  	if err != nil {
  		canonical = filepath.Clean(root)
  	}
  	return denseProjectKey(canonical)
  }

  // denseProjectKey maps a path onto its dash-encoded key, the same transform
  // memory.ProjectKey applies to a resolved root.
  func denseProjectKey(path string) string {
  	return strings.Map(func(r rune) rune {
  		switch r {
  		case '/', '\\', ':':
  			return '-'
  		default:
  			return r
  		}
  	}, filepath.ToSlash(path))
  }
  ```
- `pkg/state/project_store.go:583-634` 的 `Create`（真实签名是值返回 `(Project, error)`，不是指针；摘录头部与落库段）：
  ```go
  // Create inserts a project for this agent. A root the agent has already
  // registered is refused with ErrProjectRootTaken, carrying the existing row;
  // one project per (agent, root) is what the unique index declares.
  func (s *ProjectStore) Create(ctx context.Context, in CreateProjectInput) (Project, error) {
  ```
  ```go
  	if strings.TrimSpace(s.agentID) == "" {
  		return Project{}, fmt.Errorf("project store has no agent")
  	}
  	projectType, err := ResolveProjectTypeForRoot(in.ProjectType, root)
  	if err != nil {
  		return Project{}, err
  	}
  	now := time.Now().Unix()
  	p := Project{
  		ID:             "prj_" + NewID("project"),
  		AgentID:        s.agentID,
  		Name:           name,
  		Icon:           strings.TrimSpace(in.Icon),
  		Description:    strings.TrimSpace(in.Description),
  		Instructions:   strings.TrimSpace(in.Instructions),
  		Root:           root,
  		ProjectKey:     strings.TrimSpace(in.ProjectKey),
  		MemoryScope:    NormalizeProjectMemoryScope(in.MemoryScope),
  ```
- `pkg/state/project_store.go:636-666` 的 `FindOrCreateByRoot`（摘录文档注释与 key 派生段）：
  ```go
  // FindOrCreateByRoot returns this agent's project bound to root, creating one
  // from defaults when none exists. root is canonicalized, and a defaults value
  // with no ProjectKey takes the key derived from the root itself. The insert is
  // a no-op when a concurrent writer registered the same root first, so two
  // surfaces opening one directory converge on a single row.
  func (s *ProjectStore) FindOrCreateByRoot(ctx context.Context, root string, defaults CreateProjectInput) (Project, bool, error) {
  ```
  ```go
  	key := strings.TrimSpace(defaults.ProjectKey)
  	if key == "" {
  		key = ProjectKeyForRoot(canonical)
  	}
  ```
- 网关消费端（只读参考，**不改**）：`pkg/gateway/memories_api.go:190-199`：
  ```go
  		project, err := store.Get(r.Context(), id)
  		if err != nil {
  			http.Error(w, "project not found", http.StatusNotFound)
  			return
  		}
  		target, ok := memory.ProjectScope(strings.TrimSpace(project.ProjectKey))
  		if !ok {
  			http.Error(w, "this project has no independent memory scope", http.StatusBadRequest)
  			return
  		}
  ```
  与 `:279-289`（`resolveMemoriesScope` 同样的 `ok` 分支，文案相同，`:286`）。四个文件端点（list `:305`、read `:338`、write `:381`、delete `:412`）都先经 `resolveMemoriesScope`。
- 测试夹具（实读）：`pkg/state/project_store_test.go:16-24` `func newProjectStoreForTest(t *testing.T, agent string) (*ProjectStore, *SessionStore)`（`OpenStateForTest(filepath.Join(t.TempDir(), "state.sqlite"))`）；该文件现有 import 为 `context`、`errors`、`fmt`、`os`、`path/filepath`、`strconv`、`sync`、`testing`、`dbx`（新测试只用 `context`、`fmt`、`filepath`、`testing`，**不需要改 import**）；文件末尾是 `TestProjectChannelEmptyAccountIsRepeatable`（`:873-886`），追加锚点用它的结尾。既有测试里 `Create` 传的自定义 `ProjectKey` 只有 `:33` 的 `"-tmp-mine"` 与 `:733` 的 `"k"`（都是合法单段键）；`pkg/memory/recall_test.go:53` 的 `ProjectScope(projectKey)` 用的是 `ProjectKey(cwd)` 派生键；`pkg/tui/run_test.go:1579` / `memory_panel_test.go:48` 用 `"-Test-memfiles"`——全部合法，不受新规则影响。
- 项目约定：`gofmt` 必须干净；测试文件下划线 ≤2（`scope_test.go` 合规）；Conventional Commits；文案不用中点 `·`；跨平台（Windows/macOS/Linux）：`/` 与 `\` 都拒，派生键由 `denseProjectKey` 抹平平台差异，Go 侧路径拼接只用 `filepath.Join`。

## Commands you will need

在 worktree 根目录执行；先准备执行环境（`MAIN_CHECKOUT` 未由派发方给出时取 `git worktree list` 第一行的主检出路径；`pkg/gateway/dist` 的构建产物不进 git，`./pkg/architecture` 与 `./pkg/gateway` 需要它，`cp -R` 会覆盖 `.gitkeep` 并补齐真实产物）：

```bash
MAIN_CHECKOUT="${MAIN_CHECKOUT:-$(git worktree list --porcelain | sed -n '1s/^worktree //p')}"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
mkdir -p pkg/gateway/dist && cp -R "$MAIN_CHECKOUT/pkg/gateway/dist/." pkg/gateway/dist/
```

所有 `go test` 带 `CGO_ENABLED=1`、`-tags fts5`、`-count=1`、`FOREBRAIN_HOME="$(mktemp -d)"`。

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l pkg/memory pkg/state` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/state` | exit 0，无输出 |
| 红态（Step 1 后） | 下方代码块第 1 条 | exit=1，`--- FAIL:` 恰 3，`--- PASS:` 恰 3，`no tests to run` 0 |
| 焦点测试（全绿后） | 下方代码块第 2 条 | exit=0，`--- PASS:` 恰 6，`--- FAIL:` 0，`no tests to run` 0 |
| 回归（受影响包） | 下方代码块第 3 条 | `./pkg/memory` 与 `./pkg/state` 都 `ok` |
| 网关契约回归 | 下方代码块第 4 条 | `ok`（`TestMemoriesFilesProjectScopeBoundaries` 仍 400、`TestMemoriesResetGlobalAndProjectScopes` 仍 PASS） |
| 架构门禁 | 下方代码块第 5 条 | exit 0 |

```bash
# 1) 红态（Step 1 测试已就位、生产尚未修）：6 个新测试里 3 个 FAIL、3 个兼容性测试 PASS
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/state -run '^TestProjectScopeRejectsKeysThatEscapeTheScopeDir$|^TestProjectScopeAcceptsDerivedProjectKeys$|^TestProjectScopeRootsStayUnderTheProjectSegment$|^TestProjectCreateRejectsProjectKeyOutsideOneSegment$|^TestProjectCreateKeepsAMissingProjectKeyEmpty$|^TestFindOrCreateByRootRejectsProjectKeyOutsideOneSegment$' -count=1 -v > /tmp/p608_red.log 2>&1; echo "exit=$?"; grep -c '^--- FAIL:' /tmp/p608_red.log; grep -c '^--- PASS:' /tmp/p608_red.log; grep -c 'no tests to run' /tmp/p608_red.log

# 2) 焦点测试（全绿后）：6 个新测试全部 PASS
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/state -run '^TestProjectScopeRejectsKeysThatEscapeTheScopeDir$|^TestProjectScopeAcceptsDerivedProjectKeys$|^TestProjectScopeRootsStayUnderTheProjectSegment$|^TestProjectCreateRejectsProjectKeyOutsideOneSegment$|^TestProjectCreateKeepsAMissingProjectKeyEmpty$|^TestFindOrCreateByRootRejectsProjectKeyOutsideOneSegment$' -count=1 -v > /tmp/p608_focus.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/p608_focus.log; grep -c '^--- FAIL:' /tmp/p608_focus.log; grep -c 'no tests to run' /tmp/p608_focus.log

# 3) 回归全包
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/state -count=1

# 4) 网关契约回归（钉住「无 key 项目没有独立记忆作用域」的既有 400 契约）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run '^TestMemoriesFilesProjectScopeBoundaries$|^TestMemoriesResetGlobalAndProjectScopes$' -count=1

# 5) 架构门禁
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1
```

（`-run` 是 RE2：交替写未转义的 `|`，每个名字用 `^...$` 精确锚定。）

## Scope

**In scope**（只许修改这些文件）：
- `pkg/memory/scope.go`
- `pkg/memory/scope_test.go`（新建）
- `pkg/state/project_store.go`
- `pkg/state/project_store_test.go`

**Out of scope**（不要碰）：
- `plans/README.md` 与本计划文件（由 reviewer 维护）。
- `pkg/gateway/memories_api.go` / `pkg/gateway/memories_api_test.go`（兄弟计划 610 负责；本计划不改网关：`ProjectScope` 返回 `false` 时两个 `scope=project` 分支已回 400）。
- `pkg/gateway/api_extra_projects.go`（HTTP 创建已用 `state.ProjectKeyForRoot(root)`，无需改）。
- `pkg/memory/control.go` / `control_test.go`（`Clear` 的契约是传进来的 `Root` 就是该作用域自己的根；不在构造处兜底的错误层修法）。
- `pkg/memory/files.go`、`backend.go`、`recall.go`、`turn_reads.go`、`store.go`、`jobs.go`、`pipeline.go` 等 `pkg/memory` 其它文件（兄弟计划 605/607/609/611 的领域；本计划只改 `scope.go`）。
- `pkg/state/` 其它文件与 `pkg/architecture/testdata/sqlite_sql_snapshot.json`（不改表结构、不改 SQL 字面量、不加迁移）。
- `pkg/tui/**`、`frontend/**`、`editors/**`。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/<name>`）内工作，不要自己创建 worktree。按逻辑单元提交（Conventional Commits，例如 `fix(memory): refuse project keys that leave one path segment`），提交用 `git commit -s`（DCO）并带 footer `Executed-by: <你的 UI footer 模型显示名>@<effort>`（必须能通过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。**永不 push、永不 merge 到用户分支**。若派发简报要求留工作区不提交则按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

在 worktree 根执行：

```bash
git status --porcelain -- pkg/memory/scope.go pkg/memory/scope_test.go pkg/state/project_store.go pkg/state/project_store_test.go
grep -n 'func ProjectScope(key string) (Scope, bool)' pkg/memory/scope.go
grep -c 'if key == ""' pkg/memory/scope.go
grep -n 'func (s \*ProjectStore) Create(ctx context.Context, in CreateProjectInput) (Project, error)' pkg/state/project_store.go
grep -n 'func (s \*ProjectStore) FindOrCreateByRoot(ctx context.Context, root string, defaults CreateProjectInput) (Project, bool, error)' pkg/state/project_store.go
grep -c 'ProjectKey:     strings.TrimSpace(in.ProjectKey),' pkg/state/project_store.go
grep -c 'key = ProjectKeyForRoot(canonical)' pkg/state/project_store.go
ls pkg/memory/scope_test.go
grep -rnE 'TestProjectScopeRejectsKeysThatEscapeTheScopeDir|TestProjectScopeAcceptsDerivedProjectKeys|TestProjectScopeRootsStayUnderTheProjectSegment|TestProjectCreateRejectsProjectKeyOutsideOneSegment|TestProjectCreateKeepsAMissingProjectKeyEmpty|TestFindOrCreateByRootRejectsProjectKeyOutsideOneSegment' pkg/ | wc -l
```

在基线 `7d193fea` 实跑过的期望输出：
- 第 1 条 → 无输出（四个文件都干净）。
- 第 2 条 → `55:func ProjectScope(key string) (Scope, bool) {`（行号可漂移，内容必须一致）。
- 第 3 条 → `1`。
- 第 4 条 → `586:func (s *ProjectStore) Create(ctx context.Context, in CreateProjectInput) (Project, error) {`。
- 第 5 条 → `641:func (s *ProjectStore) FindOrCreateByRoot(ctx context.Context, root string, defaults CreateProjectInput) (Project, bool, error) {`。
- 第 6 条 → `1`。
- 第 7 条 → `1`。
- 第 8 条 → `ls: pkg/memory/scope_test.go: No such file or directory`（打印到 stderr，退出码非 0 属预期）。
- 第 9 条 → `0`（六个新测试名全仓无重名）。

再核对 `pkg/memory/scope.go:45-61` 与 `pkg/state/project_store.go:583-666` 的摘录与 `Current state` 一致（行号可漂移，正文必须一致）；不符 → STOP 1。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

先加两个测试文件/块（本步不调用任何尚不存在的新符号，只调用现有的 `ProjectScope`、`state.ProjectKeyForRoot`、`ResolveRootsForAgent`、`Roots.Scope`、`Root.stateScopeRoot`、`ProjectStore.Create`、`ProjectStore.FindOrCreateByRoot`、`ProjectStore.ListProjects`、`ProjectStore.Get`，所以红态是断言红而不是编译红）。

**块 1** —— 新建 `pkg/memory/scope_test.go`（0 个下划线，合规；自带完整 package 与 import）：

<!-- NEW FILE pkg/memory/scope_test.go -->
```go
package memory

import (
	"path/filepath"
	"testing"

	state "github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// TestProjectScopeRejectsKeysThatEscapeTheScopeDir pins that a project scope
// key names exactly one directory segment: a dot segment, a path separator or
// a NUL byte would let the scope folder escape memories/projects to the
// memories folder, the agent workspace root or a parent of it.
func TestProjectScopeRejectsKeysThatEscapeTheScopeDir(t *testing.T) {
	for _, key := range []string{
		"",
		"   ",
		".",
		"..",
		"../..",
		"../../..",
		"../a",
		"a/..",
		"a/b",
		`a\b`,
		`..\..`,
		"a\x00b",
	} {
		if scope, ok := ProjectScope(key); ok {
			t.Fatalf("ProjectScope(%q) = %+v, want refusal: the key is not a single path segment", key, scope)
		}
	}
}

// TestProjectScopeAcceptsDerivedProjectKeys pins that the keys the runtime
// actually mints (state.ProjectKeyForRoot) still resolve: the containment rule
// must add no false refusal, so a key starting with a dash, holding a dot or
// non-ASCII characters keeps working.
func TestProjectScopeAcceptsDerivedProjectKeys(t *testing.T) {
	for _, root := range []string{
		"/home/ada/work/openclaw",
		"/tmp/mine",
		`C:\Users\ada\work\app`,
		"/home/ada/工作区/项目",
		t.TempDir(),
	} {
		key := state.ProjectKeyForRoot(root)
		if key == "" {
			t.Fatalf("ProjectKeyForRoot(%q) returned an empty key", root)
		}
		scope, ok := ProjectScope(key)
		if !ok {
			t.Fatalf("ProjectScope(%q) refused the key derived from %q", key, root)
		}
		if scope.Kind != ScopeProject || scope.Key != key {
			t.Fatalf("ProjectScope(%q) = %+v, want a project scope carrying the key", key, scope)
		}
	}
	for _, key := range []string{"-Users-doudou-workspace-app", "-Test-memfiles", "k", "a.b"} {
		if _, ok := ProjectScope(key); !ok {
			t.Fatalf("ProjectScope(%q) refused a single-segment key", key)
		}
	}
}

// TestProjectScopeRootsStayUnderTheProjectSegment pins where an accepted scope
// resolves: one directory under <workspace>/memories/projects/ and one under
// <workspace>/state/memories/, never the workspace root or a parent of it.
func TestProjectScopeRootsStayUnderTheProjectSegment(t *testing.T) {
	workspace := t.TempDir()
	roots, err := ResolveRootsForAgent(workspace)
	if err != nil {
		t.Fatal(err)
	}
	projectsDir := filepath.Join(workspace, MemoryDirName, "projects")
	for _, root := range []string{"/home/ada/work/openclaw", "/tmp/mine", `C:\Users\ada\app`, "/home/ada/工作区/项目"} {
		key := state.ProjectKeyForRoot(root)
		scope, ok := ProjectScope(key)
		if !ok {
			t.Fatalf("ProjectScope(%q) refused the key derived from %q", key, root)
		}
		resolved := roots.Scope(scope)
		if filepath.Clean(resolved.MemoryRoot) != filepath.Join(projectsDir, key) {
			t.Fatalf("MemoryRoot(%q) = %q, want it directly under %q", key, resolved.MemoryRoot, projectsDir)
		}
		rel, err := filepath.Rel(projectsDir, resolved.MemoryRoot)
		if err != nil || rel != key {
			t.Fatalf("MemoryRoot(%q) = %q is not the single segment %q under %q (rel=%q err=%v)", key, resolved.MemoryRoot, key, projectsDir, rel, err)
		}
		wantState := filepath.Join(workspace, "state", "memories", key)
		if filepath.Clean(resolved.stateScopeRoot()) != wantState {
			t.Fatalf("state scope root(%q) = %q, want %q", key, resolved.stateScopeRoot(), wantState)
		}
	}
}
```

**块 2** —— 在 `pkg/state/project_store_test.go` 末尾（`TestProjectChannelEmptyAccountIsRepeatable` 的结尾，全文唯一）追加三个测试：

<!-- EDIT pkg/state/project_store_test.go -->
Find:
```go
		if err := store.Upsert(ctx, ProjectChannel{ProjectID: p.ID, Kind: "webhook", ConfigJSON: `{}`}); err != nil {
			t.Fatalf("channel %d with an empty account key must be accepted: %v", index, err)
		}
	}
}
```
Replace:
```go
		if err := store.Upsert(ctx, ProjectChannel{ProjectID: p.ID, Kind: "webhook", ConfigJSON: `{}`}); err != nil {
			t.Fatalf("channel %d with an empty account key must be accepted: %v", index, err)
		}
	}
}

// TestProjectCreateRejectsProjectKeyOutsideOneSegment pins the store-side rule
// on a caller-supplied project key: the key is later joined into
// memories/projects/<key> and state/memories/<key>, so a dot segment, a path
// separator or a NUL byte is refused before any row is written.
func TestProjectCreateRejectsProjectKeyOutsideOneSegment(t *testing.T) {
	ctx := context.Background()
	projects, _ := newProjectStoreForTest(t, "main")
	root := t.TempDir()
	for _, key := range []string{".", "..", "../..", "../../..", "../a", "a/b", `a\b`, "a\x00b"} {
		p, err := projects.Create(ctx, CreateProjectInput{Name: "bad-key", Root: root, ProjectKey: key})
		if err == nil {
			t.Fatalf("Create with project_key %q succeeded: %+v", key, p)
		}
		want := fmt.Sprintf("invalid project_key %q: must be a single path segment", key)
		if err.Error() != want {
			t.Fatalf("Create with project_key %q error = %q, want %q", key, err.Error(), want)
		}
		rows, listErr := projects.ListProjects(ctx, ListProjectsOptions{}, 50, 0)
		if listErr != nil {
			t.Fatal(listErr)
		}
		if len(rows) != 0 {
			t.Fatalf("project_key %q left a row behind: %+v", key, rows)
		}
	}
}

// TestProjectCreateKeepsAMissingProjectKeyEmpty pins the empty-key contract:
// Create stores the caller's key trimmed and nothing else — it does not derive
// one from the root — so a project created with no key has no memory scope
// (the gateway answers 400 for it), while a supplied single-segment key is
// kept as given.
func TestProjectCreateKeepsAMissingProjectKeyEmpty(t *testing.T) {
	ctx := context.Background()
	projects, _ := newProjectStoreForTest(t, "main")
	p, err := projects.Create(ctx, CreateProjectInput{Name: "no-key", Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if p.ProjectKey != "" {
		t.Fatalf("ProjectKey = %q, want it left empty", p.ProjectKey)
	}
	stored, err := projects.Get(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.ProjectKey != "" {
		t.Fatalf("stored ProjectKey = %q, want it left empty", stored.ProjectKey)
	}

	blank, err := projects.Create(ctx, CreateProjectInput{Name: "blank", Root: t.TempDir(), ProjectKey: "   "})
	if err != nil {
		t.Fatal(err)
	}
	if blank.ProjectKey != "" {
		t.Fatalf("a blank ProjectKey stored %q, want it trimmed to empty", blank.ProjectKey)
	}

	explicit, err := projects.Create(ctx, CreateProjectInput{Name: "explicit", Root: t.TempDir(), ProjectKey: "-chosen-key"})
	if err != nil {
		t.Fatal(err)
	}
	if explicit.ProjectKey != "-chosen-key" {
		t.Fatalf("an explicit single-segment key stored %q, want it kept", explicit.ProjectKey)
	}
}

// TestFindOrCreateByRootRejectsProjectKeyOutsideOneSegment pins the same key
// rule on the other write path into fb_projects.project_key: a supplied
// defaults key that names more than one path segment is refused before the
// insert, while a root that already has a row still answers before defaults
// are consulted.
func TestFindOrCreateByRootRejectsProjectKeyOutsideOneSegment(t *testing.T) {
	ctx := context.Background()
	projects, _ := newProjectStoreForTest(t, "main")
	root := t.TempDir()
	for _, key := range []string{".", "..", "../..", "../a", "a/b", `a\b`, "a\x00b"} {
		if _, _, err := projects.FindOrCreateByRoot(ctx, root, CreateProjectInput{Name: "bad-key", ProjectKey: key}); err == nil {
			t.Fatalf("FindOrCreateByRoot with project_key %q succeeded, want refusal", key)
		} else if want := fmt.Sprintf("invalid project_key %q: must be a single path segment", key); err.Error() != want {
			t.Fatalf("FindOrCreateByRoot with project_key %q error = %q, want %q", key, err.Error(), want)
		}
	}
	rows, err := projects.ListProjects(ctx, ListProjectsOptions{}, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("a refused key left a row behind: %+v", rows)
	}
	created, didCreate, err := projects.FindOrCreateByRoot(ctx, root, CreateProjectInput{Name: "fine"})
	if err != nil || !didCreate {
		t.Fatalf("a root with no defaults key: created=%v err=%v", didCreate, err)
	}
	if created.ProjectKey != ProjectKeyForRoot(root) {
		t.Fatalf("FindOrCreateByRoot stored %q, want the root's key %q", created.ProjectKey, ProjectKeyForRoot(root))
	}
	again, didCreateAgain, err := projects.FindOrCreateByRoot(ctx, root, CreateProjectInput{ProjectKey: "../.."})
	if err != nil || didCreateAgain || again.ID != created.ID {
		t.Fatalf("an existing root must answer before defaults are read: created=%v id=%q err=%v", didCreateAgain, again.ID, err)
	}
}
```

**本步结束后累计补丁块数 = 2**（`K_red = 2`；用 `python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree <副本> --upto-block 2` 可机械验证到第 2 块为红）。

**Verify（预期红：断言红、非编译红）**：跑 `Commands you will need` 代码块第 1 条（命令逐字如下）：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/state -run '^TestProjectScopeRejectsKeysThatEscapeTheScopeDir$|^TestProjectScopeAcceptsDerivedProjectKeys$|^TestProjectScopeRootsStayUnderTheProjectSegment$|^TestProjectCreateRejectsProjectKeyOutsideOneSegment$|^TestProjectCreateKeepsAMissingProjectKeyEmpty$|^TestFindOrCreateByRootRejectsProjectKeyOutsideOneSegment$' -count=1 -v > /tmp/p608_red.log 2>&1; echo "exit=$?"; grep -c '^--- FAIL:' /tmp/p608_red.log; grep -c '^--- PASS:' /tmp/p608_red.log; grep -c 'no tests to run' /tmp/p608_red.log
```

预期：`exit=1`；`grep -c '^--- FAIL:'` → `3`；`grep -c '^--- PASS:'` → `3`；`grep -c 'no tests to run'` → `0`。三条失败分别为：
- `--- FAIL: TestProjectScopeRejectsKeysThatEscapeTheScopeDir`，失败断言关键字 `ProjectScope(".") = {Kind:project Key:.}, want refusal: the key is not a single path segment`；
- `--- FAIL: TestProjectCreateRejectsProjectKeyOutsideOneSegment`，失败断言关键字 `Create with project_key "." succeeded:`；
- `--- FAIL: TestFindOrCreateByRootRejectsProjectKeyOutsideOneSegment`，失败断言关键字 `FindOrCreateByRoot with project_key "." succeeded, want refusal`。

三条兼容性/契约测试 `TestProjectScopeAcceptsDerivedProjectKeys`、`TestProjectScopeRootsStayUnderTheProjectSegment`、`TestProjectCreateKeepsAMissingProjectKeyEmpty` 在红态就应 PASS（分别钉「合法派生键不被误拒」「合法 scope 根恰在 `projects/` 与 `state/memories/` 下一段」「空 key 仍落空，见 Owner decisions 4」，修复前后都成立）。若出现 `build failed`、`[no tests to run]`、或失败/通过数量不是 3/3 → STOP 7。

### Step 2: 收紧 `ProjectScope`（`pkg/memory/scope.go`）

**块 3** —— 改 `ProjectScope` 的注释与判定，并新增包内谓词 `isProjectKeySegment`（只拒空／`.`／`..`／`/`／`\`／NUL，不再收窄白名单）：

<!-- EDIT pkg/memory/scope.go -->
Find:
```go
// ProjectScope builds the scope of one project from its identity
// (memories.ProjectKey). It is the only way a project scope should be
// constructed: ok is false for an empty key, and every caller must turn
// project-scoped behaviour off in that case rather than substitute a shared
// scope.
//
// The check lives here because an empty key does not fail loudly downstream —
// it collapses: the scope directory "projects/" + "" joins to the projects
// parent directory itself, so an unchecked empty key would quietly write one
// session's memory on top of the folder that holds every project's.
func ProjectScope(key string) (Scope, bool) {
	key = strings.TrimSpace(key)
	if key == "" {
		return Scope{}, false
	}
	return Scope{Kind: ScopeProject, Key: key}, true
}
```
Replace:
```go
// ProjectScope builds the scope of one project from its identity
// (memories.ProjectKey). It is the only way a project scope should be
// constructed: ok is false for a key that does not name exactly one path
// segment, and every caller must turn project-scoped behaviour off in that
// case rather than substitute a shared scope.
//
// The check lives here because a bad key does not fail loudly downstream — it
// escapes: the scope directory "projects/" + key is joined and cleaned, so an
// empty key collapses to the projects parent directory, a key of ".." climbs
// out to the memories folder, the workspace root or a directory above it, and
// a key carrying a separator names a folder nobody declared.
func ProjectScope(key string) (Scope, bool) {
	key = strings.TrimSpace(key)
	if !isProjectKeySegment(key) {
		return Scope{}, false
	}
	return Scope{Kind: ScopeProject, Key: key}, true
}

// isProjectKeySegment reports whether key can serve as the scope's folder
// name: a non-empty segment that is neither "." nor ".." and holds no path
// separator or NUL byte. It mirrors the rule pkg/state's ProjectStore applies
// to a stored project key (pkg/state/project_store.go), which restates it
// because pkg/state cannot import pkg/memory.
func isProjectKeySegment(key string) bool {
	if key == "" || key == "." || key == ".." {
		return false
	}
	if strings.ContainsAny(key, `/\`) || strings.ContainsRune(key, '\x00') {
		return false
	}
	return true
}
```

**本步结束后累计补丁块数 = 3**。

**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestProjectScopeRejectsKeysThatEscapeTheScopeDir$|^TestProjectScopeAcceptsDerivedProjectKeys$|^TestProjectScopeRootsStayUnderTheProjectSegment$' -count=1 -v > /tmp/p608_scope.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/p608_scope.log; grep -c '^--- FAIL:' /tmp/p608_scope.log; grep -c 'no tests to run' /tmp/p608_scope.log
```

预期：`exit=0`；`--- PASS:` 恰 `3`；`--- FAIL:` `0`；`no tests to run` `0`。（此刻 `pkg/state` 的 `TestProjectCreateRejectsProjectKeyOutsideOneSegment` 与 `TestFindOrCreateByRootRejectsProjectKeyOutsideOneSegment` 仍是红的，Step 3 才修；`TestProjectCreateKeepsAMissingProjectKeyEmpty` 红绿态都 PASS。）

### Step 3: 收紧 `ProjectStore` 的两个写入口（`pkg/state/project_store.go`）

**块 4** —— 在 `denseProjectKey` 之后新增同一个单段谓词 `isProjectKeySegment`（与 `pkg/memory/scope.go` 同规则；`pkg/state` 不得 import `pkg/memory`）：

<!-- EDIT pkg/state/project_store.go -->
Find:
```go
// denseProjectKey maps a path onto its dash-encoded key, the same transform
// memory.ProjectKey applies to a resolved root.
func denseProjectKey(path string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':':
			return '-'
		default:
			return r
		}
	}, filepath.ToSlash(path))
}
```
Replace:
```go
// denseProjectKey maps a path onto its dash-encoded key, the same transform
// memory.ProjectKey applies to a resolved root.
func denseProjectKey(path string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':':
			return '-'
		default:
			return r
		}
	}, filepath.ToSlash(path))
}

// isProjectKeySegment reports whether key can name one project scope as a
// single directory segment: a stored project key becomes a folder under the
// agent workspace's memories/projects/ and state/memories/, so an empty key,
// "." or "..", a path separator or a NUL byte would name its parent or a
// directory nobody declared. memory.ProjectScope applies the same rule when it
// builds a scope; it is restated here because pkg/state cannot import
// pkg/memory.
func isProjectKeySegment(key string) bool {
	if key == "" || key == "." || key == ".." {
		return false
	}
	if strings.ContainsAny(key, `/\`) || strings.ContainsRune(key, '\x00') {
		return false
	}
	return true
}
```

**块 5** —— `Create` 文档注释写明非空 key 的校验与空 key 保持原样：

<!-- EDIT pkg/state/project_store.go -->
Find:
```go
// Create inserts a project for this agent. A root the agent has already
// registered is refused with ErrProjectRootTaken, carrying the existing row;
// one project per (agent, root) is what the unique index declares.
func (s *ProjectStore) Create(ctx context.Context, in CreateProjectInput) (Project, error) {
```
Replace:
```go
// Create inserts a project for this agent. A root the agent has already
// registered is refused with ErrProjectRootTaken, carrying the existing row;
// one project per (agent, root) is what the unique index declares. A supplied
// project key that is not one path segment is refused before anything is
// written; an empty key is stored as given, so the project has no memory
// scope.
func (s *ProjectStore) Create(ctx context.Context, in CreateProjectInput) (Project, error) {
```

**块 6** —— `Create` 里解析 key：空 key 原样保持（不派生），非空且非法在任何 INSERT 之前返回 `invalid project_key %q: must be a single path segment`，并把 `p.ProjectKey` 改为用解析后的 `key`：

<!-- EDIT pkg/state/project_store.go -->
Find:
```go
	if strings.TrimSpace(s.agentID) == "" {
		return Project{}, fmt.Errorf("project store has no agent")
	}
	projectType, err := ResolveProjectTypeForRoot(in.ProjectType, root)
	if err != nil {
		return Project{}, err
	}
	now := time.Now().Unix()
	p := Project{
		ID:             "prj_" + NewID("project"),
		AgentID:        s.agentID,
		Name:           name,
		Icon:           strings.TrimSpace(in.Icon),
		Description:    strings.TrimSpace(in.Description),
		Instructions:   strings.TrimSpace(in.Instructions),
		Root:           root,
		ProjectKey:     strings.TrimSpace(in.ProjectKey),
		MemoryScope:    NormalizeProjectMemoryScope(in.MemoryScope),
```
Replace:
```go
	if strings.TrimSpace(s.agentID) == "" {
		return Project{}, fmt.Errorf("project store has no agent")
	}
	key := strings.TrimSpace(in.ProjectKey)
	if key != "" && !isProjectKeySegment(key) {
		return Project{}, fmt.Errorf("invalid project_key %q: must be a single path segment", key)
	}
	projectType, err := ResolveProjectTypeForRoot(in.ProjectType, root)
	if err != nil {
		return Project{}, err
	}
	now := time.Now().Unix()
	p := Project{
		ID:             "prj_" + NewID("project"),
		AgentID:        s.agentID,
		Name:           name,
		Icon:           strings.TrimSpace(in.Icon),
		Description:    strings.TrimSpace(in.Description),
		Instructions:   strings.TrimSpace(in.Instructions),
		Root:           root,
		ProjectKey:     key,
		MemoryScope:    NormalizeProjectMemoryScope(in.MemoryScope),
```

**块 7** —— `FindOrCreateByRoot` 文档注释写明非空 `defaults.ProjectKey` 也要单段：

<!-- EDIT pkg/state/project_store.go -->
Find:
```go
// FindOrCreateByRoot returns this agent's project bound to root, creating one
// from defaults when none exists. root is canonicalized, and a defaults value
// with no ProjectKey takes the key derived from the root itself. The insert is
// a no-op when a concurrent writer registered the same root first, so two
// surfaces opening one directory converge on a single row.
func (s *ProjectStore) FindOrCreateByRoot(ctx context.Context, root string, defaults CreateProjectInput) (Project, bool, error) {
```
Replace:
```go
// FindOrCreateByRoot returns this agent's project bound to root, creating one
// from defaults when none exists. root is canonicalized, and a defaults value
// with no ProjectKey takes the key derived from the root itself; one that names
// more than a single path segment is refused before the insert. The insert is a
// no-op when a concurrent writer registered the same root first, so two
// surfaces opening one directory converge on a single row.
func (s *ProjectStore) FindOrCreateByRoot(ctx context.Context, root string, defaults CreateProjectInput) (Project, bool, error) {
```

**块 8** —— `FindOrCreateByRoot` 的 key 派生处对非空 key 做同一校验（在插入之前返回）：

<!-- EDIT pkg/state/project_store.go -->
Find:
```go
	key := strings.TrimSpace(defaults.ProjectKey)
	if key == "" {
		key = ProjectKeyForRoot(canonical)
	}
```
Replace:
```go
	key := strings.TrimSpace(defaults.ProjectKey)
	if key == "" {
		key = ProjectKeyForRoot(canonical)
	} else if !isProjectKeySegment(key) {
		return Project{}, false, fmt.Errorf("invalid project_key %q: must be a single path segment", key)
	}
```

**本步结束后累计补丁块数 = 8**（`K_total = 8`：2 个测试块 + 6 个生产块）。

**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -run '^TestProjectCreateRejectsProjectKeyOutsideOneSegment$|^TestProjectCreateKeepsAMissingProjectKeyEmpty$|^TestFindOrCreateByRootRejectsProjectKeyOutsideOneSegment$' -count=1 -v > /tmp/p608_store.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/p608_store.log; grep -c '^--- FAIL:' /tmp/p608_store.log; grep -c 'no tests to run' /tmp/p608_store.log
```

预期：`exit=0`；`--- PASS:` 恰 `3`；`--- FAIL:` `0`；`no tests to run` `0`。

### Step 4: 全量回归与门禁

在 worktree 根执行（前三行是 fresh worktree 的环境准备：`MAIN_CHECKOUT` 未由派发方给出时取 `git worktree list` 第一行；`pkg/gateway/dist` 的构建产物不在 git 里，`./pkg/architecture` 与 `./pkg/gateway` 需要它）：

```bash
MAIN_CHECKOUT="${MAIN_CHECKOUT:-$(git worktree list --porcelain | sed -n '1s/^worktree //p')}"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
mkdir -p pkg/gateway/dist && cp -R "$MAIN_CHECKOUT/pkg/gateway/dist/." pkg/gateway/dist/
gofmt -l pkg/memory pkg/state
CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/state
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/state -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run '^TestMemoriesFilesProjectScopeBoundaries$|^TestMemoriesResetGlobalAndProjectScopes$' -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1
```

再用 `Commands you will need` 代码块第 2 条跑焦点测试。预期：
- `gofmt -l` 无输出；`go vet` exit 0；
- `./pkg/memory` 与 `./pkg/state` 都 `ok`；
- 网关契约回归 `ok`（证明空 key 项目仍回 400、`scope=project` 清空不变）；
- `./pkg/architecture` `ok`（本计划未改 SQL 字面量，`pkg/architecture/testdata/sqlite_sql_snapshot.json` 不需要再生，也不许出现在 `git status` 里）；
- 焦点测试 `exit=0`、`--- PASS:` 恰 `6`、`--- FAIL:` `0`、`no tests to run` `0`。

最后核对改动文件只有 Scope 里那四个：

```bash
git status --porcelain -- pkg/memory/scope.go pkg/memory/scope_test.go pkg/state/project_store.go pkg/state/project_store_test.go
git diff --name-only -- pkg/memory pkg/state pkg/gateway pkg/architecture
```

预期：第一条恰好列出这四个路径（`?? pkg/memory/scope_test.go` 与另外三个的 ` M`）；第二条里不出现这四个以外的路径。

## Test plan

- `pkg/memory/scope_test.go::TestProjectScopeRejectsKeysThatEscapeTheScopeDir` —— 缺陷回归：`""`、`"   "`、`"."`、`".."`、`"../.."`、`"../../.."`、`"../a"`、`"a/.."`、`"a/b"`、`` `a\b` ``、`` `..\..` ``、`"a\x00b"` 全部 `ok=false`（12 个输入逐条跑）。
- `pkg/memory/scope_test.go::TestProjectScopeAcceptsDerivedProjectKeys` —— 兼容性：`state.ProjectKeyForRoot` 对 Unix 路径、Windows 风格路径、中文路径、`t.TempDir()` 产出的真实键都 `ok=true` 且 `Scope.Key` 原样；手写单段键 `"-Users-doudou-workspace-app"`、`"-Test-memfiles"`、`"k"`、`"a.b"` 不被误拒。
- `pkg/memory/scope_test.go::TestProjectScopeRootsStayUnderTheProjectSegment` —— 边界/根路径不逃逸：`roots.Scope(scope).MemoryRoot` 恰为 `<ws>/memories/projects/<key>`，`filepath.Rel(projectsDir, MemoryRoot) == key`（单段、不以 `..` 开头），`stateScopeRoot()` 恰为 `<ws>/state/memories/<key>`。
- `pkg/state/project_store_test.go::TestProjectCreateRejectsProjectKeyOutsideOneSegment` —— 失败路径：`Create` 对 8 个非法 key 返回错误、错误文本逐字等于 `invalid project_key "<key>": must be a single path segment`，且 `ListProjects` 仍为空（未留半行）。
- `pkg/state/project_store_test.go::TestProjectCreateKeepsAMissingProjectKeyEmpty` —— 空 key 契约（兼容性）：不传 key 落 `""`（返回值与 `Get` 回来的行都核对）、空白 key 也 trim 成 `""`（不派生、不报错），显式合法键 `"-chosen-key"` 原样保留——这正是 `pkg/gateway/memories_api_test.go:426-430` 依赖的「无 key 项目没有独立记忆作用域」。
- `pkg/state/project_store_test.go::TestFindOrCreateByRootRejectsProjectKeyOutsideOneSegment` —— 第二写入口：7 个非法 `defaults.ProjectKey` 全部返回同一错误文本且不落行；空 key 正常派生 `ProjectKeyForRoot(root)`；已存在行时仍直接返回既有行（默认值不被读取）。
- 参照的既有测试模式：`newProjectStoreForTest`（`pkg/state/project_store_test.go:16-24`，建真实临时 SQLite store）；`TestProjectCreateRejectsDuplicateRoot`（同文件 `:46`，`Create` 错误路径的写法样板）；`TestSessionWithoutAProjectGetsGlobalOnly`（`pkg/memory/instruction_test.go:1083`，`ProjectScope("   ")` 的既有用法）；`newRecallFixture`（`pkg/memory/recall_test.go:20`，`ResolveRootsForAgent` + `roots.Scope(...)` 的用法样板）。
- 回归包与预期：`./pkg/memory` 与 `./pkg/state` 全量 `ok`；`./pkg/gateway -run '^TestMemoriesFilesProjectScopeBoundaries$|^TestMemoriesResetGlobalAndProjectScopes$'` `ok`；`./pkg/architecture` 门禁 `ok`。

## Done criteria

- [ ] `git status --porcelain -- pkg/memory/scope.go pkg/memory/scope_test.go pkg/state/project_store.go pkg/state/project_store_test.go` 恰列出这四个路径；`git diff --name-only -- pkg/memory pkg/state pkg/gateway pkg/architecture` 不出现这四个以外的路径。
- [ ] `gofmt -l pkg/memory/scope.go pkg/memory/scope_test.go pkg/state/project_store.go pkg/state/project_store_test.go` 无输出。
- [ ] `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/state` exit 0。
- [ ] 焦点测试（`Commands you will need` 代码块第 2 条）：`exit=0`，`--- PASS:` 恰 `6`，`--- FAIL:` `0`，`no tests to run` `0`。
- [ ] `grep -c 'func isProjectKeySegment(key string) bool' pkg/memory/scope.go` = `1`；`grep -c 'func isProjectKeySegment(key string) bool' pkg/state/project_store.go` = `1`。
- [ ] `grep -c 'invalid project_key %q: must be a single path segment' pkg/state/project_store.go` = `2`（`Create` 与 `FindOrCreateByRoot` 各一处）。
- [ ] `grep -c 'if key != "" && !isProjectKeySegment(key)' pkg/state/project_store.go` = `1`（`Create` 只校验非空 key，空 key 保持 `""`）；`grep -c 'key = ProjectKeyForRoot(canonical)' pkg/state/project_store.go` = `1`（`FindOrCreateByRoot` 的既有空 key 派生不动）；`grep -c 'key = ProjectKeyForRoot(root)' pkg/state/project_store.go` = `0`。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/state -count=1` 两包都 `ok`。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run '^TestMemoriesFilesProjectScopeBoundaries$|^TestMemoriesResetGlobalAndProjectScopes$' -count=1` `ok`。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` `ok`，且 `git status --porcelain -- pkg/architecture/testdata/sqlite_sql_snapshot.json` 无输出。

## STOP conditions

1. Step 0 的锚点或摘录与 `Current state` 不符（内容漂移，允许行号移动）——停下报告，不要按记忆猜代码。
2. 预期符号不存在或已被改成别的签名/语义：`pkg/memory/scope.go` 的 `func ProjectScope(key string) (Scope, bool)`、`pkg/state/project_store.go` 的 `func (s *ProjectStore) Create(ctx context.Context, in CreateProjectInput) (Project, error)` 与 `func (s *ProjectStore) FindOrCreateByRoot(ctx context.Context, root string, defaults CreateProjectInput) (Project, bool, error)`。
3. 需要修改 Out of scope 文件才能让验证通过（例如想改 `pkg/memory/control.go`、`pkg/gateway/memories_api.go`、SQL 或快照文件）——停下报告，不要偷偷改别的文件或绕过。
4. 架构门禁 `fanOutBudgets` / 分层 / SQL 快照 / schema 迁移约束要求超出本计划契约（例如 `pkg/state` 必须 import `pkg/memory`，或需要再生 `sqlite_sql_snapshot.json`）。
5. 同一 Verify 修复一次后第二次仍失败——停止并附上两次完整输出。
6. 回归失败点落在非本计划改动的 peer 文件上（原样上报，不修、不回退、不绕过）。
7. Step 1 红态出现 `build failed`、`[no tests to run]`，或失败/通过数量不是「3 FAIL / 3 PASS」（先检查测试块是否按原文写入；不要改生产代码凑绿）。

## Maintenance notes

- 非功能权衡：`ProjectScope` 位于记忆指令渲染、召回收集与阶段一/二 job 查询的调用路径，新判定是 3 次字符串比较 + 2 次 `strings.Contains*`，无分配、无 I/O、无锁；`Create` / `FindOrCreateByRoot` 的校验只在本地变量上做，不增加数据库往返、不改 SQL、不动既有派生（`FindOrCreateByRoot` 的空 key 派生仍是原来那一次 `ProjectKeyForRoot(canonical)`）。
- 空 key 语义（刻意保持，不派生）：`Create` 传空／空白 `ProjectKey` 仍落 `""`，即「该项目没有独立记忆作用域」——这是 `pkg/gateway/memories_api_test.go:426-430` 钉住的既有契约，本计划不能改那个文件（兄弟计划 610 的 In scope）。在 `Create` 里派生会让该用例从 400 变 200 而变红（作者实测）。空 key 本身在 `ProjectScope` 处返回 `false`，不构成 F14 的越界通道；若未来产品决定「每个项目都该有派生键」，那是改契约 + 改网关测试的独立计划。
- 失败行为：两个写入口的校验都在任何 `INSERT` 之前返回，不会留半行、不产生墓碑；`Create` 的 `ErrProjectRootTaken` 冲突路径（先 INSERT 后读回）保持不变。
- 并发：无新增共享状态、无锁顺序变化；两个入口只在本地变量上校验。
- 跨平台：`/` 与 `\` 在所有平台都被拒（Windows 反斜杠不能借道成路径段）；派生键由 `denseProjectKey` 把 `/`、`\`、`:` 抹成 `-`，测试覆盖 Unix 路径、`C:\...` 路径与中文路径，三平台同一断言；`filepath.Rel`/`filepath.Join` 用系统分隔符，不手写 `/`。
- 刻意延后：库里**已经存在**的坏 `project_key` 行不做数据迁移。修复后它们在所有 `ProjectScope` 入口被拒绝（重置回 400 `this project has no independent memory scope`，文件 CRUD 同样 400；记忆召回/合并/抽取对该 scope 关闭而不是落到别处），不会触碰任何文件。清理存量坏行是独立的数据修复任务，不在本计划。
- reviewer 必查点：① 两处 `isProjectKeySegment` 必须逐字同规则、只拒空／`.`／`..`／`/`／`\`／NUL，不能悄悄加字符白名单（会误拒真实派生键）；② 错误文本逐字一致且都出现在任何写库之前；③ `Create` **不**派生空 key（`key != "" && !isProjectKeySegment(key)`）且 `FindOrCreateByRoot` 的既有空 key 派生不动——跑 `./pkg/gateway -run '^TestMemoriesFilesProjectScopeBoundaries$'` 证明无 key 项目仍回 400；④ 测试断言失败路径而不是只断言成功；⑤ `pkg/architecture` 门禁（分层、文件名下划线、SQL 快照未变）。
- 回滚：revert 本提交即可；无 schema 变更、无数据迁移、无快照变更。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **基线树与副本**：基线树 `/private/tmp/memory-plans-gen/base/w1-src`；绿态副本 `/private/tmp/memory-plans-gen/scratch/a608-green2`（`mktree.py --from-tree … --go`，`replay.py` 全量回放第 1–8 块）；红态副本 `/private/tmp/memory-plans-gen/scratch/a608-red2`（同一基线副本 + `replay.py --upto-block 2`，只回放第 1–2 块）。
- **回放命令与结果**：
  - `python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree /private/tmp/memory-plans-gen/scratch/a608-red2 --upto-block 2` → `OK 608-project-scope-key-containment.md: edits=1 new_files=1 files=pkg/memory/scope_test.go,pkg/state/project_store_test.go`（`K_red = 2`）。
  - `python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree /private/tmp/memory-plans-gen/scratch/a608-green2` → `OK 608-project-scope-key-containment.md: edits=7 new_files=1 files=pkg/memory/scope.go,pkg/memory/scope_test.go,pkg/state/project_store.go,pkg/state/project_store_test.go`（`K_total = 8`）。
  - `--list-blocks` → 8 块：`1: new pkg/memory/scope_test.go`、`2: edit pkg/state/project_store_test.go`、`3: edit pkg/memory/scope.go`、`4–8: edit pkg/state/project_store.go`。
- **红态（K=2，`a608-red2`，命令即 `Commands you will need` 第 1 条）**：`exit=1`，`grep -c '^--- FAIL:'` → `3`，`grep -c '^--- PASS:'` → `3`，`no tests to run` → `0`（非编译红）。失败输出原文：
  - `--- FAIL: TestProjectScopeRejectsKeysThatEscapeTheScopeDir` — `scope_test.go:30: ProjectScope(".") = {Kind:project Key:.}, want refusal: the key is not a single path segment`
  - `--- FAIL: TestProjectCreateRejectsProjectKeyOutsideOneSegment` — `project_store_test.go:899: Create with project_key "." succeeded: {ID:prj_project-… ProjectKey:. MemoryScope:shared …}`
  - `--- FAIL: TestFindOrCreateByRootRejectsProjectKeyOutsideOneSegment` — `project_store_test.go:966: FindOrCreateByRoot with project_key "." succeeded, want refusal`
  - 红态就 PASS 的三条：`TestProjectScopeAcceptsDerivedProjectKeys`、`TestProjectScopeRootsStayUnderTheProjectSegment`、`TestProjectCreateKeepsAMissingProjectKeyEmpty`。
- **绿态（K=8，`a608-green2`）**：
  - `gofmt -l pkg/memory/scope.go pkg/memory/scope_test.go pkg/state/project_store.go pkg/state/project_store_test.go` → 无输出（exit 0）。
  - `CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/state` → exit 0、无输出。
  - 焦点测试（`Commands you will need` 第 2 条）→ `exit=0`，`--- PASS:` 6、`--- FAIL:` 0、`no tests to run` 0；PASS 名单：`TestProjectScopeRejectsKeysThatEscapeTheScopeDir`、`TestProjectScopeAcceptsDerivedProjectKeys`、`TestProjectScopeRootsStayUnderTheProjectSegment`、`TestProjectCreateRejectsProjectKeyOutsideOneSegment`、`TestProjectCreateKeepsAMissingProjectKeyEmpty`、`TestFindOrCreateByRootRejectsProjectKeyOutsideOneSegment`。
  - 全包回归：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/state -count=1` → `ok github.com/forebrain-harness/forebrain-harness/pkg/memory 25.544s`、`ok github.com/forebrain-harness/forebrain-harness/pkg/state 12.278s`，exit 0。
  - 网关契约回归：`… go test -tags fts5 ./pkg/gateway -run '^TestMemoriesFilesProjectScopeBoundaries$|^TestMemoriesResetGlobalAndProjectScopes$' -count=1 -v` → `exit=0`，`--- PASS:` 2（两条都 PASS，`no tests to run` 0）。
  - 架构门禁：`… go test -tags fts5 ./pkg/architecture -count=1` → `ok github.com/forebrain-harness/forebrain-harness/pkg/architecture 12.104s`（副本 `pkg/gateway/dist` 为真实构建产物）。
  - 探索记录（已改掉的旧契约）：曾按简报把 `Create` 做成空 key 派生，`a608-green` 副本里 `TestMemoriesFilesProjectScopeBoundaries` 在 `memories_api_test.go:430` 变红（`expected: 400, actual: 200`）——这是 Owner decisions 4「不派生」的依据。
- **反证（mutation，都在 `a608-green2` 上改，跑完恢复并 `cmp` 校验一致）**：
  - mutation 1：`pkg/memory/scope.go` 的 `isProjectKeySegment` 里把 `if key == "" || key == "." || key == ".." {` 改成 `if key == "" || key == "." {`（拿掉 `..` 拒绝）→ scope 三条测试 `exit=1`、`--- FAIL:` 1：`scope_test.go:30: ProjectScope("..") = {Kind:project Key:..}, want refusal: the key is not a single path segment`（`TestProjectScopeRejectsKeysThatEscapeTheScopeDir` FAIL，另两条 PASS）。
  - mutation 2：`pkg/state/project_store.go` 的 `Create` 里把 `if key != "" && !isProjectKeySegment(key) {` 改成 `if false && !isProjectKeySegment(key) {` → state 三条测试 `exit=1`、`--- FAIL:` 1：`TestProjectCreateRejectsProjectKeyOutsideOneSegment` FAIL，另两条 PASS。
- **测试片段三问自检**：① helper 签名实读：`newProjectStoreForTest(t *testing.T, agent string) (*ProjectStore, *SessionStore)`（`project_store_test.go:16`）、`OpenStateForTest(ctx, path)`、`ResolveRootsForAgent(workspaceRoot string) (Roots, error)`、`Root.stateScopeRoot()`（同包可见）、`state.ProjectKeyForRoot`；② fake/触发前置：全部走真实临时 SQLite store 与真实临时工作区，没有 fake；`t.TempDir()` 经 `ProjectKeyForRoot` 会 `EvalSymlinks`（macOS `/var`→`/private/var`），断言用同一个函数算出的值比对，所以路径形状变化不影响断言；③ stub 默认值：不涉及 stub；拒绝路径同时断言错误文本与 `ListProjects` 结果为空，不会被别的行误判。
- **独立机械检查（`/tmp/memory-plans-gen/check_plan.py`，终稿上复跑）**：`ok: true`、`errors: []`、`warnings: []`、`block_count: 8`、`touched` 恰为四个 In scope 文件、`untouched_scope: []`、`gofmt: ""`、`exact_test_names_checked: 15`；`RED SUMMARY: {"rc": 1, "fail_tests": ["TestProjectScopeRejectsKeysThatEscapeTheScopeDir", "TestProjectCreateRejectsProjectKeyOutsideOneSegment", "TestFindOrCreateByRootRejectsProjectKeyOutsideOneSegment"], "build_failed": false, "no_tests": false}`；`GREEN SUMMARY: {"rc": 0, "pass": 6, "fail": 0, "no_tests": 0}`。
- **未跑的检查与原因**：未跑 `./...` 全仓全量（本计划只动 `pkg/memory` 与 `pkg/state` 两包，已跑两包全量 + 网关契约回归 + 架构门禁）；未跑 Windows/Linux 真机（规则只依赖 `filepath` 与字符比较，测试对 `C:\…` 与中文路径给出同一断言，其余由 CI 跨平台覆盖）；未跑真实网关进程/真实模型端到端（修复是纯函数与写库前校验，红/绿单测直接覆盖，网关行为由两条既有网关用例证明未变）。

### 独立冷读评审记录（Round 1 → APPROVE）

- **Verdict**：**APPROVE**（非作者 `plan` 评审员 `qoqo/Kimi-K3.2-Flash`；Findings = NONE）。full review round = 1；主控 `check_plan.py` 亦 PASS。
- **评审亲自实跑**：8 块回放（K_red=2/K_total=8）目标严格在 4 个 In scope 文件内；`--upto-block 2` 红态 `FAIL=3 / PASS=3`（非编译/no tests）；全量后焦点 6 PASS、4 文件 `gofmt` 空、`go vet` exit 0；`./pkg/state`（17.7s）、`./pkg/memory`（22.5s）、`./pkg/migrate`（23.6s）、`./pkg/gateway` 全包（32.6s）、`./pkg/architecture`（10.7s）全包全绿。
- **偏离独立复核（空 ProjectKey 不派生、保持 `""`）**：评审实读网关测试 `:426-430` 与 `memories_api.go:284-288`，证实若强派生 key 会把「无 key 项目 `scope=project` 回 400」变 200 打红网关既有测试；空 key 在 `ProjectScope("")` 处 false 不是越界通道，接受该偏离。`TestMemoriesFilesProjectScopeBoundaries` 与 `TestMemoriesResetGlobalAndProjectScopes` 均 PASS；全仓 `FindOrCreateByRoot` 与写 `project_key` 点逐一核对无回归。
- **跨平台与 mutation**：读 Go `path_windows.go` 验证 `projects/C:` 拼接不逃逸父目录，`denseProjectKey` 合法派生键全放行；两组 mutation 精确变红预期测试；Done 全部 grep 实测等于期望，STOP 1..7 闭合。Windows 真机未跑。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。焦点 6 PASS、`pkg/memory` `ok 6.140s`、`pkg/state` `ok 6.783s`、`pkg/architecture` `ok 3.368s`、网关两条契约 `ok 0.729s`；形状 grep 全中（两包各一处 `isProjectKeySegment`、错误文案 = 2、`Create` 只校验非空 key、`key = ProjectKeyForRoot(root)` = 0）；快照零改动。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-608-project-scope-key`，提交 `7441184c`（`fix(memory): refuse project keys that leave one path segment`）。
- **收口**：ff-only 落 dev `7441184c`（未 push）；worktree/分支已删。
- **接受的口径**：谓词在两包各写一份属分层限制（`pkg/state` 不能 import `pkg/memory`），计划里已定死。
