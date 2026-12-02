# Plan 426: Read the frontmatter other Agent Skills clients write

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan in
> `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**:
> `git diff --stat 403e2c7e -- pkg/skill/skill.go pkg/skill/skill_test.go` and
> `git status --porcelain -- pkg/skill`. Both must be empty. The working tree
> carries unrelated parallel WIP (frontend/editors); it is not yours and not a
> reason to stop. Content mismatch in the two in-scope files against the
> "Current state" excerpts below IS a STOP condition; moved line numbers alone
> are not.
>
> HEAD may be ahead of `403e2c7e` (parallel work lands in other packages; the
> tree was at `375529c8` when this plan was written). Only a change in the
> in-scope paths matters, and there was none.

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none (427 waits for this one so the frontmatter key set is
  final before it validates keys). 428 also edits `pkg/skill/skill.go` — a
  comment on `AllowedTools` at `:50-55`, far from the two regions below — plus
  `skill_test.go`/`skillrt_test.go`; land 426 first and 428 rebases, the regions
  do not overlap.
- **Category**: correctness (interoperability)
- **Planned at**: commit `403e2c7e`, 2026-12-02
- **Executed**: 2026-12-02 — worktree `.worktrees/exec-426-agentskills-frontmatter-interop`,
  branch `exec-426-agentskills-frontmatter-interop`, commits `0c4c7be8`/`d833e8b1`/`ac5dac36`,
  rebased onto `02d773a0`（425 落地后）.
- **Verdict**: **APPROVE**. 评审亲自复跑：`./pkg/skill` `./pkg/run` `./pkg/turn` `./pkg/tool`
  `./pkg/migrate` `./pkg/gateway` 全 ok；`TestParse` 13 PASS / 0 `no tests to run`；
  扫描用例 1 PASS；`gofmt` 空、`vet` 退出 0；`pkg/architecture` `--- FAIL` = 4（四个既有名）；
  `-count=3` 全绿；`git diff --name-only 02d773a0..HEAD` 仅 in-scope 三文件。
- **Deviations**: 计划自设的 `grep -c resolveFlagAliases` = 2 不成立——Go doc 注释以函数名开头，
  实测 3（调用/注释/定义）；`git status --porcelain -- pkg/skill` 在分步提交后自然为空，
  等价度量是 `git diff --name-only`。执行者另报告一次并行负载下的 `pkg/skill` 瞬时 FAIL，
  7 次复跑 + `-count=3` 均未复现，未改任何既有断言。

## Why this matters

The Agent Skills format is an open standard implemented by Claude Code, Codex,
Cursor, Copilot, Gemini CLI and others, and `SKILL.md` files are written by
those clients. Forebrain already discovers their directories
(`.agents/skills`, `.claude/skills`, `.codex/skills`, `~/.claude/skills`, …), so
a user reasonably expects an installed third-party skill to work.

Two ways it silently does not, both reproduced on commit `403e2c7e`:

1. **An unquoted value containing `: ` is a parse failure.** The official client
   guide calls this "the most common issue" in skills authored for other
   clients (`https://agentskills.io/client-implementation/adding-skills-support.md`,
   "Handling malformed YAML"), and asks clients to retry with the value quoted
   or converted to a block scalar. Forebrain's first `yaml.Unmarshal` fails and
   the skill is dropped with no trace — not listed, not loadable, not logged.
2. **The ecosystem's control keys are ignored.** A skill written for Claude Code
   that says `disable-model-invocation: true` (keep this skill out of the
   model's own reach; the user invokes it) parses fine here and the flag does
   nothing — the opposite of what its author declared. Forebrain spelled the
   same concept `model-invocation: false` (and `user-invocable` as
   `slash-command`); plan 356 already converged the *memory consolidation
   template* onto the forebrain spelling, so this plan is the input side of the
   same convergence: read both spellings, keep one meaning.

## Current state

- `pkg/skill/skill.go` — the one parser for `SKILL.md`; `Parse` at `:84`,
  frontmatter struct `Skill` at `:43-78`.
- `pkg/skill/skill_test.go` — parser tests, including the two `allowed-tools`
  spellings at `:79-100`.
- `pkg/skill/discover.go:92-95` — the scan that drops a skill when `Parse`
  returns an error (this plan does not change that line; plan 427 adds the
  diagnostic).

The current decode, `pkg/skill/skill.go:106-118`:

```go
var skill Skill
if err := yaml.Unmarshal([]byte(yamlPart), &skill); err != nil {
    return nil, err
}
var allowedTools struct {
    Tools any `yaml:"allowed-tools"`
}
if err := yaml.Unmarshal([]byte(yamlPart), &allowedTools); err != nil {
    return nil, err
}
skill.AllowedTools = normalizeAllowedTools(allowedTools.Tools)
```

The two flags that must accept the ecosystem spelling,
`pkg/skill/skill.go:56-76`:

```go
// SlashCommand controls whether this skill is also surfaced as its own
// auto-derived slash command. Nil (the frontmatter key absent) means yes, ...
SlashCommand *bool `yaml:"slash-command,omitempty"`
// ModelInvocation controls whether the model may load this skill on its own
// initiative. Nil (the frontmatter key absent) means yes, ...
ModelInvocation *bool `yaml:"model-invocation,omitempty"`
```

Fixture that reproduces defect 1 (this is exactly the guide's example):

```markdown
---
name: pdf-processing
description: Use this skill when: the user asks about PDFs
---
body
```

Measured on `403e2c7e` with a `-overlay` probe into package `skill`:
`scanSkillRoots([root])` returns **0** skills for that file (the file is not a
skill, not an error, and nothing is logged). The `description` is legal YAML
only once quoted or folded; every other field of that file is fine.

Re-verified by the 2026-12-02 review with a `-overlay` probe (production file
replaced, no source touched): the baseline scan returns 0 and `Parse` returns
`yaml: line 3: mapping values are not allowed in this context`; with the Step 1
+ Step 2 code below applied, `./pkg/skill` is `ok` (11.4s) and
`./pkg/run ./pkg/turn ./pkg/tool ./pkg/migrate` are `ok` with every existing
test green. yaml.v2 facts the tests below rely on, measured the same way:

- a top-level unquoted `key: a: b` is a parse error; after the repair
  (`key: >-\n  a: b`) the same document decodes;
- a *nested* unquoted `metadata:\n  note: a: b` is a parse error on its own
  (line 5) and the repair never touches indented lines, so it stays one;
- an indented line directly after a repaired line is folded into the same
  value (plain-scalar continuation) — it can never swallow a top-level key.

Repo conventions that apply:

- Errors are package-level sentinels in `pkg/skill/errors.go`; a new failure
  mode gets a named error there, not an inline `fmt.Errorf`.
- Pointer-with-nil-default flags are the established shape for "absent means
  the permissive answer, and the restrictive answer must never be a zero
  value" — see the comment at `pkg/skill/skill.go:56-76` and its use at
  `pkg/skill/activation.go:80-91`.
- Test style: `pkg/skill/skill_test.go` writes a `SKILL.md` body inline and
  asserts on the parsed struct; follow `TestParse_AllowedToolsListSpelling`
  (`pkg/skill/skill_test.go:84`, preceded by the comment that explains why both
  spellings must parse).

## Commands you will need

| Purpose | Command | Expected on success |
| --- | --- | --- |
| Package tests | `CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -count=1` | `ok` (baseline: 11.5s) |
| Consumer packages | `CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/turn ./pkg/tool ./pkg/migrate ./pkg/architecture -count=1` | `ok` for each |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/skill` | exit 0 |

Focused runs go in a code block, never in a table cell: a `|` inside a GFM
table must be escaped as `\|`, and Go's `-run` would then read `\|` as a
literal pipe, match **zero** tests and still exit 0 (`ok … [no tests to run]`
— measured: 0 `=== RUN` against 12 with the bare pipe). Copy these exactly:

```bash
# Parser tests. Expected `--- PASS: TestParse` count: 9 on the untouched tree,
# 10 after Step 1, 13 after Step 2; "no tests to run" must be 0.
CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -run 'TestParse' -count=1 -v > /tmp/skill-parse.log 2>&1
grep -c '^--- PASS: TestParse' /tmp/skill-parse.log; grep -c 'no tests to run' /tmp/skill-parse.log

# Scan-through test (Step 3). Expected exactly 1 PASS, named as in Step 3.
CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -run '^TestDiscoveryRepairsAnUnquotedColonDescription$' -count=1 -v | grep -E '^(--- |ok|FAIL)'
```

`pkg/architecture` has exactly four failing **tests** on the untouched tree
(run 2026-12-02 on `375529c8`): `TestPackageShape` (36 packages, maximum 35),
`TestEveryPackageHasDocGo`, `TestPackagesStayUnderThirtyProductionFiles`
(`pkg/gateway` has 36, maximum 34) and `TestTestFilesCorrespondToProductionFiles`
(its items are `pkg/gateway/login_lock_test.go`, `serve_core_test.go`,
`pkg/lsp/jsonrpc_limit_test.go`, `pkg/tui/deliverables_outcome_test.go`). The
gate is: `--- FAIL` lines = exactly those four names, no fifth. If a package
you touch fails in a file you did not change, stop and report rather than
fixing it.

## Scope

**In scope** (the only files you may modify):

- `pkg/skill/skill.go`
- `pkg/skill/skill_test.go`
- `pkg/skill/errors.go` (only if you add a sentinel; prefer not to)

**Out of scope** (do NOT touch, even though they look related):

- `pkg/skill/discover.go` — the scan's skip path and its (missing) diagnostics
  are plan 427's. Do not add logging here.
- `pkg/skill/service.go`, `pkg/skill/install_source.go` — spec validation of
  authored/installed skills is plan 427.
- `pkg/skill/activation.go` — surfacing `compatibility` to the model is plan
  428.
- Any file under `pkg/skill/system_assets/**` — editing an embedded asset
  forces a full re-extraction of every system skill, and the embedded copies
  are upstream content.
- `pkg/migrate` — it reads other agents' on-disk skills with its own importer;
  the parser you are changing is not on that path.

## Git workflow

- Worktree: `.worktrees/exec-426-agentskills-frontmatter-interop`, branch
  `exec-426-agentskills-frontmatter-interop`, created from HEAD by the dispatch.
- One commit per step, message style from `git log` (conventional commits,
  e.g. `fix(skill): read the frontmatter other clients write`).
- Do NOT push, do NOT merge into the user's branch.

## Steps

### Step 1: Accept the ecosystem spellings of the two control keys

In `pkg/skill/skill.go`, extend the `Skill` struct with the alias fields, and
resolve them into the existing pointers so every consumer keeps reading one
field:

```go
// SlashCommand ... (keep the existing doc comment)
SlashCommand *bool `yaml:"slash-command,omitempty"`
// UserInvocable is the ecosystem spelling of SlashCommand, written by skills
// authored for other Agent Skills clients: false means the user does not
// invoke this skill directly, which here means no auto-derived slash command.
UserInvocable *bool `yaml:"user-invocable,omitempty"`
// ModelInvocation ... (keep the existing doc comment)
ModelInvocation *bool `yaml:"model-invocation,omitempty"`
// DisableModelInvocation is the ecosystem spelling of ModelInvocation,
// inverted: true means the model may not load this skill on its own.
DisableModelInvocation *bool `yaml:"disable-model-invocation,omitempty"`
```

Add one resolver and call it at the end of `Parse` — after
`skill.Body = body`, before `return &skill, nil` (the only caller; the method
is unexported, so no nil check is needed):

```go
// resolveFlagAliases folds the ecosystem spellings into the two fields the
// rest of forebrain reads, so a skill written for another client carries the
// meaning its author declared instead of silently ignoring the key. The
// forebrain spelling wins when a file carries both, because it is the one this
// client wrote.
func (s *Skill) resolveFlagAliases() {
    if s.SlashCommand == nil && s.UserInvocable != nil {
        v := *s.UserInvocable
        s.SlashCommand = &v
    }
    if s.ModelInvocation == nil && s.DisableModelInvocation != nil {
        v := !*s.DisableModelInvocation
        s.ModelInvocation = &v
    }
}
```

Tests to add in `pkg/skill/skill_test.go`, one table-driven test named
`TestParse_EcosystemFlagAliases` placed right after
`TestParse_AllowedToolsListSpelling` (`:84`), five cases:

- `disable-model-invocation: true` → `*ModelInvocation == false`.
- `disable-model-invocation: false` → `*ModelInvocation == true`.
- `user-invocable: false` → `*SlashCommand == false`.
- both spellings present, disagreeing → the forebrain key wins.
- neither key → both pointers stay nil (the permissive default is preserved —
  do not turn them into `true` pointers).

**Verify**: the parser run in "Commands you will need" →
`grep -c '^--- PASS: TestParse'` = **10**, `no tests to run` = 0.

### Step 2: Repair an unquoted `: ` value instead of dropping the skill

In `pkg/skill/skill.go`, add the repair and use it only as a retry after the
first parse failed:

```go
// repairUnquotedColonValues rewrites top-level frontmatter lines whose bare
// value contains ": " into a folded block scalar.
//
// It exists because other Agent Skills clients accept that spelling (their
// parsers read the line as text) and skills in the wild are written that way;
// the official client guide names it as the most common malformed-YAML case
// and asks clients to retry with the value quoted or folded. It runs only
// after a decode has already failed, so a valid document is never rewritten.
func repairUnquotedColonValues(yamlPart string) (string, bool) {
    lines := strings.Split(yamlPart, "\n")
    changed := false
    for i, line := range lines {
        if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
            continue // a nested line: not a top-level key
        }
        key, value, ok := strings.Cut(line, ":")
        if !ok {
            continue
        }
        key = strings.TrimSpace(key)
        value = strings.TrimSpace(value)
        if key == "" || value == "" || !strings.Contains(value, ": ") {
            continue
        }
        // Already a quoted or structured value: leave it to the decoder.
        if strings.ContainsRune("\"'|>[{&*!%@`", rune(value[0])) {
            continue
        }
        lines[i] = key + ": >-\n  " + value
        changed = true
    }
    if !changed {
        return yamlPart, false
    }
    return strings.Join(lines, "\n"), true
}
```

Wire it into `Parse` at the first decode (the block quoted in "Current state"):

```go
var skill Skill
if err := yaml.Unmarshal([]byte(yamlPart), &skill); err != nil {
    repaired, ok := repairUnquotedColonValues(yamlPart)
    if !ok || yaml.Unmarshal([]byte(repaired), &skill) != nil {
        return nil, err
    }
    yamlPart = repaired
}
```

The second decode (`allowed-tools`) must then read the possibly repaired
`yamlPart` — it already does, because it uses the same variable; confirm by
reading the function after the edit.

Tests to add (three tests, named as here; each fixture is a whole document
passed to `Parse` through a `strings.NewReader`):

- `TestParse_RepairsAnUnquotedColonValue` — the "Current state" fixture:
  `Parse` succeeds, `Name == "pdf-processing"`,
  `Description == "Use this skill when: the user asks about PDFs"` — exactly,
  spaces preserved.
- `TestParse_RepairLeavesBrokenDocumentsBroken` — documents that must still
  return an error (both measured: the error survives the retry):
  `description: [unclosed`, and a tab-indented `description:\n\ttabbed`. Do
  **not** use an indented continuation line as a "broken" example — it folds
  into the repaired value (see Current state).
- `TestParse_RepairTouchesOnlyTopLevelValues` — three cases pinning the
  guard: (a) a quoted `description: "Use this: when asked"` decodes on the
  first attempt and is unaffected (`Description == "Use this: when asked"`);
  (b) a document whose `metadata:` carries `note: a: b` unquoted — that nested
  line is invalid YAML by itself and the repair never touches indented lines,
  so the document still returns an error (assert `err != nil`); (c) a document
  that fails on a top-level `description: Use when: asked` and carries
  `metadata:\n  note: "keep: me"` → parses, `Description == "Use when: asked"`,
  `Metadata["note"] == "keep: me"` (the quoted nested line is left alone).

**Verify**: the parser run in "Commands you will need" →
`grep -c '^--- PASS: TestParse'` = **13**, `no tests to run` = 0; then
`CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -count=1` → `ok`.

### Step 3: Prove the end-to-end path

Confirm the scan now accepts the fixture through the real discovery entry point
rather than only through `Parse`: `pkg/skill/discover_test.go` is
`package skill` (internal) and already builds a temp root and calls
`scanSkillRoots` directly — model on `TestDiscoveryIgnoresSkillsWithoutADescription`
(`:27`), which stays untouched. Add one test named
`TestDiscoveryRepairsAnUnquotedColonDescription`: write the "Current state"
fixture into `<root>/pdf-processing/SKILL.md`, call `scanSkillRoots([]string{root})`
and assert exactly one result whose `Name == "pdf-processing"` and
`Description == "Use this skill when: the user asks about PDFs"`. Name it
exactly so: the discovery tests in this file are `TestDiscovery*`, while the
package's `TestScan*` tests live in other files and would be selected instead
by a `-run TestScan` pattern.

**Verify**: the scan run in "Commands you will need" → exactly one line
`--- PASS: TestDiscoveryRepairsAnUnquotedColonDescription`, then `ok`.

## Test plan

- New cases live in `pkg/skill/skill_test.go` (parse) and
  `pkg/skill/discover_test.go` (scan), modeled on the tests named above:
  `TestParse_EcosystemFlagAliases` (5 cases), `TestParse_RepairsAnUnquotedColonValue`,
  `TestParse_RepairLeavesBrokenDocumentsBroken` (2 cases),
  `TestParse_RepairTouchesOnlyTopLevelValues` (3 cases) and
  `TestDiscoveryRepairsAnUnquotedColonDescription`.
- Regression: the whole `pkg/skill` suite, plus `pkg/run` (it consumes
  `Activation.ModelInvocation`/`SlashCommand`), `pkg/turn` (slash-command
  derivation), `pkg/tool`, `pkg/migrate`.

## Done criteria

ALL must hold:

- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -count=1` exits 0
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/turn ./pkg/tool ./pkg/migrate -count=1` exits 0
- [ ] `gofmt -l pkg/skill` prints nothing; `CGO_ENABLED=1 go vet -tags fts5 ./pkg/skill` exits 0
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -run 'TestParse' -count=1 -v | grep -c '^--- PASS: TestParse'` prints **13**, and the same run prints no `no tests to run`
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -run '^TestDiscoveryRepairsAnUnquotedColonDescription$' -count=1 -v | grep -c '^--- PASS'` prints **1**
- [ ] `grep -c 'disable-model-invocation' pkg/skill/skill.go` ≥ 1 and
      `grep -c 'user-invocable' pkg/skill/skill.go` ≥ 1
- [ ] `grep -n 'repairUnquotedColonValues' pkg/skill/skill.go` shows the
      function and exactly one call site; `grep -c 'resolveFlagAliases' pkg/skill/skill.go` = 2 (definition + call)
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -c '^--- FAIL'` prints **4**
- [ ] `git status --porcelain -- pkg/skill` lists only `skill.go`,
      `skill_test.go`, `discover_test.go`
- [ ] `plans/README.md` row for 426 updated

## STOP conditions

Stop and report back (do not improvise) if:

- The decode block in `pkg/skill/skill.go` does not match the excerpt above.
- The repair changes any line other than the top-level `key: value` lines it
  rewrote (a top-level `name:` line can never be swallowed — it is not
  indented). That is a wrong repair, not a test to relax.
- Any existing test in `pkg/skill` turns red for a reason other than the new
  behavior; do not edit an existing expectation to make it pass.
- You find yourself needing to touch `discover.go` to make step 3 pass.

## Maintenance notes

- When the spec adds a frontmatter field, this struct is the one place to add
  it; `pkg/skill/catalog.go` renders only name/description/path, and plan 428
  extends what the activation block carries.
- The repair is deliberately narrow (top-level lines, only after a failed
  decode). One known consequence, measured: an indented line directly after a
  repaired line is folded into the same value — that is YAML's plain-scalar
  continuation and the correct reading of a multi-line plain value. If a
  second malformed pattern shows up in the wild, add it as its own repair with
  its own failing fixture — never widen the existing guard.
- The two alias fields stay exported on `Skill` for the docs table (plan 430);
  nothing serializes `Skill` as JSON (`hub.go` has its own DTO), so they leak
  nowhere.
- A reviewer should scrutinize: that the forebrain spelling still wins when
  both are present, and that absent keys leave nil pointers (the permissive
  default) rather than a materialized `true`.
- Deferred: telling the user *why* a skill failed to parse at all — plan 427.