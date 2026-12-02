# Plan 428: A loaded skill tells the model what its frontmatter declared

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan in
> `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**:
> `git diff --stat 403e2c7e -- pkg/skill/activation.go pkg/skill/skillrt.go pkg/skill/skill.go pkg/run/skills.go`
> and `git status --porcelain -- pkg/skill pkg/run`. Both must be empty.
> Parallel WIP elsewhere in the tree is not yours. Content mismatch against the
> excerpts below is a STOP condition; moved line numbers are not.
>
> HEAD may be ahead of `403e2c7e` (the tree was at `375529c8` when this plan was
> written); only a change in the in-scope paths matters, and there was none.
>
> **Second repository**: step 4 edits two pages of the documentation site,
> which is **its own repository** — `forebrain-harness.github.io/` is a clone
> of `github.com/forebrain-harness/forebrain-harness.github.io` that the main
> repo ignores (`.gitignore:66`). Your main-repo worktree has no copy of it
> (none of `.worktrees/*` does); edit the clone in the main checkout. Its
> drift check runs there:
> `git -C forebrain-harness.github.io status --porcelain -- docs/guide/skills-internals.md docs/zh/guide/skills-internals.md`
> must be empty (it is at review time; that repo was at `b204d3d` on `main`).
> That clone carries someone else's uncommitted edits under `docs/config/`
> and `docs/zh/config/` — not yours; do not stage, edit or stash them.

## Status

- **Priority**: P2
- **Effort**: S
- **Risk**: LOW
- **Depends on**: plans/426-agentskills-frontmatter-interop.md (426 makes the
  parser resolve the flag aliases this plan does not touch; if 426 has not
  landed, this plan still works). Both plans edit `pkg/skill/skill.go` — 426
  the decode and the `Skill` fields at `:43-119`, this plan only the
  `AllowedTools` comment at `:50-55` — so land 426 first and rebase; the
  regions do not overlap.
- **Category**: correctness (spec conformance)
- **Planned at**: commit `403e2c7e`, 2026-12-02
- **Executed**: 2026-12-02 — 主仓 worktree `.worktrees/exec-428-agentskills-activation-fields`,
  branch `exec-428-agentskills-activation-fields`, commit `59630f9d`, 基于 427（`41f42158`）；
  文档仓 `forebrain-harness.github.io` branch `exec-428-activation-fields`, commit `7fcb784`.
- **Verdict**: **APPROVE**. 评审亲自复跑：`./pkg/skill ./pkg/run ./pkg/tui` 全 ok；`gofmt` 空、
  `vet` 退出 0；聚焦用例 1 PASS；`catalog.go` 未改；主仓 diff 仅 in-scope 四文件；
  文档仓 `show --stat` 恰为两页、`allowed_tools` 每页一行，他人 `docs/config/` 两个脏文件原样保留。
- **Deviations**: 计划 step 2 的结构体片段只加了 `Compatibility`/`License`，但 step 3 与文档单元格要求
  `allowed_tools`，故 `mergedSkillEntry` 同时新增 `allowedTools` 并在 `collect()` 与 `LoadActivation`
  两处填充（计划结构体片段本身含 `AllowedTools` 字段，仅填充行未写明）。
  执行期本机磁盘一度 100% 满导致一次 `no space left on device`，清缓存后复跑全绿，未改任何断言。

## Why this matters

The Agent Skills spec defines optional frontmatter that is *about execution*:
`compatibility` (up to 500 characters, "indicates environment requirements —
intended product, system packages, network access") and `license`. The official
client guide, in "What the model receives", calls out exactly that:
frontmatter "may contain fields useful at activation time — for example,
`compatibility` notes environment requirements that could inform how the model
executes the skill's instructions".

Forebrain parses all of it (`pkg/skill/skill.go:47-49`) and then throws it
away when a skill is loaded: the `<skill>` block the model receives carries the
name, the path, a JSON context of the directory listing, and the body
(`pkg/skill/activation.go:111-132`). A skill that says
`compatibility: Requires Python 3.14+ and uv` therefore never tells the model
that — the model runs the skill's commands and discovers the requirement as a
failure.

This plan makes the load honest about what the file declared, and records the
one field that is deliberately still not execution-relevant here
(`allowed-tools`, see "Why not allowed-tools" below).

## Current state

- `pkg/skill/activation.go:48-57` — the context that becomes the block:

```go
type skillActivationContext struct {
    Name          string   `json:"name"`
    RootDir       string   `json:"root_dir"`
    SkillFile     string   `json:"skill_file"`
    Access        string   `json:"access"`
    RelativePaths string   `json:"relative_paths"`
    Directories   []string `json:"directories"`
    Files         []string `json:"files"`
    Truncated     bool     `json:"truncated,omitempty"`
}
```

- `pkg/skill/activation.go:111-132` — `renderSkillActivation`, which builds the
  block; the body is the only part of `SKILL.md` that reaches the model.
- `pkg/skill/activation.go:92-99` — the `mergedSkillEntry` the renderer reads;
  it carries `name`, `description`, `body`, `metadata`, `modelInvocation` but
  **not** `compatibility` or `license`.
- `pkg/skill/skillrt.go:78-89` — `mergedSkillEntry`'s definition (same gap).
- `pkg/skill/skill.go:47-49` — `License`, `Compatibility`, `Metadata` are
  parsed and, for `metadata`, carried; `license`/`compatibility` are dropped at
  the `mergedSkillEntry` boundary.
- Tests that pin the block shape and must keep passing:
  `pkg/run/skills_test.go:397` asserts `<skill>`, `<name>golang-testing</name>`,
  the SKILL.md path and the body are present;
  `pkg/tui/chat_session_test.go:18543` asserts `<skill>` is **absent** from a
  UI surface (do not add the block anywhere else).

### Why not `allowed-tools`

The spec calls `allowed-tools` "a space-separated string of tools that are
pre-approved to run" and marks it **Experimental — support may vary between
agent implementations**. Forebrain parses it
(`pkg/skill/skill.go:50-55,110-116`) and displays it
(`pkg/skill/service.go:102`, `pkg/tui/chat_slash.go:312`), but nothing enforces
it, and this plan does not change that. Reasons, which the executor must not
"fix":

- Enforcing it means *skill content grants itself permission*. Project skills
  arrive with a checkout; the trust gate exists precisely because that content
  is not trusted (`pkg/skill/roots.go:44-60`). Auto-approving tools on the
  strength of the file would hand a malicious skill the user's approval.
- There is no central approval seam to hook: each tool asks on its own
  (`st.ActionHook()` at `pkg/tool/file_tools.go:325`,
  `pkg/tool/shell_tool.go:932`, `pkg/tool/web_tools.go:247`, …), so the change
  would touch six-plus security-sensitive call sites.
- The field is experimental and the spec says support may vary; the small,
  honest surface is to make the model's input complete for the fields that do
  affect execution, and leave permissions to the permission system.

Write that reasoning into the code (a comment on the struct field) and into the
skills guide, so the next reader does not rediscover the gap as a bug. If the
owner later wants enforcement, it is a permissions plan with its own risk
review — not a widening of this one.

## Commands you will need

| Purpose | Command | Expected on success |
| --- | --- | --- |
| Package tests | `CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -count=1` | `ok` (baseline 11.5s) |
| Activation consumers | `CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/tui -count=1` | `ok` for each |
| Format / vet | `gofmt -l pkg/skill` · `CGO_ENABLED=1 go vet -tags fts5 ./pkg/skill` | nothing · exit 0 |

Focused run (outside the table — a `\|` in a table cell is a literal pipe to Go's
`-run` and matches nothing while exiting 0):

```bash
CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -run '^TestLoadActivationCarriesFrontmatterDeclarations$' -count=1 -v | grep -c '^--- PASS'
```
→ prints **1** after step 3.

## Scope

**In scope**:

- `pkg/skill/activation.go`
- `pkg/skill/skillrt.go` (`mergedSkillEntry` gains the two fields)
- `pkg/skill/skill.go` — one comment on `AllowedTools` (`:50-55`), nothing else
- Tests: a new case inside `pkg/skill/skillrt_test.go` (it is `package skill`,
  builds temp skill directories with `writeSkillFileWithFrontmatter` at `:92`
  and calls the package directly); do not add a production or a test file
- In the documentation repository (see the preamble):
  `forebrain-harness.github.io/docs/guide/skills-internals.md` and
  `forebrain-harness.github.io/docs/zh/guide/skills-internals.md` — three
  table cells each (step 4)

**Out of scope**:

- `allowed-tools` behavior of any kind (see above).
- The prompt catalog (`pkg/skill/catalog.go`) — it stays name/description/path;
  `compatibility` on every catalog line would cost tier-1 tokens in every
  session for a field that matters only once the skill is loaded.
- `pkg/run/skills.go` and the `skill` tool contract (the block content is the
  only thing that changes).
- Anything under `pkg/skill/system_assets/`.
- `forebrain-harness.github.io/docs/guide/skills-and-tools.md` (and its `zh`
  mirror) — a 66-line user overview with no frontmatter section; plan 430
  owns it.

## Git workflow

Two repositories, one commit each:

- Main repo: worktree `.worktrees/exec-428-agentskills-activation-fields`, branch
  `exec-428-agentskills-activation-fields`, from HEAD. One or two commits,
  conventional style (`feat(skill): carry compatibility and license into the
  skill load`).
- Documentation repo: inside `forebrain-harness.github.io/` (the main
  checkout's clone — see the preamble), `git -C forebrain-harness.github.io
  checkout -b exec-428-activation-fields` from its current `main`, then one
  commit holding only the two pages, message
  `docs(skills): say what a skill load carries`. Stage by path
  (`git add docs/guide/skills-internals.md docs/zh/guide/skills-internals.md`),
  never with `git add -A`: the clone carries someone else's `docs/config/`
  edits that must stay out of your commit.
- Do not push or merge either.

## Steps

### Step 1: Carry the two fields to the renderer

In `pkg/skill/skillrt.go`, add to `mergedSkillEntry`:

```go
compatibility string
license       string
```

and populate them in `collect()` from `found.Skill.Compatibility` /
`found.Skill.License` (both already parsed at `pkg/skill/skill.go:47-48`).

In `pkg/skill/activation.go`, do the same at the `LoadActivation` construction
site (`:92-99`, from the `sk` it already holds) so the caller that reads a
single file directly gets them too.

**Verify**: `CGO_ENABLED=1 go build -tags fts5 ./pkg/skill` exits 0.

### Step 2: Render them in the context, not as prose

Extend `skillActivationContext` with `omitempty` so a skill that declares
neither field renders byte-identically to today:

```go
// Compatibility is the frontmatter's environment requirements, verbatim. The
// spec's whole purpose for the field is to inform how the instructions are
// executed, which only helps if the model can see it.
Compatibility string   `json:"compatibility,omitempty"`
License       string   `json:"license,omitempty"`
// AllowedTools is the frontmatter's declared tool set, reported and NOT
// enforced: pre-approving tools from skill content would let a skill grant
// itself the user's approval, and the field is experimental in the spec. The
// permission system decides what runs.
AllowedTools []string `json:"allowed_tools,omitempty"`
```

Fill them in `renderSkillActivation`. Leave the `<skill>`/`<name>`/`<path>`/
`<context>`/body structure untouched — the model already reads that shape, and
`pkg/run/skills_test.go:397` pins it.

Do **not** add sentence-level prose to the block. The JSON context is where
machine-readable declarations belong; prose would duplicate the body and cost
tokens on every load.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/skill ./pkg/run -count=1` →
`ok` for both. `pkg/run/skills_test.go:397` must pass unchanged.

### Step 3: Pin the behavior with tests

There is no plain `LoadActivation` test today — the existing coverage reads a
system skill (`pkg/skill/system_test.go:454`, `:498`, `:814`) and the slash path
(`pkg/run/skills_test.go:495`). Add one table-driven test to
`pkg/skill/skillrt_test.go` named `TestLoadActivationCarriesFrontmatterDeclarations`
(it is `package skill`, already builds temp skill directories with
`writeSkillFileWithFrontmatter` at `:92`, see `TestDiscoverFindsSkillsAcrossRoots`
at `:13`): write one `SKILL.md` into a temp dir, call
`LoadActivation(filepath.Join(dir, "SKILL.md"))`, and assert on
`activation.Content`. Do not add a new test file.

- a skill with `compatibility: Requires Python 3.14+ and uv` → the rendered
  content contains `"compatibility":"Requires Python 3.14+ and uv"`;
- a skill with `license: Apache-2.0` → contains `"license":"Apache-2.0"`;
- a skill with `allowed-tools: read_file bash` → contains both tool names under
  `allowed_tools` (as `"allowed_tools":["read_file","bash"]`);
- a skill with none of the three → the JSON between `<context>` and
  `</context>` has exactly the seven keys it had before this plan — decode it
  with `encoding/json` into `map[string]json.RawMessage` and compare the key
  set with `{"name","root_dir","skill_file","access","relative_paths","directories","files"}`
  (a literal whole-string comparison is impossible: the JSON embeds the temp
  dir's absolute paths).

**Verify**: the focused run in "Commands you will need" → **1**; then
`CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -count=1` → `ok`.

### Step 4: Write the decision down where a reader will hit it

- In `pkg/skill/skill.go`, extend the `AllowedTools` comment (`:50-55`):
  declared, shown to the model as `allowed_tools` in the load's `<context>`,
  never enforced, with the one-line reason (see "Why not `allowed-tools`"
  above). Keep the existing sentences about the two spellings.
- In the documentation repository (see the preamble), the frontmatter table of
  `docs/guide/skills-internals.md` (rows at `:60-62`) and its `zh` mirror
  `docs/zh/guide/skills-internals.md` (rows at `:53-55`) is where the three
  fields are described to a contributor. Replace exactly these cells, verbatim:

English (`:60-62`):

```
| `license` | License. Carried verbatim into the `<context>` JSON the `skill` tool returns (key `license`), so the model sees it when it loads the skill. |
| `compatibility` | Environment requirements. Carried verbatim into the load's `<context>` JSON (key `compatibility`) — the field exists to inform how the model runs the skill. |
| `allowed-tools` | Allowed-tools note; both spellings are decoded through a dedicated struct and folded by `normalizeAllowedTools`. Shown in `/skills` and passed to the model as `allowed_tools` in the load's `<context>` — a declaration, never enforced: pre-approving tools from skill content would let a skill grant itself the user's approval, and the spec marks the field experimental. |
```

Chinese (`:53-55`):

```
| `license` | 许可证。原样进入 `skill` 工具返回的 `<context>` JSON（键 `license`），模型加载 skill 时可见。 |
| `compatibility` | 运行环境要求。原样进入加载返回的 `<context>` JSON（键 `compatibility`）——这个字段就是为了让模型知道如何执行该 skill。 |
| `allowed-tools` | 允许使用的工具说明；两种写法都经专门的结构体解码并由 `normalizeAllowedTools` 归一。在 `/skills` 中展示，并作为 `allowed_tools` 进入加载返回的 `<context>`——只是声明，从不强制：按 skill 内容预授权工具等于让 skill 给自己授予用户的批准，且规范把该字段标为实验性。 |
```

Leave every other row alone — plan 430 adds the missing `model-invocation` /
`argument-hint` rows after this lands. Commit per "Git workflow".

**Verify**: `git -C forebrain-harness.github.io diff --stat -- docs/guide docs/zh/guide`
lists exactly the two pages; re-read the three cells against the code you just
wrote (the JSON keys are `license`, `compatibility`, `allowed_tools`).

## Test plan

- Four cases above, all in `pkg/skill`'s existing test files.
- Regression: `pkg/skill`, `pkg/run` (the `skill` tool returns this block),
  `pkg/tui` (it asserts `<skill>` does not leak into card surfaces).

## Done criteria

ALL must hold:

- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/skill ./pkg/run ./pkg/tui -count=1` exits 0
- [ ] `gofmt -l pkg/skill` prints nothing; `CGO_ENABLED=1 go vet -tags fts5 ./pkg/skill` exits 0
- [ ] `grep -c 'Compatibility' pkg/skill/activation.go` ≥ 2 (struct field + fill)
- [ ] `grep -c 'AllowedTools' pkg/skill/activation.go` ≥ 1
- [ ] `grep -c 'func TestLoadActivationCarriesFrontmatterDeclarations' pkg/skill/skillrt_test.go` = 1
- [ ] No change to `pkg/skill/catalog.go` (`git diff --stat` does not list it)
- [ ] Main repo: `git status --porcelain -- pkg/skill pkg/run` lists only
      `activation.go`, `skillrt.go`, `skill.go`, `skillrt_test.go`
- [ ] Documentation repo: `git -C forebrain-harness.github.io show --stat HEAD`
      lists exactly `docs/guide/skills-internals.md` and
      `docs/zh/guide/skills-internals.md`; `git -C forebrain-harness.github.io grep -n 'allowed_tools' -- docs/guide/skills-internals.md docs/zh/guide/skills-internals.md`
      prints one line per file
- [ ] `plans/README.md` row for 428 updated

## STOP conditions

Stop and report back (do not improvise) if:

- `mergedSkillEntry` no longer matches the excerpt (another plan landed in it).
- A `pkg/run` or `pkg/tui` test fails because the block changed in a way the
  model-visible contract depended on (for example an exact-string golden).
  Report the golden rather than editing the assertion to match.
- You are about to add `compatibility` to the prompt catalog or to the
  `<name>` prose: that is out of scope and costs tier-1 tokens.

## Maintenance notes

- When the spec adds an optional field that affects execution, it goes in the
  JSON context and nowhere else.
- The `skill` tool result is the model's only view of a loaded skill; if a
  future change strips the `<context>` element, `compatibility` disappears with
  it. `pkg/run/skills_test.go` pins the shape.
- A reviewer should scrutinize: the omitempty guarantee (a skill declaring none
  of the three renders exactly as before) and that `allowed-tools` stays a
  declaration.
- Deferred: enforcing `allowed-tools`. It needs a permissions design (which
  tools, for how long, how it interacts with deny rules and the sandbox) and
  owner sign-off; see the reasoning above.