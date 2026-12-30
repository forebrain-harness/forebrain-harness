# Plan 644: Contain the skill-install override name so it cannot delete or write outside the skills directory

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. The advisor maintains the `plans/README.md` index
> row for this plan; do not edit the index unless told to.
>
> **Drift check (run first)**: `git diff --stat 8f398631 -- pkg/skill/service.go pkg/skill/install_source.go pkg/skill/install_source_test.go pkg/skill/service_test.go`
> and `git status --porcelain -- pkg/skill/service.go pkg/skill/install_source.go pkg/skill/install_source_test.go pkg/skill/service_test.go`.
> If any in-scope file has changed since this plan was written — committed or
> not — compare the "Current state" excerpts against the live code before
> proceeding; on a content mismatch, treat it as a STOP condition. Moved line
> numbers alone are not a mismatch.

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none
- **Category**: security
- **Planned at**: commit `8f398631`, 2026-12-29

## Why this matters

The gateway skill-install endpoint takes a caller-supplied `name` and uses it
verbatim as the directory name to install into. `installSkillDirWithLock`
joins that name onto the skills root and then `os.RemoveAll`s the result
before copying the new skill in. A `name` containing `../` segments therefore
deletes an arbitrary directory relative to the skills root and writes
attacker-chosen skill bytes there — for example into a hooks or agent-rules
directory. (An absolute name is neutralized by `filepath.Join` into a nested
subdirectory under the root rather than an escape, and `.` would remove the
skills root itself; the `../` vector is the arbitrary-delete/write escape.) The
sibling create/update path already refuses `..` (`projectSkillPath`), and
discovery-derived names are single safe segments; only the install override
name is unvalidated. This closes that one gap and adds a containment recheck so
no future caller can reopen it.

## Current state

Files (roles):

- `pkg/gateway/api_extra_skills.go` — the install HTTP handler; copies the
  request `name` straight into `skill.InstallRequest` (lines 255–261).
- `pkg/skill/service.go` — `Service.Install` resolves the destination scope and
  dispatches to the git/skills.sh installers, passing `req.Name` as the override
  name (lines 353–410). `projectSkillPath` (lines 519–544) is the create/update
  path's name guard — the convention to match; it is NOT on the Install chain.
- `pkg/skill/install_source.go` — four sink call sites pass a name into
  `installSkillDirWithLock`: the named-skill git branch (line 81), the
  named-skill skills.sh branch (line 138), the single-skill fetcher override
  (line 186), and the multi-skill discovery loop (line 198, discovery-derived
  single-segment names). The join + `RemoveAll` + copy is lines 296–315.

Excerpts as they exist today:

`pkg/gateway/api_extra_skills.go:255-261` — request name enters unvalidated:
```go
req := skill.InstallRequest{
	SourceRef: body.SourceRef,
	Skill:     body.Skill,
	Name:      body.Name,
	Ref:       body.Ref,
	DestScope: skill.ScopeGlobal,
}
```

`pkg/skill/install_source.go:76-84` — the named-skill git branch carries the
override (`name`) unvalidated to the sink (the skills.sh branch at 133–141 is
identical in shape):
```go
finalName := strings.TrimSpace(name)
if finalName == "" {
	finalName = skillDir.Name
}
lock.SkillSubpath = skillDir.Subpath
if err := installSkillDirWithLock(workspace, skillDir.Path, destDir, finalName, lock); err != nil {
	return nil, err
}
return []string{finalName}, nil
```

`pkg/skill/install_source.go:180-189` — the single-skill fetcher override:
```go
if len(collectionSkills) == 1 {
	name := strings.TrimSpace(overrideName)
	if name == "" {
		name = collectionSkills[0].Name
	}
	lock.SkillSubpath = collectionSkills[0].Subpath
	if err := installSkillDirWithLock(workspace, collectionSkills[0].Path, destDir, name, lock); err != nil {
		return nil, err
	}
	return []string{name}, nil
}
```

`pkg/skill/install_source.go:296-309` — join + RemoveAll on the unvalidated name
(the two comment lines are part of the live code):
```go
func installSkillDirWithLock(workspace, skillDir, destDir, installedName string, lock LockEntry) error {
	// The boundary every install path crosses: nothing enters a skills
	// directory that discovery would then refuse to load.
	if err := ValidateSkillDir(skillDir); err != nil {
		return fmt.Errorf("cannot install %q: %w", strings.TrimSpace(installedName), err)
	}
	logSpecWarnings("install", installedName, skillDir)
	targetDir := filepath.Join(destDir, installedName)
	if err := os.RemoveAll(targetDir); err != nil {
		return err
	}
	if err := InstallFromDir(skillDir, destDir, installedName); err != nil {
		return err
	}
```

`pkg/skill/service.go:528-531` — the existing name-guard convention (create/update):
```go
dir := filepath.Join(base, filepath.FromSlash(strings.Trim(strings.TrimSpace(name), `/\`)))
if strings.TrimSpace(name) == "" || strings.Contains(name, "..") {
	return "", "", fmt.Errorf("invalid skill path")
}
```

Conventions / test exemplars (IMPORTANT — pick the right package):
- `pkg/skill/discover_test.go:173` (`TestInstallRefusesASkillWithoutADescription`,
  `package skill`) calls the unexported `installSkillDirWithLock("", source, dest,
  "demo", LockEntry{})` directly with a `writeDiscoverySkill` source and a
  `t.TempDir()` dest — the exemplar for the sink-level refusal test (no git
  fixture needed). New sink tests go in `pkg/skill/install_source_test.go`
  (`package skill`), which currently holds only `TestGlobalSkillWinsOverWorkspaceShadow`.
- `pkg/skill/service_test.go:154` (`TestInstallSkillsShPackageSkillIntoProjectScope`,
  `package skill_test` — EXTERNAL) is the end-to-end `svc.Install` exemplar with a
  local `file://` git repo and a `Name` override. Its external-package style cannot
  be copied into an internal-package test that calls unexported functions; use it
  only for the end-to-end case (which lives in `service_test.go`).
- Errors are plain `fmt.Errorf` values returned up the stack; match
  `projectSkillPath`'s refusal style.

## Commands you will need

Run every `go` command in the worktree shell AFTER the bootstrap (see Git
workflow) and with `PKG_CONFIG_PATH` exported. Go `-run` uses RE2: alternation is
`|` inside `^(...)`, never `\|`.

| Purpose | Command | Expected on success |
|---------|---------|---------------------|
| Env | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"` | exit 0 |
| Focused tests | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -run '^TestInstall' -count=1` | ok |
| Whole package | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -count=1` | ok |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/skill` | exit 0 |
| Format | `gofmt -l pkg/skill/service.go pkg/skill/install_source.go pkg/skill/install_source_test.go pkg/skill/service_test.go` | prints nothing |

(`go test` against a scratch `FOREBRAIN_HOME` is the house rule; `-tags fts5` and
`CGO_ENABLED=1` are required because the test dependency graph reaches
`pkg/state`'s sqlite/FTS5. `pkg/skill` does not need the dialect matrix.)

## Scope

**In scope** (the only files you should modify):
- `pkg/skill/service.go`
- `pkg/skill/install_source.go`
- `pkg/skill/install_source_test.go` (add internal-package sink cases)
- `pkg/skill/service_test.go` (add the external-package end-to-end case)

**Out of scope** (do NOT touch):
- `pkg/gateway/api_extra_skills.go` — the handler already forwards the name;
  validation belongs in the service boundary so every install caller is covered.
- `pkg/skill/hub.go`, `Create`/`Update`/`projectSkillPath` — already guarded.
- `ValidateSkillDir` / the skill spec grammar — source-dir validation is a
  different concern.
- `InstallOfflineArchive` (`skills_download.go`) — a separate rename path already
  sanitized via `sanitizeOfflineSkillDirName` + `home.ValidateArchiveRelPath`;
  no caller override name, no `RemoveAll`. Not a bypass; leave it.
- Any change to legitimate single-segment install behavior.

## Git workflow

- Dispatched into an isolated workspace, your branch lives in
  `.worktrees/644-skill-install-name-containment` under the project's main
  worktree, created from HEAD by the dispatch; never push or merge into the
  user's branch.
- **Bootstrap the worktree first** (gitignored native deps are absent in a fresh
  worktree): from the main worktree, symlink `third_party/libtokenizers`,
  `third_party/pdfium`, `third_party/silk` into the worktree (or run
  `scripts/fetch-libtokenizers.sh` / `scripts/fetch-pdfium.sh`), and COPY
  `pkg/gateway/dist` (go:embed `all:dist` does not follow symlinks).
  Then export `PKG_CONFIG_PATH` as in Commands. Without this, `go test`/`go vet`
  fail in the cgo step.
- Commit per logical unit; conventional-commit style as in `git log`
  (e.g. `fix(skill): contain the install override name within the skills root`).
  Include `Signed-off-by` (DCO) and an `Executed-by:` footer naming the
  display model name.
- Do NOT push or open a PR unless the operator instructed it.

## Steps

### Step 1: Red regression test at the sink — a traversal name deletes a sibling

In `pkg/skill/install_source_test.go` (`package skill`), add
`TestInstallOverrideNameContainment`, modeled on `discover_test.go:173`:
- Build a valid source skill with `writeDiscoverySkill(t, source, "name: demo", "body")`
  where `source := filepath.Join(t.TempDir(), "demo")`.
- `dest := t.TempDir()`; create a sentinel directory
  `sentinel := filepath.Join(filepath.Dir(dest), "sentinel")` with a file inside.
- Call `installSkillDirWithLock("", source, dest, "../sentinel", LockEntry{})`.
  The override `"../sentinel"` resolves to `filepath.Join(dest, "../sentinel")` =
  `filepath.Dir(dest)/sentinel` — exactly the sentinel.
- Assert the call returns an error AND the sentinel's marker file still exists
  (assert the file inside, not just the directory — `InstallFromDir` rebuilds the
  directory, so the marker file is the persistent witness). **Before the fix this
  fails**: `RemoveAll` deletes the sentinel and its marker (and `InstallFromDir`
  writes skill bytes into the rebuilt directory), so the original marker does not
  survive.
- Add table cases for `"a/b"`, `"."`, `".."` (each must error and must not remove
  `dest` itself or its parent). Add a positive case `"demo"` that installs.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -run '^TestInstallOverrideNameContainment$' -count=1` → FAIL (the `"../sentinel"` case deletes the sentinel; the `"."` case removes `dest`), confirming the destructive bug reproduces.

### Step 2: Validate the override name at the service boundary

In `pkg/skill/service.go`, add `validateInstallOverrideName(name string) error`
and call it from `Service.Install` right after the request is received (before
scope resolution, near line 368). Rules — an empty/whitespace name is allowed
(it means "use the discovered name"); a non-empty name is refused when, after
`strings.TrimSpace`, it is `"."` or `".."`, contains `".."`, contains a path
separator (`/` or `\`), or is not equal to `filepath.Base(name)`. Return
`fmt.Errorf("invalid skill install name %q", name)`. This sits upstream of ALL
four sink call sites — both source kinds (git_repo/skills_sh) and both the
named-skill branches (install_source.go:76–84 / 133–141) and the fetcher override
(180–189) — so one guard covers every caller (gateway and TUI).

**Verify**: `gofmt -l pkg/skill/service.go` prints nothing; `CGO_ENABLED=1 go vet -tags fts5 ./pkg/skill` exit 0.

### Step 3: Add a containment recheck in installSkillDirWithLock

In `pkg/skill/install_source.go`, inside `installSkillDirWithLock` immediately
after `targetDir := filepath.Join(destDir, installedName)` (line 303) and
BEFORE `os.RemoveAll`, recheck containment: compute
`rel, err := filepath.Rel(destDir, targetDir)`; refuse when `err != nil`,
`rel == ".."`, `strings.HasPrefix(rel, ".."+string(filepath.Separator))`, or
`rel == "."` (the last would remove the skills root itself). Return
`fmt.Errorf("skill install name escapes the skills directory: %q", installedName)`.
This is defense in depth: it holds even if a future caller bypasses Step 2, and
it is what makes the Step 1 sink-level test pass.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -run '^TestInstallOverrideNameContainment$' -count=1` → PASS (all refusal cases error, sentinel intact, `dest` intact, positive case installs).

### Step 4: End-to-end refusal + positive install, then gates

In `pkg/skill/service_test.go` (`package skill_test`), add an end-to-end case
modeled on `TestInstallSkillsShPackageSkillIntoProjectScope:154`: `svc.Install`
with a local `file://` repo and `Name: "../sentinel"` returns an error and the
sentinel survives; a legitimate `Name: "my-skill"` installs. (This exercises
Step 2's service-boundary guard, which the sink test bypasses.)

**Verify**:
- `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -count=1` → ok
- `CGO_ENABLED=1 go vet -tags fts5 ./pkg/skill` → exit 0
- `gofmt -l pkg/skill/service.go pkg/skill/install_source.go pkg/skill/install_source_test.go pkg/skill/service_test.go` → prints nothing

## Test plan

- `TestInstallOverrideNameContainment` in `pkg/skill/install_source_test.go`
  (internal package, direct sink call — mandatory): refusal cases `"../sentinel"`
  (sentinel survives), `"a/b"`, `"."`, `".."` (`dest` and parent survive); positive
  `"demo"` installs. Model on `discover_test.go:173`.
- End-to-end `svc.Install` refusal + positive in `pkg/skill/service_test.go`
  (external package): model on `service_test.go:154`.
- Verification: the focused command in Step 3 passes including the new cases;
  the whole `pkg/skill` package stays green.

## Done criteria

Machine-checkable. ALL must hold:

- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -count=1` exits 0; the new refusal cases exist and pass.
- [ ] The Step 1 sink test failed before Step 3 and passes after (reproduce-then-fix proven; the `"../sentinel"` case actually deletes the sentinel before the fix).
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/skill` exits 0.
- [ ] `gofmt -l pkg/skill/service.go pkg/skill/install_source.go pkg/skill/install_source_test.go pkg/skill/service_test.go` prints nothing.
- [ ] `grep -n 'os.RemoveAll(targetDir)' pkg/skill/install_source.go` shows the containment recheck immediately above it.
- [ ] No in-scope-adjacent source files outside the in-scope list are modified: `git status --porcelain -- pkg/skill pkg/gateway` shows only the four in-scope files (untracked sibling `plans/64x-*.md` from parallel sessions are expected, not a violation).
- [ ] The `plans/README.md` index row for this plan exists and reflects the final status (advisor maintains the index).

## STOP conditions

Stop and report back (do not improvise) if:

- The code at the locations in "Current state" doesn't match the excerpts
  (content drift since this plan was written).
- A step's verification fails twice after a reasonable fix attempt.
- The fix appears to require touching an out-of-scope file.
- You discover the assumption "the override name reaches `installSkillDirWithLock`
  without validation" is false (some upstream guard already refuses it) — report
  the guard's location instead of duplicating it.

## Maintenance notes

- If a new install source kind is added, it must route through `Service.Install`
  (Step 2) so the override name is validated; the containment recheck (Step 3)
  is the backstop, not the primary gate.
- Reviewer should scrutinize: the `"."`/`rel == "."` refusal (removing the skills
  root itself) and that an empty override name still means "auto" (do not refuse
  empty — that breaks legitimate installs).
- Deferred: a full spec-grammar validator for skill names (lowercase-hyphen) is
  a larger product decision; this plan only enforces path containment, matching
  `projectSkillPath`'s existing `..` refusal.
- Adjacent pre-existing issue (report only, NOT in scope): the `req.Skill`
  selector via `resolveSkillSubdir` (install_source.go:266–294) only trims
  separators, so a `..` selector can stat/copy a directory outside the fetched
  repo; the install directory name itself is `filepath.Base`-contained. Separate
  finding for a future plan.

## Review notes

- Independent cold review (plan reviewer, baseline 8f398631): round 1 REVISE
  (F1 MAJOR sentinel empty-proof, F2 MAJOR wrong test exemplar file, F3 MINOR
  excerpt omitted comment, F4 MINOR named-skill branches unnamed + optional sink
  test, F5 MINOR index row). All five folded into this text; advisor verified
  each cited location (install_source.go:76-84/133-141/297-298,
  discover_test.go:173, install_source_test.go package, service_test.go:154).

## Implementation Status

- **Verdict**: APPROVE（执行阶段 1 轮 REVISE 后闭环；执行器 `qoqo/Kimi-K3.2-Flash`）
- **Executor worktree / branch**: `.worktrees/644-skill-install-name-containment`（已随合入清理）
- **Commits**: 初版 `fcadee84` → 修订 amend `78c7ff77` → rebase 到 `dev` `9ba604e4` 后补丁逐字节一致（`cmp` 通过），`--ff-only` 落 `dev` 为 `002ae1f2`。提交信息经 `scripts/check-commit-message.sh` 校验通过。
- **Revision round 1（advisor 发现）**: `validateInstallOverrideName` 用未 trim 的 `name` 做 `filepath.Base(name)` 比较，误拒原本下游会 trim 后接受的 `" my-skill "`。修订为 service 入口 `req.Name = strings.TrimSpace(req.Name)`、比较 `filepath.Base(trimmed)`，sink 顶部同步 `installedName = strings.TrimSpace(installedName)`，并补 sink/端到端带外层空白正例。
- **Documented executor deviations accepted**: 测试 frontmatter 补 `description` 以越过 `ValidateSkillDir` 到达真实 sink；sink 同时调用 `validateInstallOverrideName` 使 Step 1 要求的 `"a/b"` 拒绝成立，并保留 `filepath.Rel` 复查；`dest`/`parent`/`sentinel` 三重 marker 断言。
- **Advisor verification (own runs)**: worktree 内 `pkg/skill` 全套 PASS、`go vet` exit 0、`gofmt -l` 空、`RemoveAll` 紧邻包含复查上方、`git status` 干净且仅 4 个 in-scope 文件；在一次性 detached worktree 仅回退生产文件、保留新测试，`TestInstallOverrideNameContainment`/`TestInstallRefusesEscapingOverrideName` 如期 FAIL（`../sentinel` 标记被删、越界写发生），删除临时 worktree。
- **Merged `dev` check**: 与其他四份第一波计划合并后 `pkg/skill` 等门禁 PASS（详见 `plans/README.md` 本波记录）。
- **Left for owner / follow-up**: 未做 Windows/macOS 之外的额外平台验收；相邻既有问题 `resolveSkillSubdir` 的 `req.Skill` 选择器仅 trim 分隔符（可 `..` 读到仓库外目录，安装名仍被 Base 包含）按计划留作独立后续，不在本计划改动。