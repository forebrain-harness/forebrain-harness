# Plan 430: The skills guide describes what the code actually does

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan in
> `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Two repositories.** The pages this plan corrects live in the documentation
> site, which is **its own repository**: `forebrain-harness.github.io/` at the
> main checkout's root is a clone of
> `github.com/forebrain-harness/forebrain-harness.github.io`, ignored by the
> main repo (`.gitignore:66`, "The documentation site is its own repository").
> **Your main-repo worktree has no copy of it** — none of `.worktrees/*` does —
> so the page edits happen in the main checkout's clone, on a branch of that
> repository, and the main repo's `git status` can neither see nor verify them.
> At review time (2026-12-02) the clone was at `b204d3d` on `main` and carried
> someone else's uncommitted edits to `docs/config/agents-and-models.md` and
> `docs/zh/config/agents-and-models.md`: not yours — never stage, edit, stash
> or revert them.
>
> **Drift check (run first)**, once per repository:
>
> ```bash
> # Main repo (the two comment edits): both must be empty.
> git diff --stat 403e2c7e -- pkg/skill/roots.go pkg/run/runner.go
> git status --porcelain -- pkg/skill/roots.go pkg/run/runner.go
> # Documentation repo (the four pages): must be empty.
> git -C forebrain-harness.github.io status --porcelain -- docs/guide/skills-internals.md docs/zh/guide/skills-internals.md docs/guide/skills-and-tools.md docs/zh/guide/skills-and-tools.md
> ```
>
> A main-repo `git diff` over `forebrain-harness.github.io/…` is always empty
> (the path is ignored) — that is why it is not the check. Content mismatch
> against the excerpts below is a STOP condition; moved line numbers are not.
> HEAD may be ahead of `403e2c7e` (the tree was at `375529c8` when this plan was
> written); only a change in the in-scope paths matters, and there was none.

## Status

- **Priority**: P3
- **Effort**: S
- **Risk**: LOW
- **Depends on**: plans/426, 427 and 428 (this page must describe the behavior
  they leave behind; writing it earlier produces a second lie). 428 already
  rewrote the `license`/`compatibility`/`allowed-tools` cells of the
  frontmatter table — do not touch those three cells.
- **Category**: docs
- **Planned at**: commit `403e2c7e`, 2026-12-02 (documentation repo: `b204d3d`)
- **Executed**: 2026-12-02 — 主仓 worktree `.worktrees/exec-430-skills-internals-docs`,
  branch `exec-430-skills-internals-docs`, commit `a061eb46`, 基于 429（`02c3ac7e`）；
  文档仓 branch `exec-430-skills-internals-docs`（从 `exec-428-activation-fields` 起），commit `7fd0a2c`.
- **Verdict**: **APPROVE**. 评审亲自复跑：三条 `git grep` 闸门全 0；`argument-hint` 每页 1；
  两个 `skills-and-tools` 页均列出 `~/.claude/skills`；`grep -n deferred` 为空；
  `gofmt -l pkg/skill pkg/run` 空、`go build ./pkg/skill ./pkg/run` 退出 0；
  主仓 diff 仅 `roots.go`/`runner.go`；文档仓 `show --stat` 恰为四页，标题序列未变（diff 中 0 条 `^[+-]#`），
  他人 `docs/config/` 两个脏文件原样保留。重钉的每个 `file:line` 逐一用 `sed`/`grep` 复核解析到其所命名符号。
- **Deviations**: 执行者超出计划字面清单，额外重钉了 15 处早已漂移的 `file:line`（含
  `skill_catalog.go:490-512`/`:514-525`、`skillrt.go` collect/disabled/dedup/ordering、
  `engine.go:1002-1005`、`instruction.go:340-352`、`seed.go:19-26`、`skills.go:582-584` 等）——
  计划的 Test plan 要求「页内每个 file:line 都能解析」，且 STOP 条款允许按符号重钉，故判为服务计划意图、
  在 in-scope 页面内的改动；每条均已核验。计划自设的 `.claude/skills` `grep -c` = 1 与其自身替换文本
  （该串出现在第 1、4 行）矛盾，实测每页 2，意图成立。

## Why this matters

`skills-internals.md` is the page a contributor reads before changing anything
about skills — it is the only prose description of the load path. Right now it
describes a program that does not exist, in ways that would send a reader to
the wrong file or the wrong function:

- it says **"skill bodies never enter the prompt — the model reads `SKILL.md`
  on demand with its file tools"** — in **six** places, not one: English
  `:19-21` (Core Conclusion 4), `:170-174` (the "How to use skills" bullet) and
  `:181-183` (the "key property" paragraph); Chinese `:12`, `:119` and `:122`
  (the same three). The primary path is the `skill` tool
  (`pkg/run/skills.go:171-238`), which returns the whole body as a tool result;
  file tools remain how bundled resources are read.
- it quotes `wrapSkillCatalogLLM(llmClient, skillRoots, r.workspaceRoot(),
  r.SessionStore, r.skillOfferGuidance)` (en `:148-154`, zh `:102-108`). The real
  call takes four arguments, at `pkg/run/runner.go:975` (`skillRoots` at `:972`).
- it points at `pkg/tool/loaded_skills.go` (en `:220`, `:230`, `:234`, `:274`;
  zh `:145`, `:148`, `:149`, `:173`). That file does not exist; the
  loaded-skill catalog is `pkg/tool/skill_catalog.go` (`LoadedSkillWriteTarget`
  write-refusal repair at the call `:419` and the function `:486-509`,
  `LoadedSkillShellAccessReason` at `:510-520`).
- every `pkg/run/runner.go:NNNN` reference is stale by roughly a hundred lines
  (`:966`, `:966-970`, `:1212-1230`, `:1227-1230` in en `:72`, `:148`, `:209`,
  `:258`; zh `:60`, `:102`, `:134`): the symbols now sit at `:972` (`skillRoots :=`),
  `:975` (`wrapSkillCatalogLLM(`), `:1315-1318` (`.Discover()`), `:1327-1335`
  (the `loadedSkills` build) and `:1340` (`r.tools.ReplaceLoadedSkillCatalog`).
- the frontmatter table (en `:56-66`, zh `:45-60`) omits `model-invocation` and
  `argument-hint`, i.e. the two flags that decide whether the model may load a
  skill and what its slash command advertises.

Two more stale statements live outside that page:

- the comment on `userSkillDirs` (`pkg/skill/roots.go:28-42`) says the
  cross-tool user directories are "deferred until the model looks for them".
  They are not: `skillLayers` appends `UserSkillRoots()` unconditionally
  (`pkg/skill/origin.go:90-92`), so `~/.agents/skills`, `~/.claude/skills` and
  `~/.codex/skills` are scanned and described like every other layer. The same
  sentence sits over the `Discover()` call in `pkg/run/runner.go:1308-1311`
  ("user, ~/.agents, and system roots are listed too but deferred").
- the user overview `skills-and-tools.md` says forebrain "loads skills from
  five roots" and lists one cross-tool root (en `:20-29`, zh `:17-26`). The
  layer table has four project-level directories for a trusted project
  (`.forebrain`, `.agents`, `.claude`, `.codex` — `projectSkillDirs`,
  `pkg/skill/roots.go:21-25`) and three cross-tool user directories
  (`userSkillDirs`, `:36-40`). A reader with a skill in `~/.claude/skills`
  concludes, wrongly, that it is not loaded.

Nothing here changes behavior. It makes the pages usable again.

## Current state

- Documentation repo pages (all under `forebrain-harness.github.io/`):
  `docs/guide/skills-internals.md` (English, 275 lines) and
  `docs/zh/guide/skills-internals.md` (Chinese mirror, 174 lines) — kept in the
  same structure; every heading in one has a counterpart in the other.
  `docs/guide/skills-and-tools.md` (66 lines) and `docs/zh/guide/skills-and-tools.md`
  (60 lines) — the user overview; only their roots table changes.
- The page's own claims to check against the code, and where the code lives:

| Claim in the page | Truth on `403e2c7e` |
| --- | --- |
| body never enters the prompt; the model reads SKILL.md with file tools (six places) | the `skill` tool returns the body — `pkg/run/skills.go:171-238`, block shape `pkg/skill/activation.go:111-132` |
| catalog frozen once per session | true — `pkg/run/skills.go:100-122` |
| `wrapSkillCatalogLLM(..., r.skillOfferGuidance)` | 4 args — `pkg/run/runner.go:975` |
| `pkg/tool/loaded_skills.go` | `pkg/tool/skill_catalog.go` |
| `runner.go:966 / :966-970 / :1212-1230 / :1227-1230` | `:972` / `:975` / `:1315-1340` / `:1340` |
| frontmatter table: name/description/license/compatibility/metadata/allowed-tools/slash-command | also `model-invocation` (`pkg/skill/skill.go:71`) and `argument-hint` (`:76`); after plan 426 also `user-invocable`/`disable-model-invocation` aliases |
| cross-tool user dirs deferred | scanned like any layer — `pkg/skill/origin.go:77-97` |
| "five roots", one cross-tool root (user page) | five layers; four project dirs + three cross-tool dirs — `pkg/skill/roots.go:21-25`, `:36-40` |

- Voice and structure to match: the English page is written as "Core
  Conclusion → load paths → discovery → how it reaches the LLM → source index",
  with `file:line` references in backticks and a mermaid diagram at the top. Do
  not restructure it; correct it.

## Commands you will need

| Purpose | Command | Expected on success |
| --- | --- | --- |
| Stale symbols (tracked files only) | `git -C forebrain-harness.github.io grep -n 'skillOfferGuidance\|loaded_skills\.go' -- docs` | 10 lines before step 1 (8 + 2), **no output** after |
| Stale claims | `git -C forebrain-harness.github.io grep -n 'never enter\|不进 prompt\|不进入 prompt' -- docs/guide/skills-internals.md docs/zh/guide/skills-internals.md` | 4 lines before step 1, **no output** after |
| Stale line refs | `git -C forebrain-harness.github.io grep -n 'runner.go:966\|runner.go:1212\|runner.go:1227' -- docs` | **no output** after step 1 |
| Source exists | `ls pkg/tool/skill_catalog.go pkg/run/skills.go` | both listed |
| Comment edits compile | `CGO_ENABLED=1 go build -tags fts5 ./pkg/skill ./pkg/run` | exit 0 |
| Format | `gofmt -l pkg/skill pkg/run` | nothing |

`git -C … grep` searches tracked files only. A plain `grep -rn` over the same
tree also hits the VitePress build output under
`forebrain-harness.github.io/docs/.vitepress/dist/` (present on a developer
machine, ignored by that repo) and would never reach zero.

## Scope

**In scope** — main repo (comments only, no code):

- `pkg/skill/roots.go` (the `userSkillDirs` doc comment, `:28-42`)
- `pkg/run/runner.go` (the comment above `.Discover()`, `:1308-1311`)

**In scope** — documentation repo (`forebrain-harness.github.io/`, its own
history):

- `docs/guide/skills-internals.md`
- `docs/zh/guide/skills-internals.md`
- `docs/guide/skills-and-tools.md` (roots table and its lead-in sentence only)
- `docs/zh/guide/skills-and-tools.md` (same)

**Out of scope**:

- `forebrain-harness.github.io/docs/config/hooks-and-skill-extensions.md` —
  untouched by this audit.
- Any behavior change, and any edit under `pkg/skill/system_assets/**`.
- The `.vitepress/dist/` build output — regenerated by the site build, never
  edited.

## Git workflow

Two repositories, one commit each:

- Main repo: worktree `.worktrees/exec-430-skills-internals-docs`, branch
  `exec-430-skills-internals-docs`, from HEAD. One commit:
  `docs(skills): say what the skill roots actually do`.
- Documentation repo: in the main checkout's clone,
  `git -C forebrain-harness.github.io checkout -b exec-430-skills-internals-docs`
  from its current `main`, then one commit holding only the four pages
  (`git add` by path, never `git add -A` — the clone carries someone else's
  `docs/config/` edits), message `docs(skills): describe the skill load path the code has`.
- Do not push or merge either.

## Steps

### Step 1: Correct the load-path claims, in both languages

Every replacement below is verbatim; re-read each against the code before
moving on — every `file:line` you write must resolve (`sed -n '<start>,<end>p' <file>`)
and a symbol you name must exist (`grep -n 'func <Name>' <file>`). Line
numbers in the page are the ones on `b204d3d`.

**English, `docs/guide/skills-internals.md`:**

- `:19-21` (Core Conclusion 4) →
  ```
  4. Skill bodies reach the model through the `skill` tool, not the prompt: the
     catalog lists name, description and path, the model loads a skill by calling
     `skill`, and the tool returns the whole body in a `<skill>` block. An
     explicit slash-command activation inlines the same block ahead of the turn.
  ```
- `:72` — `pkg/run/runner.go:966` → `pkg/run/runner.go:972`.
- `:148` — `At `pkg/run/runner.go:966-970`, the LLM client is wrapped:` →
  `At `pkg/run/runner.go:972-975`, the LLM client is wrapped:`; and in the
  code block `:150-154` the call becomes
  `llmClient = wrapSkillCatalogLLM(llmClient, skillRoots, r.workspaceRoot(), r.SessionStore)`
  (drop the fifth argument; keep the `skillRoots := …` line above it).
- `:170-174` (the "How to use skills" bullet) →
  ```
  - `### How to use skills` — the progressive-disclosure protocol: decide from
    the description whether a skill applies, then **load it with the `skill`
    tool**, which returns the full instructions plus the bundled-file paths;
    resolve relative paths against the skill's own directory and read
    `scripts/`, `assets/`, and `references/` with the file tools as needed. The
    catalog tells the model not to carry a skill into later turns unless it
    matches again there (`catalogUsage`, `pkg/skill/catalog.go:32-36`);
  ```
- `:181-183` (the "key property" paragraph) →
  ```
  The key property: **the catalog carries only name, description, and path; the
  body arrives only when the model loads the skill through the `skill` tool.**
  That keeps the cached prefix byte-identical and the tool array stable for the
  session's whole life — one `skill` tool, registered unconditionally
  (`pkg/run/skills.go:159-166`).
  ```
- `:209` — `pkg/run/runner.go:1212-1230` → `pkg/run/runner.go:1315-1340`;
  `:258` — `pkg/run/runner.go:1227-1230` → `pkg/run/runner.go:1340`
  (`ReplaceLoadedSkillCatalog`; confirm with `grep -n 'ReplaceLoadedSkillCatalog' pkg/run/runner.go`).
- `:220`, `:230`, `:234`, `:274` — `pkg/tool/loaded_skills.go` →
  `pkg/tool/skill_catalog.go` everywhere, including the source-location table;
  `:319-341` → `:486-509` (`LoadedSkillWriteTarget`) and `:343-354` →
  `:510-520` (`LoadedSkillShellAccessReason`).

**Chinese, `docs/zh/guide/skills-internals.md`:**

- `:12` →
  ```
  4. skill 正文只经 `skill` 工具到达模型：catalog 只列名称、描述和路径，模型调用 `skill` 加载，工具把完整正文放进 `<skill>` 块返回；用户显式通过斜杠命令调用时，同一块被内联注入到本轮用户消息之前。
  ```
- `:60` — `pkg/run/runner.go:966` → `pkg/run/runner.go:972`.
- `:102` — `在 `pkg/run/runner.go:966-970`` → `在 `pkg/run/runner.go:972-975``;
  the code block `:104-108` gets the same four-argument call.
- `:119` →
  ```
  - `### How to use skills`：一段 progressive disclosure 协议，要求模型先根据描述判断 skill 是否适用，然后**用 `skill` 工具加载它**——工具返回完整指令和随附文件的路径；相对路径相对 skill 自己的目录解析，`scripts/`、`assets/`、`references/` 按需用文件工具读取。catalog 要求模型不要把 skill 带入后续轮次，除非那里再次匹配（`catalogUsage`，`pkg/skill/catalog.go:32-36`）；
  ```
- `:122` →
  ```
  关键点：**catalog 只包含「名称 + 描述 + 路径」；正文只在模型通过 `skill` 工具加载时到达**。这让缓存前缀逐字节不变、工具数组在整个会话生命周期内保持固定——一个 `skill` 工具，无条件注册（`pkg/run/skills.go:159-166`）。
  ```
- `:134` — `pkg/run/runner.go:1212-1230` → `pkg/run/runner.go:1315-1340`.
- `:145`, `:148`, `:149`, `:173` — the file rename and the two function line
  references, exactly as in English.

**User overview, `docs/guide/skills-and-tools.md` `:20-29` and
`docs/zh/guide/skills-and-tools.md` `:17-26`** — the lead-in and the table:

English:
```
Forebrain Harness loads skills from five layers, in priority order — a
same-name skill in a higher layer shadows the lower one:

| Priority | Root |
| --- | --- |
| 1 | `<project>/.forebrain/skills`, `<project>/.agents/skills`, `<project>/.claude/skills`, `<project>/.codex/skills` (trusted projects only) |
| 2 | `$FOREBRAIN_HOME/workspace/skills` |
| 3 | `$FOREBRAIN_HOME/skills` |
| 4 | `~/.agents/skills`, `~/.claude/skills`, `~/.codex/skills` |
| 5 | `$FOREBRAIN_HOME/skills/.system` |
```

Chinese (`:17-18` lead-in, then the table):
```
Forebrain Harness 按优先级从五个层加载 skill——更高优先级层里的同名
skill 遮蔽低优先级的：

| 优先级 | 根 |
| --- | --- |
| 1 | `<项目>/.forebrain/skills`、`<项目>/.agents/skills`、`<项目>/.claude/skills`、`<项目>/.codex/skills`（仅受信任的项目） |
| 2 | `$FOREBRAIN_HOME/workspace/skills` |
| 3 | `$FOREBRAIN_HOME/skills` |
| 4 | `~/.agents/skills`、`~/.claude/skills`、`~/.codex/skills` |
| 5 | `$FOREBRAIN_HOME/skills/.system` |
```

The paragraph after each table ("In practice: put a skill in
`.forebrain/skills/` at your project root…") stays as it is.

**Verify**: the three `git -C … grep` commands in "Commands you will need"
return no output; `grep -c '^## '` is unchanged on every page (no heading was
added or removed).

### Step 2: Complete the frontmatter table

Add the missing rows to both languages' tables (en `:56-66`, zh `:45-60`),
after the `slash-command` row; leave the `license`, `compatibility` and
`allowed-tools` cells alone — plan 428 wrote them:

| Field | Meaning |
| --- | --- |
| `model-invocation` | `*bool`, default `true` — whether the model may load this skill on its own initiative; `false` hides the catalog entry and keeps the slash command. The ecosystem spelling `disable-model-invocation` is accepted with the opposite polarity (plan 426). |
| `argument-hint` | What the skill's slash command takes; shown dimmed after the command while the argument is empty. |
| `user-invocable` | Ecosystem spelling of `slash-command` (plan 426). |

Chinese cells, verbatim:

| 字段 | 说明 |
| --- | --- |
| `model-invocation` | `*bool`，缺省为 `true`，表示模型可以自行加载该 skill；设为 `false` 则隐藏目录条目、保留斜杠命令。生态拼写 `disable-model-invocation` 被接受，极性相反（计划 426）。 |
| `argument-hint` | 斜杠命令接收的参数提示；参数为空时以暗色显示在命令之后。 |
| `user-invocable` | `slash-command` 的生态拼写（计划 426）。 |

Also fix the table's lead-in: `pkg/skill/skill.go:45-61` (en `:56`, zh `:47`)
→ `pkg/skill/skill.go:43-78` (the struct).

**Verify**: the table has one row per key that appears in the parser struct —
cross-check with `grep -n 'yaml:"' pkg/skill/skill.go`; every key there is
either in the table or explicitly marked internal (`RootPath`, `AllowedTools`,
`Body` carry `yaml:"-"` and are described in the `allowed-tools` row and the
body paragraph).

### Step 3: Fix the two stale "deferred" comments

- `pkg/skill/roots.go:28-42`: the `userSkillDirs` doc comment says the
  directories are "deferred until the model looks for them". Replace the
  paragraph from "Unlike the project dirs these are shared across agents" to
  "Promote the ones worth having up front per skill from /skills." with:

  ```go
  // Unlike the project dirs these are shared across agents: they are a layer
  // of their own (skillLayers, OriginCrossTool) and are scanned with the rest,
  // so a skill installed for another agent's tool names loads here too. They
  // rank below $FOREBRAIN_HOME/skills and above the built-in .system layer,
  // which is what keeps a same-named personal skill in charge. Either default
  // can be overridden per skill from /skills.
  ```

- `pkg/run/runner.go:1308-1311`: replace the two lines
  `// listed in the catalog; user, ~/.agents, and system roots are listed too but`
  `// deferred. Either default can be overridden per skill from /skills.` with

  ```go
  // listed in the catalog; the user, ~/.agents, ~/.claude, ~/.codex and system
  // roots are listed too, as layers of their own. Either default can be
  // overridden per skill from /skills.
  ```

**Verify**: `gofmt -l pkg/skill pkg/run` prints nothing,
`CGO_ENABLED=1 go build -tags fts5 ./pkg/skill ./pkg/run` exits 0, and
`grep -n 'deferred' pkg/skill/roots.go pkg/run/runner.go` prints nothing.

## Test plan

Documentation has no unit test. The proof is:

- every `file:line` in the pages resolves to the code it names (re-check by
  reading each span; the four `git -C … grep` gates in "Commands you will
  need" are the mechanical half);
- the two language versions keep the same heading sequence
  (`grep -n '^## ' <page>` compared side by side — unchanged from before);
- `CGO_ENABLED=1 go build -tags fts5 ./pkg/skill ./pkg/run` still exits 0.

## Done criteria

ALL must hold:

- [ ] `git -C forebrain-harness.github.io grep -n 'loaded_skills\.go\|skillOfferGuidance' -- docs` returns nothing
- [ ] `git -C forebrain-harness.github.io grep -n 'never enter\|不进 prompt\|不进入 prompt' -- docs/guide/skills-internals.md docs/zh/guide/skills-internals.md` returns nothing
- [ ] `git -C forebrain-harness.github.io grep -n 'runner.go:966\|runner.go:1212\|runner.go:1227' -- docs` returns nothing
- [ ] Both `skills-internals` pages list `model-invocation`, `argument-hint` and `user-invocable` in the frontmatter table (`git -C forebrain-harness.github.io grep -c 'argument-hint' -- docs/guide/skills-internals.md docs/zh/guide/skills-internals.md` prints `1` per file)
- [ ] Both `skills-and-tools` pages list `~/.claude/skills` (`git -C forebrain-harness.github.io grep -c '\.claude/skills' -- docs/guide/skills-and-tools.md docs/zh/guide/skills-and-tools.md` prints `1` per file)
- [ ] `grep -n 'deferred' pkg/skill/roots.go pkg/run/runner.go` returns nothing
- [ ] `gofmt -l pkg/skill pkg/run` prints nothing; `CGO_ENABLED=1 go build -tags fts5 ./pkg/skill ./pkg/run` exits 0
- [ ] Main repo: `git status --porcelain -- pkg/skill pkg/run` lists only `pkg/skill/roots.go` and `pkg/run/runner.go`
- [ ] Documentation repo: `git -C forebrain-harness.github.io show --stat HEAD` lists exactly the four pages; `git -C forebrain-harness.github.io status --porcelain -- docs/config docs/zh/config` still shows the two ` M` files that were there before you started (untouched)
- [ ] `plans/README.md` row for 430 updated

## STOP conditions

Stop and report back (do not improvise) if:

- Plans 426/427/428 have not landed: do steps 1 and 3 only for statements that
  are true of the code in front of you, and say in your report which rows you
  left out. Do not document behavior that does not exist yet.
- A `file:line` in the page points at a file that has moved: report the drift
  and stop rather than inventing a location — a wrong pointer is the failure
  this plan exists to remove. (Re-pinning the `runner.go` references by symbol,
  as step 1 does, is the one exception: the symbol names are given.)
- The Chinese mirror has diverged structurally from the English page (different
  headings): report which, do not silently rewrite one to match the other.
- The documentation clone is not at `main`, or its two `docs/config/…agents-and-models.md`
  files are no longer dirty or have been committed by someone else: stop, the
  coordination facts in the preamble no longer hold.
- The documentation clone is missing from the main checkout: stop — do not
  clone it yourself and do not recreate pages from memory.

## Maintenance notes

- These pages are hand-written, not generated: nothing fails when they drift,
  which is why they did. When you change the load path,
  `git -C forebrain-harness.github.io grep -n 'pkg/run/skills.go' -- docs` finds
  the pages that mention it; re-pin line references by symbol, never by memory.
- A reviewer should scrutinize the three load-path passages most closely: they
  are the ones a contributor reads to decide where to add code, and they were
  wrong in a way that hid the `skill` tool entirely. The "not carry across
  turns" sentence is a protocol instruction from `catalogUsage`, not a claim
  about context loss — plan 429 keeps a loaded skill's instructions across a
  compaction without changing that instruction.
- Deferred: the gateway API's skill DTOs and the web `/skills` panel are not
  documented on these pages at all; that is a different page, not this one.
