# Plan 427: One Agent Skills spec validator, used where forebrain writes and reports where it reads

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan in
> `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**:
> `git diff --stat 403e2c7e -- pkg/skill pkg/run/skills.go` and
> `git status --porcelain -- pkg/skill pkg/run/skills.go`. Both must be empty.
> Parallel WIP elsewhere in the tree (frontend, editors) is not yours. Content
> mismatch against the excerpts below is a STOP condition; moved line numbers
> are not (grep the symbol, not the line).
>
> HEAD may be ahead of `403e2c7e` (the tree was at `375529c8` when this plan was
> written); only a change in the in-scope paths matters, and there was none.
>
> **Coordination**: plan 425 (tool-card wording for `skill_publish`) edits
> `pkg/run/skills.go` and `pkg/skill/service.go` in functions next to — but not
> inside — the two this plan touches (`validateSkillWrite`,
> `validateDraftForPublish`/`DraftPublishable`). 425 was being executed when
> this plan was reviewed (worktree `.worktrees/exec-425-skill-publish-card`),
> so expect it to have landed on `dev`: rebase onto it and apply the same two
> edits to the post-425 shapes; if you hit a hunk you cannot place, stop and
> report instead of merging the two by hand.

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: LOW (no behavior change for skills already on disk except a log line)
- **Depends on**: plans/426-agentskills-frontmatter-interop.md (same package,
  and 426 settles the frontmatter key set — including the two alias keys — that
  this plan validates; land 426 first so each rule is written once)
- **Category**: correctness (spec conformance) / dx
- **Planned at**: commit `403e2c7e`, 2026-12-02
- **Executed**: 2026-12-02 — worktree `.worktrees/exec-427-agentskills-spec-validation`,
  branch `exec-427-agentskills-spec-validation`, commits `ecb6aa57`/`4281bea6`/`b95237eb`/
  `f0d9a571`/`b33a391c`/`41f42158`, 基于 426（`ac5dac36`）.
- **Verdict**: **APPROVE**. 评审亲自复跑：`./pkg/skill ./pkg/run ./pkg/turn ./pkg/tool` 全 ok、
  `./pkg/gateway` ok；`gofmt -l pkg/skill pkg/run` 空、`vet` 退出 0；
  `promotedSkillNamePattern` 全仓为 0；`ValidateSpecWrite` service=3 / run=1；
  `TestPromote` 7 PASS；三个 step-4 用例 3 PASS;`pkg/architecture` `--- FAIL` = 4（四个既有名）；
  in-scope 12 文件，`system_assets/` 未动。425 已落 dev，step 2 走 `DraftPublishable` 分支。
- **Deviations**: ① `specIssue.String()` 用空格而非计划写的 `": "`——计划表格的五条警告串本身无冒号，
  用冒号会改动用户可见措辞；② `specIssue.warning` 在 `SpecWarnings` 里恒 true（仅作收集载体）；
  ③ `TestCreateRefusesWhatTheSpecRefuses` 需另设 `svc.ProjectRoot`（`NewServiceForWorkspace` 不设，
  而 `Create` 需要；计划引用的既有夹具同样设置）；④ pull 行号随 426 rebase 漂到 `:1033`，按符号放置；
  ⑤ 宽松半边改用导出的 `skill.Loader.Discover()`（测试在 package run，无法调未导出的 `scanSkillRoots`）。

## Why this matters

The Agent Skills specification puts hard rules on the frontmatter `name`
(1–64 characters, lowercase letters/digits/single hyphens, no leading, trailing
or doubled hyphen, must equal the parent directory) and `description`
(1–1024 characters), plus `compatibility` (≤500). A skill that breaks them is
not portable: strict clients and the reference validator (`skills-ref validate`)
reject it.

Forebrain enforces exactly one rule today — "the file must carry a description
and a parseable frontmatter" — and one more on the write path (frontmatter name
must match the directory). Everything else is accepted silently:

- the `/skills` create/edit form, the `skill_publish` gate and the
  `write_file` SKILL.md guard all accept `name: PDF--Processing`, a name that
  differs from its directory (create derives the directory from the name, so
  this only bites already-installed trees), a 4000-character description, or a
  900-character `compatibility`;
- a skill found on disk with any of those problems loads and is described to
  the model — which is right, the official client guide asks clients to be
  lenient — but nothing anywhere says it is malformed, so the user cannot fix
  it and the model is the only one that can be misled;
- two separate validators already exist in this repo and disagree: the Go
  promotion gate (`pkg/skill/memory_source.go:33-36`, pattern
  `^[a-z0-9][a-z0-9-]{0,63}$`, which accepts `a--b` and `a-`) and the Python
  `quick_validate.py` that ships inside the `skill-workshop` system skill
  (`pkg/skill/system_assets/skill-workshop/scripts/quick_validate.py:42-92`,
  which implements the real spec rules including `--`, ≤64, ≤1024, ≤500).

Measured on `403e2c7e` with a `-overlay` probe into package `skill`:
`name: PDF--Processing` in a directory called `pdf-processing` is discovered
with that exact name; a 1500-character description is discovered; nothing is
logged in either case.

After this plan: forebrain refuses to *write* a non-conforming skill, applies
one name rule in every gate (promotion included), and logs one line per
on-disk skill that departs from the spec while still loading it.

## Current state

- `pkg/skill/discover.go:118-131` — `ValidateSkillContent`, the content gate
  every write path calls:

```go
func ValidateSkillContent(raw []byte) error {
    parsed, err := Parse(bytes.NewReader(raw))
    if err != nil {
        return err
    }
    if parsed == nil || strings.TrimSpace(parsed.Description) == "" {
        return ErrMissingDescription
    }
    return nil
}
```

- `pkg/skill/discover.go:133-140` — `ValidateSkillDir`, the same gate applied
  to a directory.
- Call sites of the gate (all of them; `grep -rn 'ValidateSkillContent\|ValidateSkillDir' --include='*.go' pkg/`):

| Site | What it gates |
| --- | --- |
| `pkg/skill/service.go:291` | `Create` — `POST /skills` (and the project variant `api_extra.go:5833`) |
| `pkg/skill/service.go:318` | `Update` — `PUT /skills/:name` (and the project variant `:5849`) |
| `pkg/skill/service.go:887` | `validateDraftForPublish` — the publish gate (plan 425 splits it into `EnsureDraft` + an exported `DraftPublishable(draftDir)` in the same file; see step 2) |
| `pkg/run/skills.go:952` | `validateSkillWrite` — a model's `write_file` on a SKILL.md |
| `pkg/skill/install_source.go:229,254,287,299` | candidate detection + install gate for third-party packages |
| `pkg/skill/service.go:1016` | the **pull** path of a versioned skill (`cannot pull %q: %w`) — an install-family gate, lenient like the four above |
| `pkg/skill/offline.go:363` | offline/embedded skill extraction |

That is every production call site on `403e2c7e`. The same grep also returns
test call sites — `pkg/skill/system_test.go:451,495,579,811`,
`discover_test.go:132-138`, `pkg/run/skills_test.go:752` — which are expected
and not gates.

Who calls `Create`/`Update`: the two gateway endpoints above and their tests
only. No first-party UI reaches them — the web creates skills through the
Workshop (a draft plus `skill_publish`), `skillCreate`/`projectSkillCreate` in
`frontend/src/lib/api.ts:3490/:3538` have no callers, and the TUI's
`CreateSkill` (`pkg/tui/chat_slash.go:516`) has none. Every existing fixture
on these two paths carries a spec-valid `name:` and a short description
(`service_test.go:432,484,509,515,540`, `discover_test.go:180`,
`api_extra_test.go:2249`), so the strict gate turns none of them red.

- `pkg/run/skills.go:944-980` — `validateSkillWrite` already refuses a
  frontmatter name that differs from its directory (case-insensitive) and a
  name colliding with a builtin slash command. **Do not re-implement those two
  rules**: they stay where they are; this plan adds the spec rules around them.
- `pkg/skill/memory_source.go:33-36` — `promotedSkillNamePattern`, the
  validator that disagrees with the spec:

```go
var promotedSkillNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
```

- `pkg/skill/memory_source.go:20-23` — `maxPromotedSkillLines = 500`, the
  spec's "keep SKILL.md under 500 lines" recommendation, already implemented
  once for promotion (`:233-235`).
- `pkg/skill/skillrt.go:95-140` — `mergedSkillParser.collect()`, the walk
  behind `Loader.Discover()` (`skillrt.go:43`) and `CatalogEntries`
  (`catalog.go:133`) — the prompt catalog and the slash-command table. It is
  **not** the only scanner caller: `Hub.ListManaged` (`hub.go:143`, the `/skills`
  management listing), the per-layer version rows (`service.go:692`) and the
  toggle picker (`state.go:186`) call `scanSkillRoots` directly. This plan
  logs from `collect()` only — it is the one that runs for every session —
  and dedupes (step 4), because `Discover()` itself runs from many places
  (`pkg/run/runner.go:1317`, `pkg/turn/skills.go:22`, `pkg/tui/chat_slash.go:281,349`,
  `service.go:567`, `gateway/skills_download.go:94,171`).
- `pkg/skill/discover.go:51-116` — `scanSkillRoots`/`scanSkillDir`; the drop
  sites are `:85-91` (unreadable/empty SKILL.md, non-skill directory) and
  `:92-95` (`Parse` error).
- `pkg/telemetry/doc.go:2` — `slog` fans out to the terminal and the bounded
  rotating log files, so a `slog.Warn` here is a diagnostic a user can actually
  read. That is the channel the guide's "record diagnostics so they can be
  surfaced" asks for.

Repo conventions:

- Sentinels live in `pkg/skill/errors.go`; an error the user is meant to act on
  names the rule and the fix in one sentence (see `ErrMissingDescription` there
  for the register to match).
- One rule, one implementation: if you are about to write a second name check,
  you have found the bug this plan exists to fix.
- `pkg/skill/system_assets/**` is embedded upstream content. **Never edit it**,
  and do not add a test that asserts its contents match a Go constant — the
  asset is allowed to drift.

## Commands you will need

| Purpose | Command | Expected on success |
| --- | --- | --- |
| Package tests | `CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -count=1` | `ok` (baseline 11.5s) |
| Write paths | `CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1` | `ok` (baseline ~50s) |
| Consumers | `CGO_ENABLED=1 go test -tags fts5 ./pkg/turn ./pkg/tool ./pkg/gateway ./pkg/tui -count=1` | `ok` for each |
| Architecture | `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | exactly the four `--- FAIL` lines named below, no fifth |
| Format / vet | `gofmt -l pkg/skill pkg/run` · `CGO_ENABLED=1 go vet -tags fts5 ./pkg/skill ./pkg/run` | nothing printed · exit 0 |

The four failing tests on the untouched tree (run 2026-12-02 on `375529c8`)
are `TestPackageShape`, `TestEveryPackageHasDocGo`,
`TestPackagesStayUnderThirtyProductionFiles` and
`TestTestFilesCorrespondToProductionFiles`; the gate is
`grep -c '^--- FAIL'` = 4 with those names and no other. `pkg/skill` holds 19
production files, so adding none (step 1 puts the validator in `discover.go`)
leaves the 34-file ratchet alone.

Focused runs are run outside tables (a `\|` inside a GFM table cell is a
literal pipe to Go's `-run` and matches nothing while exiting 0):

```bash
# Promotion tests: 6 `TestPromote*` exist on the untouched tree, 7 after step 3.
CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -run '^TestPromote' -count=1 -v | grep -c '^--- PASS: TestPromote'
```

## Scope

**In scope**:

- `pkg/skill/discover.go` (the validator lives beside the existing gate — no
  new production file, so the package's file-count ratchet is untouched)
- `pkg/skill/skillrt.go` (logging the diagnostics collected by the scan)
- `pkg/skill/service.go` (Create/Update/publish gate; install warnings)
- `pkg/skill/memory_source.go` (promotion uses the shared name rule)
- `pkg/skill/errors.go` (new sentinels for the write gate)
- `pkg/run/skills.go` (`validateSkillWrite` calls the same gate)
- Tests: `pkg/skill/discover_test.go`, `pkg/skill/service_test.go`,
  `pkg/skill/memory_source_test.go`, `pkg/skill/skillrt_test.go`,
  `pkg/run/skills_test.go`

**Out of scope**:

- Changing what counts as a skill on disk. Third-party skills stay lenient: a
  spec violation never removes a skill from discovery or installation. That is
  the official client guide's explicit instruction, and it is the reason the
  write gate and the read path are two different strictness levels here.
- `pkg/skill/system_assets/**` (embedded upstream content, see above).
- Surfacing diagnostics in the `/skills` panel or the gateway API (a UI change
  with its own shape decisions; the log line is the accepted minimum). Record
  it as follow-up in the plan's maintenance notes.
- Any frontmatter *parsing* change — that is plan 426.

## Git workflow

- Worktree `.worktrees/exec-427-agentskills-spec-validation`, branch
  `exec-427-agentskills-spec-validation`, from HEAD.
- Commit per step, conventional messages (`feat(skill): validate SKILL.md
  against the Agent Skills spec`).
- Do not push or merge.

## Steps

### Step 1: Write down the rules once

In `pkg/skill/discover.go`, add (next to the existing gate):

```go
const (
    // specNameMax is the spec's cap on the name field.
    specNameMax = 64
    // specDescriptionMax is the spec's cap on the description field.
    specDescriptionMax = 1024
    // specCompatibilityMax is the spec's cap on compatibility.
    specCompatibilityMax = 500
    // specBodyLineCap is the spec's "keep SKILL.md under 500 lines"
    // recommendation, already applied to promoted skills.
    specBodyLineCap = maxPromotedSkillLines
)

// specSkillNamePattern is the Agent Skills name grammar: lowercase letters,
// digits and single hyphens, with no leading, trailing or doubled hyphen. It
// replaces promotedSkillNamePattern, which accepted "a--b" and "a-" while the
// spec (and the Python validator the skill-workshop skill ships) does not.
var specSkillNamePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// specSkillName reports whether name is a spec-conforming skill name.
func specSkillName(name string) bool {
    return len(name) <= specNameMax && specSkillNamePattern.MatchString(name)
}

// specIssue is one departure from the spec. Warning issues do not stop a
// write; they are reported through the log because the skill is still usable.
type specIssue struct {
    field   string
    rule    string
    warning bool
}

func (i specIssue) String() string {
    return i.field + ": " + i.rule
}
```

Then the two entry points:

```go
// ValidateSpecWrite refuses content that could not be published as a
// spec-conforming skill. It is the gate for content forebrain itself writes:
// the /skills forms, a publish, and a model's write of a SKILL.md.
//
// It is deliberately stricter than ValidateSkillContent, which stays the
// lenient gate for what already exists on disk and for third-party packages —
// the official client guide asks clients to load a non-conforming skill and
// warn, never to drop it.
func ValidateSpecWrite(raw []byte) error

// SpecWarnings lists the spec rules content breaks without being refused,
// as the short lines in the table below step 1: the 500-line recommendation,
// metadata values that are not strings, and an over-long description or
// compatibility on a skill that already exists on disk.
func SpecWarnings(raw []byte) []string
```

Rules for `ValidateSpecWrite` (error unless marked warning):

| Field | Rule | Level |
| --- | --- | --- |
| frontmatter | must parse; `name` must be present | error |
| `name` | `specSkillName` (grammar + ≤64) | error |
| `description` | non-empty (`ErrMissingDescription`, unchanged) | error |
| `description` | ≤1024 characters (count runes) | error |
| `compatibility` | ≤500 characters when present | error |
| `metadata` | every value is a string (the spec: "a map from string keys to string values") | warning |
| body | ≤500 lines | warning |

Every text a user or the model can read is fixed here, verbatim — the
executor writes these constants, not wording of its own. Sentinels in
`pkg/skill/errors.go`, in the register of `ErrMissingDescription` (cause plus
what to do, no internal counts):

```go
// ErrMissingSkillName is returned when a SKILL.md's frontmatter carries no name.
ErrMissingSkillName = errors.New("a skill needs a name in its SKILL.md frontmatter")
// ErrInvalidSkillName is returned when the frontmatter name breaks the Agent
// Skills name rule; the caller wraps it with the offending name.
ErrInvalidSkillName = errors.New("is not a valid Agent Skills name: use 1-64 lowercase letters, digits and single hyphens, with no hyphen at either end")
// ErrDescriptionTooLong is returned when the description is over the Agent
// Skills limit.
ErrDescriptionTooLong = errors.New("the description is over the Agent Skills limit of 1024 characters; shorten it")
// ErrCompatibilityTooLong is returned when compatibility is over the Agent
// Skills limit.
ErrCompatibilityTooLong = errors.New("compatibility is over the Agent Skills limit of 500 characters; shorten it")
```

How they are returned: `ErrMissingSkillName`, `ErrMissingDescription`,
`ErrDescriptionTooLong` and `ErrCompatibilityTooLong` bare — the sentence is
already complete, and `errors.Is` keeps working (`discover_test.go:181-190`
asserts the missing-description refusal and must stay green). Only the name
error carries the offending value: `fmt.Errorf("%q %w", name, ErrInvalidSkillName)`.

The warning strings `SpecWarnings` returns (one per broken rule, each a short
line meant for a log):

| Condition | String |
| --- | --- |
| `metadata` value is not a string | `metadata values should be strings (quote numbers such as "1.0")` |
| body over 500 lines | `SKILL.md is over the recommended 500 lines` |
| description over 1024 (read path) | `description is over the Agent Skills limit of 1024 characters` |
| compatibility over 500 (read path) | `compatibility is over the Agent Skills limit of 500 characters` |
| name not `specSkillName` (read path) | `name is not a valid Agent Skills name` |

The `name`-is-present rule is an **error on every write gate, decided** —
not the executor's call: `Create`/`Update` have no first-party UI (see the
callers paragraph under "Current state"), and the Workshop's own writes go
through `write_file` → `validateSkillWrite` or through `skill_publish`, both
of which already require the name. Do not downgrade it to a warning on any
path.

**Verify**: `gofmt -l pkg/skill` prints nothing; the package still builds:
`CGO_ENABLED=1 go build -tags fts5 ./pkg/skill`.

### Step 2: Put every write gate on it

Replace `ValidateSkillContent` with `ValidateSpecWrite` at the three authored
sites and the one model-write site:

- `pkg/skill/service.go:291` (`Create`) and `:318` (`Update`): the error
  wrapper stays (`cannot create %q: %w` / `cannot update %q: %w`).
- `pkg/skill/service.go:887` (`validateDraftForPublish`): keep the
  `cannot publish: %w` wrapper. If plan 425 has landed it has split this
  function into `EnsureDraft` + an exported `DraftPublishable(draftDir string) error`
  (readable SKILL.md → `ValidateSkillContent` → `Parse` → frontmatter name ==
  `filepath.Base(draftDir)`, with `validateDraftForPublish` reduced to
  `EnsureDraft` + `DraftPublishable`). In that case put `ValidateSpecWrite`
  where `DraftPublishable` calls `ValidateSkillContent`: one seam, two callers.
  Do not add a third check and do not duplicate the name-vs-directory rule that
  `DraftPublishable` already owns.
- `pkg/run/skills.go:952` (`validateSkillWrite`): keep its own two checks
  (directory match, builtin collision) and call `ValidateSpecWrite` where it
  calls `ValidateSkillContent` today. Note that it re-parses after the gate;
  leave that as is.

Then the install-family gates stay lenient and **log** what they let through.
Add this helper to `discover.go` beside the validator (it is in package `skill`,
so no `skill.` qualifier; `skillFileName` is the existing constant):

```go
// logSpecWarnings reports the spec rules a skill forebrain is about to install
// or pull departs from, without refusing it: the official client guide asks
// clients to load a non-conforming skill and warn.
func logSpecWarnings(action, name, dir string) {
    raw, err := os.ReadFile(filepath.Join(strings.TrimSpace(dir), skillFileName))
    if err != nil {
        return
    }
    for _, warning := range SpecWarnings(raw) {
        slog.Warn("skill does not follow the Agent Skills spec", "action", action, "skill", name, "path", dir, "issue", warning)
    }
}
```

Call it exactly twice, right after the lenient `ValidateSkillDir` check passed:
`logSpecWarnings("install", installedName, skillDir)` in
`installSkillDirWithLock` (`install_source.go:299`, "the boundary every install
path crosses") and `logSpecWarnings("pull", name, skillDir.Path)` after
`service.go:1016`. Not at `:287` (it pre-checks the same directory `:299`
installs, so it would double-log) and not in `offline.go` (embedded upstream
content). Add `"log/slog"` to the import block of a file that lacks it.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/skill ./pkg/run -count=1` →
`ok` for both. Existing tests that create or update skills must stay green; if
one of them is red because its fixture is now non-conforming, fix the fixture
(give it a spec-valid name/description) and say so in the commit message.

### Step 3: One name rule for promotion

In `pkg/skill/memory_source.go`, delete `promotedSkillNamePattern` and use
`specSkillName(item.Name)` at `:214`. Update the comment to point at the shared
rule, and change the refusal sentence at `:215` to the verbatim
`"name must be 1-64 lowercase letters, digits and single hyphens, with no hyphen at either end"`
(it still contains the word `lowercase`, which
`TestPromoteRefusesUnsafeNamesAndOversizedSkills` at `memory_source_test.go:198`
asserts). Add one test, `TestPromoteRefusesNamesTheSpecRefuses`, to
`pkg/skill/memory_source_test.go`: a proposal named `my--skill` is refused, so is
one named `skill-`, and a conforming `my-skill` still promotes. No existing
promotion fixture uses a name the stricter rule refuses (checked at `403e2c7e`:
`compact`, `shouty`/`Shouty_Name`, `nodesc`, `huge`, `fine`, `clear`) — if one
does by the time you run, fix the fixture, not the rule, and note it.

**Verify**: the promotion run in "Commands you will need" → `7`; all PASS.

### Step 4: Report every skill the scan drops or finds malformed

In `pkg/skill/discover.go`, add a sibling of the scanner that also returns what
it dropped, and make the existing one a wrapper so the four other callers
(`service.go:692`, `hub.go:143`, `state.go:186`, the tests) change nothing:

```go
// skippedSkill is one directory the scanner rejected, with the reason. The
// listing keeps the reason so a diagnostics pass can say why a skill the user
// installed is not there.
type skippedSkill struct {
    Path   string
    Reason string
}

func scanSkillRoots(roots []string) []discoveredSkill {
    found, _ := scanSkillRootsWithSkips(roots)
    return found
}

func scanSkillRootsWithSkips(roots []string) ([]discoveredSkill, []skippedSkill)
```

`scanSkillDir` today writes into `*[]discoveredSkill` and is recursive
(`discover.go:66-116`); give it the skip slice the same way (`*[]skippedSkill`,
threaded through the recursive call) rather than re-implementing the walk.

The reasons to report (keep them short, one line each):

- `SKILL.md` present but unreadable/empty → `"SKILL.md is empty or unreadable"`.
- `Parse` failed → `"SKILL.md does not parse: " + err.Error()`.
- no description → `ErrMissingDescription.Error()` (same words the write gate
  uses, so one failure reads the same everywhere).
- A kept skill that departs from the spec is **not** a skip. Give
  `discoveredSkill` one more field, `Warnings []string`, filled during the scan
  from `SpecWarnings(raw)` (the scan already holds `raw`; no second read), and
  add the one read-path rule the guide names explicitly (`adding-skills-support.md:133`,
  "Name doesn't match the parent directory name → warn, load anyway") in
  `collect()`, where the directory leaf is known:
  `filepath.Base(found.Dir) != strings.TrimSpace(found.Skill.Name)` with a
  non-empty frontmatter name → the issue `name does not match its directory`.

In `pkg/skill/skillrt.go`, `collect()` (`:95-140`) logs what the scan returned
— but **once per process per (path, issue)**, because `collect()` runs for
every session start, every catalog render and every slash-command refresh
(`Discover()` has seven callers, listed under Current state), and an
undeduped `slog.Warn` would repeat the same lines many times per session:

```go
// loggedSkillIssues remembers which (path, issue) pairs this process already
// logged, so a malformed skill is one Warn line per issue per process however
// many listings run.
var loggedSkillIssues sync.Map

// logSkillIssueOnce writes one Warn line per (path, issue) per process.
func logSkillIssueOnce(event, path, issue string, attrs ...any) {
    if _, loaded := loggedSkillIssues.LoadOrStore(path+"\x00"+issue, struct{}{}); loaded {
        return
    }
    slog.Warn(event, append([]any{"path", path, "issue", issue}, attrs...)...)
}
```

Calls: `logSkillIssueOnce("skill skipped", skipped.Path, skipped.Reason)` per
skipped directory and
`logSkillIssueOnce("skill does not follow the Agent Skills spec", found.Dir, warning, "skill", found.Name)`
per warning. Keep both at `Warn`, not `Error`: no turn fails because a skill is
malformed. (`sync` and `log/slog` join the import block as needed.)

**Verify**: add to `pkg/skill/discover_test.go` (package `skill`, calls
`scanSkillRootsWithSkips` directly) `TestScanReportsWhyASkillWasSkipped` — a
root with one good skill, one `name: bare` (no description) and one
unparseable file → two skips with `ErrMissingDescription.Error()` and a
`does not parse` reason, and the good skill listed; plus
`TestScanCarriesSpecWarningsForAKeptSkill` — a skill with `name: PDF--Processing`
and a 1100-character description is kept, with two `Warnings` entries. In
`pkg/skill/skillrt_test.go`, `TestCollectLogsASkillIssueOnce`: call `collect()`
twice on a root holding one description-less skill and count the
`skill skipped` records with a `slog` handler swapped in via
`slog.SetDefault` (restore it with `t.Cleanup`) — exactly one after two calls.

```bash
CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -run '^TestScanReportsWhyASkillWasSkipped$|^TestScanCarriesSpecWarningsForAKeptSkill$|^TestCollectLogsASkillIssueOnce$' -count=1 -v | grep -c '^--- PASS'
```
→ prints **3**.

### Step 5: Prove the strictness split end to end

Add one test to `pkg/skill/service_test.go` and one to `pkg/run/skills_test.go`:

- `pkg/skill/service_test.go`, `TestCreateRefusesWhatTheSpecRefuses`:
  `Service.Create` with `name: PDF--Processing` → `errors.Is(err, ErrInvalidSkillName)`
  and the message contains the offending name; with `name:` absent →
  `ErrMissingSkillName`; with a 1100-character description → `ErrDescriptionTooLong`;
  with a conforming body → success. Copy the `NewServiceForWorkspace(home, workspace)`
  shape of `service_test.go:434`.
- `pkg/run/skills_test.go`, `TestValidateSkillWriteRefusesAnOffSpecName`:
  `validateSkillWrite` on a SKILL.md whose name is `PDF--Processing` → error;
  and, for the leniency half, a skill found by `scanSkillRoots` with that name
  is still discovered — model that case on `TestDiscoveryIgnoresSkillsWithoutADescription`
  (`discover_test.go:27`), not on a new harness.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/skill ./pkg/run -count=1` →
`ok` for both.

## Test plan

- New cases: rules table (7 fields, error vs warning) in
  `pkg/skill/discover_test.go`; promotion name rule in
  `pkg/skill/memory_source_test.go`; scan skip reasons in
  `pkg/skill/discover_test.go` or `skillrt_test.go`; create/update refusals in
  `pkg/skill/service_test.go`; model write gate in `pkg/run/skills_test.go`.
- Structural pattern: `pkg/skill/service_test.go` already builds a
  `NewServiceForWorkspace(home, workspaceRoot)` fixture and calls
  `Create`/`Update` — copy its shape, do not invent a harness.
- Regression: `pkg/skill`, `pkg/run`, `pkg/turn`, `pkg/tool`, `pkg/gateway`,
  `pkg/tui`, `pkg/architecture`.

## Done criteria

ALL must hold:

- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/skill ./pkg/run ./pkg/turn ./pkg/tool -count=1` exits 0
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -c '^--- FAIL'` prints **4** (the four names under "Commands you will need")
- [ ] `gofmt -l pkg/skill pkg/run` prints nothing; `CGO_ENABLED=1 go vet -tags fts5 ./pkg/skill ./pkg/run` exits 0
- [ ] `grep -rn 'promotedSkillNamePattern' --include='*.go' pkg/` returns nothing
- [ ] `grep -c 'ValidateSpecWrite' pkg/skill/service.go` ≥ 3 and
      `grep -c 'ValidateSpecWrite' pkg/run/skills.go` = 1
- [ ] `grep -rn 'specSkillNamePattern' --include='*.go' pkg/skill | wc -l` ≥ 2 (declaration + use)
- [ ] `grep -rn 'logSpecWarnings' --include='*.go' pkg/skill | wc -l` ≥ 3 (definition + install + pull)
- [ ] `grep -c 'logSkillIssueOnce' pkg/skill/skillrt.go` ≥ 3 (definition + two call sites)
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -run '^TestPromote' -count=1 -v | grep -c '^--- PASS: TestPromote'` prints **7**
- [ ] the three step-4 tests and the two step-5 tests exist by name:
      `grep -c 'func TestScanReportsWhyASkillWasSkipped\|func TestScanCarriesSpecWarningsForAKeptSkill' pkg/skill/discover_test.go` = 2,
      `grep -c 'func TestCollectLogsASkillIssueOnce' pkg/skill/skillrt_test.go` = 1,
      `grep -c 'func TestCreateRefusesWhatTheSpecRefuses' pkg/skill/service_test.go` = 1,
      `grep -c 'func TestValidateSkillWriteRefusesAnOffSpecName' pkg/run/skills_test.go` = 1
- [ ] No file under `pkg/skill/system_assets/` modified (`git status`)
- [ ] `plans/README.md` row for 427 updated

## STOP conditions

Stop and report back (do not improvise) if:

- `ValidateSkillContent`/`ValidateSkillDir` has a production call site the
  table above does not list (grep again; the table is the complete production
  set on `403e2c7e`, and the test call sites named there are expected).
- Making `Create`/`Update` strict breaks a shipped workflow whose fixture you
  cannot repair without changing behavior: report which fixture and stop.
- You are tempted to make discovery drop non-conforming skills — that inverts
  the guide's leniency rule; stop instead.
- Plan 425 has landed and reshaped `validateDraftForPublish`: rebase onto it
  and route the new gate through whatever it produced; if the shapes conflict,
  report rather than deleting either check.

## Maintenance notes

- The Python validator inside `skill-workshop`
  (`pkg/skill/system_assets/skill-workshop/scripts/quick_validate.py`) encodes
  the same rules for a skill author to run by hand. It is upstream content and
  will drift; the Go gate is the one that decides what forebrain writes. If the
  two ever disagree on a rule, the spec is the tiebreaker, not the Python file.
- `ValidateSkillContent` stays the lenient gate — do not "simplify" it into the
  strict one. Two strictness levels are the design (write strict, read
  lenient), and the difference is what keeps third-party skills working.
- Follow-up deliberately deferred: showing these diagnostics in the `/skills`
  panel and the gateway API, so a user does not have to read logs. That needs a
  DTO field and a UI decision; the log line is the accepted minimum here.
- A reviewer should scrutinize: the missing-`name` decision (error vs warning)
  is uniform across all four write gates, and no existing skill on disk became
  invisible.
- One write path is deliberately left ungated, so nobody rediscovers it as a
  bug: the Workshop's file editor saves a draft's `SKILL.md` through
  `PUT /skills/:name/file` (`pkg/gateway/skills_download.go:819+`) with no
  content check at all — today not even the lenient one. It is the authoring
  surface: refusing a save because the description is momentarily empty would
  lose the author's work, and `skill_publish` (through `DraftPublishable`)
  is the gate that draft must pass anyway.