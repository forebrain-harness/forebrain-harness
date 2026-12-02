# Plan 433: The SKILL.md write gate refuses what an edit makes worse, not what the file inherited

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan in
> `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**:
> `git diff --stat a8f15653 -- pkg/skill/discover.go pkg/skill/discover_test.go pkg/skill/skill_test.go pkg/run/skills.go pkg/run/skills_test.go`
> and `git status --porcelain -- pkg/skill pkg/run`. Both must be empty.
> Parallel WIP elsewhere in the tree is not yours. Content mismatch against
> the excerpts below IS a STOP condition; moved line numbers alone are not
> (grep the symbol, not the line).
>
> **Coordination**: plan 432 (`432-skill-preservation-trust-and-boundaries.md`)
> runs in its own worktree at the same time and touches `pkg/llm/llm.go`,
> `pkg/assembly/*` and `pkg/memory/*` only. The two plans share no file; a
> change in those paths is expected and not a reason to stop. If a file this
> plan owns changes for a reason that is not one of your steps, stop and report.

## Status

- **Priority**: P1
- **Effort**: S–M
- **Risk**: MED (changes what the model's `write_file`/`edit_file`/`apply_patch`
  accept on a SKILL.md: edits of inherited off-spec skills become allowed,
  case-only directory mismatches on creation become refused)
- **Depends on**: none (follows plans/427-agentskills-spec-validation.md, on
  dev as `171ad5f2`…`2d6a3013`, and plans/426-agentskills-frontmatter-interop.md)
- **Category**: correctness / dx
- **Planned at**: commit `a8f15653`, 2026-12-02
- **State**: implemented, approved and **merged** — owner's instruction
  "合并回主树dev分支，再删除worktree和同名分支" was carried out. The branch was
  first rebased onto the plan-432 merge (`3f4b09b9`), which renumbered its
  commits to `0a3d76b6`·`932d9886`·`9220f2f4`·`30d0bc27` (trivially clean —
  disjoint files), then `--ff-only` `3f4b09b9..30d0bc27` on `dev`; the
  worktree `.worktrees/exec-433-skill-write-gate-inherits` and its same-named
  branch were deleted. Not pushed. Merged-state gate re-run in the main
  checkout: `gofmt` silent, `go vet ./...` exit 0,
  `pkg/skill pkg/tool pkg/gateway pkg/run pkg/tui pkg/assembly pkg/turn
  pkg/memory pkg/llm` all `ok`, `pkg/architecture` exactly the four
  pre-existing failures, focused counts 11 / 1.
- **Implementation**: worktree `.worktrees/exec-433-skill-write-gate-inherits`,
  branch `exec-433-skill-write-gate-inherits`, commits `2ebc9ffc` (edit gate),
  `d475b0ca` (the guard reads the file), `70b8dcdf` (fixture), `66a773d1`
  (scan warnings), each step gated by its own verification. Five files,
  +213/−17 — exactly the in-scope list.
- **Verdict**: APPROVE (reviewer's own runs in the worktree). Done criteria
  pass: `./pkg/skill ./pkg/run ./pkg/turn ./pkg/tool` all `ok` (and
  `./pkg/gateway ./pkg/tui` `ok` on top of that); `pkg/architecture` exactly
  the four pre-existing `--- FAIL`; `gofmt -l` silent, `go vet` exit 0;
  `^TestSkillWriteGuard` **11** PASS with `no tests to run` **0**; the edit-gate
  test **1** PASS; `TestParse` **13**, `^TestPromote` **7**;
  `ValidateSpecEdit` defined once and called once; `EqualFold(name, slug)` and
  `warning bool` / `warning: true` and `Warnings: SpecWarnings(raw)` all 0;
  `git status --porcelain -- pkg/` empty, `pkg/skill/system_assets/` untouched.
- **Root cause reproduced, not assumed**: with `pkg/run/skills.go` restored to
  `a8f15653` through `go test -overlay`, `TestSkillWriteGuardLetsAnEditInheritAnOffSpecName`
  fails with the plan's exact sentence (`"deep_research" is not a valid Agent
  Skills name…`, `"PDF--Processing"…`, the 1024-character description) and
  `TestSkillWriteGuardDirectoryRuleIsExactOnCreation` fails with `a case-only
  directory mismatch was allowed on creation` — while
  `TestSkillWriteGuardRefusesARenameThatStaysOffSpec` passes on the old gate,
  as the plan said. The discriminating power Step 3 claims was proven too: an
  overlay whose `resolveFlagAliases` lets the alias override now fails
  `TestParse_EcosystemFlagAliases/forebrain_spelling_wins_when_both_disagree`
  with `ModelInvocation: expected true, got false`.
- **Criterion defect in this plan (not the implementation)**: the done criteria
  `grep -cF 'model-invocation: true\ndisable-model-invocation: true'` = **1**
  and `'model-invocation: false\ndisable-model-invocation: true'` = **0** are
  unusable — `grep -F` treats each line of a multi-line pattern as its own
  pattern, so they count every line carrying either key and print **3** and
  **5** on a correct fixture. The fixture itself is right (`model-invocation:
  true` + `wantModel: true` at `pkg/skill/skill_test.go:151`), which the probe
  above proves. A future criterion here needs `grep -Pzo` or one
  single-line `sed`/`grep -n` on the fixture line.
- **Deviation**: none beyond the plan's own known quirk (`validateSkillWrite`
  has four `grep` hits — `:915`, `:936` for `edit_file`, `:959`, `:1015` —
  which the "Current state" section already names as a call site).

## Why this matters

Plan 427 put the Agent Skills spec on every write gate, so a skill forebrain
writes is one a strict client accepts. On the model's `write_file` guard that
combined with the older directory rule into a dead end, reproduced on
`a8f15653` with a `-overlay` probe (no source touched): for an installed
skill under an off-spec directory — `deep_research`, `PDF--Processing`, the
spellings community skills ship with under `~/.claude/skills` and
`~/.agents/skills`, which forebrain scans (plan 430 corrected the docs to say
so) — a `write_file` that keeps the name is refused with
`"deep_research" is not a valid Agent Skills name…`, and one that conforms the
name is refused with `frontmatter name "deep-research" does not match the
skill directory "deep_research"`. No content can be written. Before 427 the
same edit (change a description, fix a path) succeeded. A skill forebrain
loads is now one the model can never fix.

The write-strict / read-lenient split is the design and stays: forebrain must
not *create* a non-conforming skill. What changes is the rule for a file that
already exists: **an edit is judged on what it changes.** A field the edit
leaves exactly as it found it is inherited, whatever it violates; a field the
edit changes must land conforming. The same principle closes a second gap —
the directory rule was case-insensitive on writes while the scan warns on any
exact mismatch (`pkg/skill/skillrt.go:152`), so a write into `Golang-Testing/`
with `name: golang-testing` passed and then warned on every process's first
scan. On creation and on a rename the directory rule is now exact, as the
spec states it; an inherited mismatch is left alone and the scan reports it.

Two small leftovers from 426 and 427 ride along because they are in the same
files: the "forebrain spelling wins" parse fixture does not discriminate the
`ModelInvocation` half (an alias-override resolver still passes it), the scan
parses every kept skill twice, and `specIssue.warning` is a field nothing reads.

## Current state

- `pkg/run/skills.go:1015-1046` — `validateSkillWrite`, the guard every
  model write of a SKILL.md crosses (call sites `:915`, the `edit_file`
  resolution path, and `:959`, `write_file`/`apply_patch`):

```go
func validateSkillWrite(path string, content []byte, canonicalRoots []string, isBuiltin func(string) bool) error {
	dir, ok := skillRootChildDir(path, canonicalRoots)
	if !ok {
		return nil
	}
	if err := skill.ValidateSpecWrite(content); err != nil {
		// The parser's own error, unchanged: it names what is wrong with the
		// file, and the model fixes it rather than being told a story about
		// why it matters.
		return err
	}
	parsed, err := skill.Parse(strings.NewReader(string(content)))
	if err != nil || parsed == nil {
		return err
	}
	slug := filepath.Base(dir)
	if name := strings.TrimSpace(parsed.Name); name != "" && !strings.EqualFold(name, slug) {
		return fmt.Errorf("frontmatter name %q does not match the skill directory %q: a skill is addressed by the name in its frontmatter, so the two must be spelled the same", name, slug)
	}
	// … the builtin-collision check follows (:1036-1043), unchanged by this plan
```

  `skillRootChildDir` (`:1054`) returns the skill's formal directory or its
  draft directory, canonicalized; `dir/SKILL.md` is the file the write lands
  on. The function does not read the existing file today.

- `pkg/skill/discover.go:220-246` — `ValidateSpecWrite`, the creation gate
  (also called from `Create`/`Update`/`DraftPublishable` in `service.go` —
  those stay on it and are not touched by this plan):

```go
func ValidateSpecWrite(raw []byte) error {
	parsed, err := Parse(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	name := strings.TrimSpace(parsed.Name)
	if name == "" {
		return ErrMissingSkillName
	}
	if !specSkillName(name) {
		return fmt.Errorf("%q %w", name, ErrInvalidSkillName)
	}
	if strings.TrimSpace(parsed.Description) == "" {
		return ErrMissingDescription
	}
	if utf8.RuneCountInString(parsed.Description) > specDescriptionMax {
		return ErrDescriptionTooLong
	}
	if utf8.RuneCountInString(parsed.Compatibility) > specCompatibilityMax {
		return ErrCompatibilityTooLong
	}
	return nil
}
```

- `pkg/skill/discover.go:205-219` — `specIssue{field, rule string; warning bool}`
  and its `String()`; `:248-283` — `SpecWarnings(raw)`, which parses `raw`
  and writes `warning: true` on all five issues (`:259`, `:265`, `:268`,
  `:271`, `:274`) — nothing ever reads the field. `:147` — the scan fills
  `Warnings: SpecWarnings(raw)` although it holds the parsed skill (`parsed`)
  two lines above.
- `pkg/skill/skill_test.go:151` — the "forebrain spelling wins when both
  disagree" fixture: `model-invocation: false` + `disable-model-invocation: true`.
  Both spellings resolve to `false`, so an alias-override regression in
  `resolveFlagAliases` (`skill.go:143-152`) is not caught for `ModelInvocation`
  (probe: swapping the resolver to let the alias override still passes the
  test). The `user-invocable` half (`true` vs `false`) does discriminate.
- Tests and helpers in `pkg/run/skills_test.go` (package `run`):
  `newGuardHarness(t, builtins...)` (`:518`), `h.call(t, toolName, args)`
  returning `(handlerErr error, ran bool)` (`:536`), `skillBody(name string,
  withDescription bool)` (`:555`). The eight `TestSkillWriteGuard*` tests
  (`:565`, `:580`, `:598`, `:629`, `:653`, `:696`, `:725`, `:746`) and
  `TestValidateSkillWriteRefusesAnOffSpecName` (`:768`) must stay green
  unchanged; `TestSkillWriteGuardRefusesABuiltinNameCollision`'s second half
  (`:611-622`) already relies on "an existing file is editable" for the
  builtin rule, which is the precedent for this plan's edit rule.
- Baseline counts, run on `a8f15653`: `grep -c '^func TestSkillWriteGuard' pkg/run/skills_test.go`
  = **8**; `grep -c '^func TestValidateSpecEdit' pkg/skill/discover_test.go` = 0;
  `grep -c 'strings.EqualFold(name, slug)' pkg/run/skills.go` = 1;
  `grep -c 'warning bool' pkg/skill/discover.go` = 1 and `grep -c 'warning: true'` = 5;
  `grep -c 'Warnings: SpecWarnings(raw)' pkg/skill/discover.go` = 1;
  `grep -cF 'model-invocation: false\ndisable-model-invocation: true' pkg/skill/skill_test.go` = 1.

Repo conventions that apply:

- Sentinels stay in `pkg/skill/errors.go`; the name error carries the
  offending value (`fmt.Errorf("%q %w", name, ErrInvalidSkillName)`), the
  others are returned bare. Match `ValidateSpecWrite` exactly — the two gates
  must refuse with the same sentences, so one failure reads the same
  everywhere.
- The directory-rule message is user-visible and an existing test asserts
  both spellings appear in it (`TestSkillWriteGuardRefusesAMismatchedDirectoryName`,
  `:580-593`): keep it verbatim.
- Tests go through the guard harness (`h.call`), never by calling
  `validateSkillWrite` directly — the guard's path resolution (drafts,
  symlinks) is part of what is under test.

## Commands you will need

| Purpose | Command | Expected on success |
| --- | --- | --- |
| Package tests | `CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -count=1` | `ok` (baseline 11.5s) |
| Write path | `CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1` | `ok` (baseline ~45s) |
| Consumers | `CGO_ENABLED=1 go test -tags fts5 ./pkg/turn ./pkg/tool ./pkg/gateway ./pkg/tui -count=1` | `ok` for each |
| Architecture | `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | exactly the four `--- FAIL` lines named below, no fifth |
| Format / vet | `gofmt -l pkg/skill pkg/run` · `CGO_ENABLED=1 go vet -tags fts5 ./pkg/skill ./pkg/run` | nothing printed · exit 0 |

The four failing tests on the untouched tree are `TestPackageShape`,
`TestEveryPackageHasDocGo`, `TestPackagesStayUnderThirtyProductionFiles` and
`TestTestFilesCorrespondToProductionFiles`; the gate is
`grep -c '^--- FAIL'` = 4 with those names and no other.

Focused runs go in a code block, never in a table cell (a `|` inside a GFM
table must be escaped as `\|`, and Go's `-run` would then read a literal pipe,
match **zero** tests and still exit 0). Copy these exactly:

```bash
# The write-guard family. Expected `--- PASS` count: 8 on the untouched tree,
# 11 after Step 2; "no tests to run" must be 0.
CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run '^TestSkillWriteGuard' -count=1 -v > /tmp/run-guard.log 2>&1
grep -c '^--- PASS: TestSkillWriteGuard' /tmp/run-guard.log; grep -c 'no tests to run' /tmp/run-guard.log

# The edit gate's unit test (Step 1). Expected exactly 1 PASS.
CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -run '^TestValidateSpecEditRefusesOnlyWhatTheEditWorsens$' -count=1 -v | grep -E '^(--- |ok|FAIL)'

# Parser tests (Step 3 changes one fixture, no test is added): 13 before and after.
CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -run 'TestParse' -count=1 -v > /tmp/skill-parse.log 2>&1
grep -c '^--- PASS: TestParse' /tmp/skill-parse.log; grep -c 'no tests to run' /tmp/skill-parse.log

# The three scan/log tests plan 427 added (Step 4 must leave them green): 3.
CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -run '^TestScanReportsWhyASkillWasSkipped$|^TestScanCarriesSpecWarningsForAKeptSkill$|^TestCollectLogsASkillIssueOnce$' -count=1 -v | grep -c '^--- PASS'
```

## Scope

**In scope** (the only files you may modify):

- `pkg/skill/discover.go`
- `pkg/skill/discover_test.go`
- `pkg/skill/skill_test.go` (one fixture, Step 3)
- `pkg/run/skills.go`
- `pkg/run/skills_test.go`

**Out of scope** (do NOT touch, even though they look related):

- `pkg/skill/service.go` — `Create`/`Update`/`DraftPublishable` stay on
  `ValidateSpecWrite`: they write new content forebrain authors, and none of
  them compares the frontmatter name with the directory today (a pre-existing
  gap the scan reports; see Maintenance notes).
- `pkg/skill/skillrt.go:152` — the scan's exact directory warning is right as
  it is (the spec's rule) and is what reports an inherited mismatch.
- `pkg/skill/install_source.go`, `pkg/skill/offline.go`, `pkg/skill/system_assets/**`.
- `pkg/skill/skill.go` — the parser and `resolveFlagAliases` are correct; only
  the test fixture changes.
- Any change to the error sentences in `pkg/skill/errors.go`.

## Git workflow

- Worktree: `.worktrees/exec-433-skill-write-gate-inherits`, branch
  `exec-433-skill-write-gate-inherits`, created from HEAD by the dispatch.
- One commit per step, message style from `git log` (conventional commits,
  e.g. `fix(skill): judge an edit of an existing SKILL.md on what it changes`).
- Do NOT push, do NOT merge into the user's branch.

## Steps

### Step 1: An edit gate beside the creation gate

In `pkg/skill/discover.go`, split `ValidateSpecWrite` (`:220-246`) so the
field rules are one function, and add the edit gate right after it. Same
sentences, same sentinels, same order; the only new behavior is the
"unchanged field is inherited" rule:

```go
func ValidateSpecWrite(raw []byte) error {
	parsed, err := Parse(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	return validateSpecFields(parsed)
}

// validateSpecFields is the Agent Skills rule set every write gate shares.
func validateSpecFields(parsed *Skill) error {
	name := strings.TrimSpace(parsed.Name)
	if name == "" {
		return ErrMissingSkillName
	}
	if !specSkillName(name) {
		return fmt.Errorf("%q %w", name, ErrInvalidSkillName)
	}
	if strings.TrimSpace(parsed.Description) == "" {
		return ErrMissingDescription
	}
	if utf8.RuneCountInString(parsed.Description) > specDescriptionMax {
		return ErrDescriptionTooLong
	}
	if utf8.RuneCountInString(parsed.Compatibility) > specCompatibilityMax {
		return ErrCompatibilityTooLong
	}
	return nil
}

// ValidateSpecEdit is the gate for a SKILL.md that already exists on disk.
// Forebrain refuses what an edit makes worse, not what the file inherited:
// third-party skills arrive under names a strict client rejects and with
// over-long descriptions, and refusing every edit to them would leave a skill
// forebrain loads but the model can never fix. Every rule ValidateSpecWrite
// applies applies here too — except on a field the edit left exactly as it
// found it. A description is required on every write: an edit that drops it
// takes the skill out of every listing. A prior file that does not parse gets
// the full creation gate.
func ValidateSpecEdit(current, next []byte) error {
	parsed, err := Parse(bytes.NewReader(next))
	if err != nil {
		return err
	}
	if strings.TrimSpace(parsed.Description) == "" {
		return ErrMissingDescription
	}
	prior, err := Parse(bytes.NewReader(current))
	if err != nil || prior == nil {
		return validateSpecFields(parsed)
	}
	name := strings.TrimSpace(parsed.Name)
	if name != strings.TrimSpace(prior.Name) {
		if name == "" {
			return ErrMissingSkillName
		}
		if !specSkillName(name) {
			return fmt.Errorf("%q %w", name, ErrInvalidSkillName)
		}
	}
	if parsed.Description != prior.Description && utf8.RuneCountInString(parsed.Description) > specDescriptionMax {
		return ErrDescriptionTooLong
	}
	if parsed.Compatibility != prior.Compatibility && utf8.RuneCountInString(parsed.Compatibility) > specCompatibilityMax {
		return ErrCompatibilityTooLong
	}
	return nil
}
```

Add one table test to `pkg/skill/discover_test.go` (package `skill`; it
already imports `errors` and uses `errors.Is(err, ErrMissingDescription)` at
`:210`):

```go
// An edit is refused for what it worsens and allowed to carry what it found:
// the off-spec name and the over-long description an installed skill arrived
// with do not block a fix, a rename that stays off-spec or a description that
// grows past the limit do, and dropping the description always does.
func TestValidateSpecEditRefusesOnlyWhatTheEditWorsens(t *testing.T) {
	long := strings.Repeat("x", 1100)
	inherited := "---\nname: deep_research\ndescription: " + long + "\n---\n\nbody\n"
	cases := []struct {
		name    string
		current string
		next    string
		want    error // nil means allowed
	}{
		{"inherited name and description, body fixed", inherited,
			"---\nname: deep_research\ndescription: " + long + "\n---\n\nbody, fixed\n", nil},
		{"rename that stays off-spec", inherited,
			"---\nname: Deep_Research\ndescription: short\n---\n\nbody\n", ErrInvalidSkillName},
		{"rename that removes the name", inherited,
			"---\ndescription: short\n---\n\nbody\n", ErrMissingSkillName},
		{"description grows past the limit", "---\nname: deep_research\ndescription: short\n---\n\nbody\n",
			"---\nname: deep_research\ndescription: " + long + "\n---\n\nbody\n", ErrDescriptionTooLong},
		{"description removed", inherited,
			"---\nname: deep_research\n---\n\nbody\n", ErrMissingDescription},
		{"prior file does not parse gets the creation gate", "not frontmatter",
			"---\nname: deep_research\ndescription: short\n---\n\nbody\n", ErrInvalidSkillName},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateSpecEdit([]byte(tc.current), []byte(tc.next))
			if tc.want == nil {
				if err != nil {
					t.Fatalf("an edit that inherits the file's own departures was refused: %v", err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
		})
	}
	// A conforming rename is allowed by the field gate; whether the new name
	// matches the directory is the write guard's rule, not this one's.
	if err := ValidateSpecEdit([]byte(inherited), []byte("---\nname: deep-research\ndescription: short\n---\n\nbody\n")); err != nil {
		t.Fatalf("a conforming rename was refused: %v", err)
	}
}
```

**Verify**: the focused run → exactly `--- PASS:
TestValidateSpecEditRefusesOnlyWhatTheEditWorsens` then `ok`;
`CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -count=1` → `ok` (every plan-427
test, including `TestCreateRefusesWhatTheSpecRefuses`, stays green:
`ValidateSpecWrite`'s behavior is unchanged);
`grep -c '^func validateSpecFields(' pkg/skill/discover.go` prints **1**;
`grep -c '^func ValidateSpecEdit(' pkg/skill/discover.go` prints **1**.

### Step 2: The write guard reads the file it is asked to change

In `pkg/run/skills.go`, replace the body of `validateSkillWrite` (`:1015-1046`)
from its first line after `skillRootChildDir` through the directory rule with:

```go
	skillFile := filepath.Join(dir, "SKILL.md")
	onDisk, _ := os.ReadFile(skillFile)
	creating := len(onDisk) == 0
	var err error
	if creating {
		err = skill.ValidateSpecWrite(content)
	} else {
		// An edit is judged on what it changes: a skill that arrived off-spec
		// stays editable, a write that makes it worse is refused.
		err = skill.ValidateSpecEdit(onDisk, content)
	}
	if err != nil {
		// The parser's own error, unchanged: it names what is wrong with the
		// file, and the model fixes it rather than being told a story about
		// why it matters.
		return err
	}
	parsed, err := skill.Parse(strings.NewReader(string(content)))
	if err != nil || parsed == nil {
		return err
	}
	slug := filepath.Base(dir)
	name := strings.TrimSpace(parsed.Name)
	renamed := true
	if prior, perr := skill.Parse(strings.NewReader(string(onDisk))); !creating && perr == nil && prior != nil {
		renamed = name != strings.TrimSpace(prior.Name)
	}
	// Exact on creation and on a rename, as the spec states it. A mismatch the
	// file already carried is inherited — the model cannot rename a directory
	// with a file write — and the scan reports it.
	if name != "" && name != slug && (creating || renamed) {
		return fmt.Errorf("frontmatter name %q does not match the skill directory %q: a skill is addressed by the name in its frontmatter, so the two must be spelled the same", name, slug)
	}
```

Leave the builtin-collision block (`:1036-1043`) exactly as it is. Note the
`if name := …` one-liner becomes a plain `if`: the gate now also applies when
the directory is fine but the name was just changed into the file.

Add three tests to `pkg/run/skills_test.go`, after
`TestSkillWriteGuardRefusesAMismatchedDirectoryName`:

```go
// writeExistingSkill writes an installed SKILL.md for dir, so a test can edit
// a file that already carries the frontmatter the edit inherits.
func writeExistingSkill(t *testing.T, root, dir, content string) string {
	t.Helper()
	path := filepath.Join(root, dir, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// A skill that arrived off-spec — the spellings community skills install under
// — is still editable: the model changes the body and keeps the name it found.
// Refusing that left a skill forebrain loads but the model could never fix.
func TestSkillWriteGuardLetsAnEditInheritAnOffSpecName(t *testing.T) {
	for _, dir := range []string{"deep_research", "PDF--Processing"} {
		t.Run(dir, func(t *testing.T) {
			h := newGuardHarness(t)
			path := writeExistingSkill(t, h.root, dir, skillBody(dir, true))
			if err, ran := h.call(t, "write_file", map[string]any{
				"file_path": path,
				"content":   "---\nname: " + dir + "\ndescription: Use this when the release steps matter.\n---\n\n1. do the thing differently\n",
			}); err != nil || !ran {
				t.Fatalf("an edit that inherits the file's own name was refused: %v", err)
			}
		})
	}
	// The same for an over-long description the file arrived with.
	h := newGuardHarness(t)
	long := strings.Repeat("x", 1100)
	path := writeExistingSkill(t, h.root, "release-flow", "---\nname: release-flow\ndescription: "+long+"\n---\n\n1. do the thing\n")
	if err, ran := h.call(t, "write_file", map[string]any{
		"file_path": path,
		"content":   "---\nname: release-flow\ndescription: " + long + "\n---\n\n1. do the thing differently\n",
	}); err != nil || !ran {
		t.Fatalf("an edit that inherits the file's over-long description was refused: %v", err)
	}
}

// Inheriting is not a licence to worsen: a rename is held to the full rule.
func TestSkillWriteGuardRefusesARenameThatStaysOffSpec(t *testing.T) {
	h := newGuardHarness(t)
	path := writeExistingSkill(t, h.root, "deep_research", skillBody("deep_research", true))
	err, ran := h.call(t, "write_file", map[string]any{
		"file_path": path, "content": skillBody("Deep_Research", true),
	})
	if !errors.Is(err, skill.ErrInvalidSkillName) || ran {
		t.Fatalf("a rename to another off-spec name was allowed: %v", err)
	}
	err, ran = h.call(t, "write_file", map[string]any{
		"file_path": path, "content": skillBody("deep-research", true),
	})
	if err == nil || ran || !strings.Contains(err.Error(), "deep-research") || !strings.Contains(err.Error(), "deep_research") {
		t.Fatalf("a conforming rename into the old directory was allowed or misreported: %v", err)
	}
}

// The directory rule is exact where the spec is exact — creation and a
// rename — and inherited where the file already carried the mismatch.
func TestSkillWriteGuardDirectoryRuleIsExactOnCreation(t *testing.T) {
	h := newGuardHarness(t)
	err, ran := h.call(t, "write_file", map[string]any{
		"file_path": filepath.Join(h.root, "Golang-Testing", "SKILL.md"),
		"content":   skillBody("golang-testing", true),
	})
	if err == nil || ran || !strings.Contains(err.Error(), "Golang-Testing") {
		t.Fatalf("a case-only directory mismatch was allowed on creation: %v", err)
	}
	// The same mismatch, inherited: the file exists with both spellings equal
	// to themselves, and an edit that keeps them is allowed.
	path := writeExistingSkill(t, h.root, "Golang-Testing", skillBody("Golang-Testing", true))
	if err, ran := h.call(t, "write_file", map[string]any{
		"file_path": path, "content": skillBody("Golang-Testing", true),
	}); err != nil || !ran {
		t.Fatalf("an edit that inherits a case-only mismatch was refused: %v", err)
	}
}
```

`skills_test.go` already imports `errors`, `strings`, `os`, `path/filepath` and
`pkg/skill` (`TestValidateSkillWriteRefusesAnOffSpecName` uses all of them).

**Verify**: before the guard change, the first and third tests must be red
(the inherited off-spec edit is refused; the case-only creation is allowed);
the second pins behavior that already holds today — the creation gate refuses
both of its writes — and passes before and after. Run
`-run '^TestSkillWriteGuardLetsAnEditInheritAnOffSpecName$|^TestSkillWriteGuardRefusesARenameThatStaysOffSpec$|^TestSkillWriteGuardDirectoryRuleIsExactOnCreation$'`
and record the result. After the change: the guard family → count **11**,
`no tests to run` **0**;
`CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1` → `ok` (the eight
existing guard tests, `TestSkillWriteGuardRefusesABuiltinNameCollision`'s
"existing skill is editable" half and `TestSkillWriteGuardChecksTheEditedResult`
included, unchanged);
`grep -c 'skill.ValidateSpecEdit(' pkg/run/skills.go` prints **1**;
`grep -c 'strings.EqualFold(name, slug)' pkg/run/skills.go` prints **0**.

### Step 3: The "forebrain spelling wins" fixture discriminates both halves

In `pkg/skill/skill_test.go:151`, change the case's frontmatter and want:

```go
			name:        "forebrain spelling wins when both disagree",
			frontmatter: "name: x\ndescription: y\nslash-command: true\nuser-invocable: false\nmodel-invocation: true\ndisable-model-invocation: true",
			wantSlash:   boolPtr(true),
			wantModel:   boolPtr(true),
```

`disable-model-invocation: true` resolves to `false`, so the two spellings now
disagree on `ModelInvocation` too and only the forebrain key's answer passes.

**Verify**: the parser run → `--- PASS: TestParse` count **13**, `no tests to run`
**0**; `grep -cF 'model-invocation: true\ndisable-model-invocation: true' pkg/skill/skill_test.go`
prints **1** and `grep -cF 'model-invocation: false\ndisable-model-invocation: true' pkg/skill/skill_test.go`
prints **0**.

### Step 4: The scan warns from the skill it already parsed; the unused flag goes

In `pkg/skill/discover.go`:

- Make `SpecWarnings` a wrapper and move its body into `specWarnings(parsed *Skill) []string`
  (same issues, same strings, same order; `parsed.Body` and the rune counts
  read the parsed skill, as the body already did):

```go
func SpecWarnings(raw []byte) []string {
	parsed, err := Parse(bytes.NewReader(raw))
	if err != nil || parsed == nil {
		return nil
	}
	return specWarnings(parsed)
}

// specWarnings lists the spec rules a parsed skill breaks without being
// refused; the scan calls it with the skill it just parsed, so a kept skill
// is parsed once per scan, not twice.
func specWarnings(parsed *Skill) []string {
	issues := make([]specIssue, 0, 5)
	for _, value := range parsed.Metadata {
		if _, ok := value.(string); !ok {
			issues = append(issues, specIssue{
				field: "metadata values",
				rule:  `should be strings (quote numbers such as "1.0")`,
			})
			break
		}
	}
	if strings.Count(parsed.Body, "\n")+1 > specBodyLineCap {
		issues = append(issues, specIssue{field: "SKILL.md", rule: "is over the recommended 500 lines"})
	}
	if utf8.RuneCountInString(parsed.Description) > specDescriptionMax {
		issues = append(issues, specIssue{field: "description", rule: "is over the Agent Skills limit of 1024 characters"})
	}
	if utf8.RuneCountInString(parsed.Compatibility) > specCompatibilityMax {
		issues = append(issues, specIssue{field: "compatibility", rule: "is over the Agent Skills limit of 500 characters"})
	}
	if name := strings.TrimSpace(parsed.Name); name != "" && !specSkillName(name) {
		issues = append(issues, specIssue{field: "name", rule: "is not a valid Agent Skills name"})
	}
	out := make([]string, 0, len(issues))
	for _, issue := range issues {
		out = append(out, issue.String())
	}
	return out
}
```

- Drop `warning bool` from `specIssue` and adjust its comment to "one
  departure from the spec; `String()` is the line the log carries".
- In `scanSkillDir`, replace `Warnings: SpecWarnings(raw)` (`:147`) with
  `Warnings: specWarnings(parsed)`.

`logSpecWarnings` keeps calling `SpecWarnings(raw)` — it has only the bytes.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -count=1` → `ok`;
the three scan/log tests → **3**; `grep -c '^func specWarnings(' pkg/skill/discover.go`
prints **1**; `grep -c 'Warnings: specWarnings(parsed)' pkg/skill/discover.go`
prints **1** and `grep -c 'Warnings: SpecWarnings(raw)' pkg/skill/discover.go`
prints **0**; `grep -c 'warning bool' pkg/skill/discover.go` and
`grep -c 'warning: true' pkg/skill/discover.go` both print **0**.

## Test plan

- New cases: the edit gate's rule table in `pkg/skill/discover_test.go`
  (inherit / off-spec rename / name removed / description grows / description
  removed / unparsable prior); three guard tests in `pkg/run/skills_test.go`
  through `h.call` (inherited off-spec name and over-long description are
  editable; a rename is held to the full rule; the directory rule is exact on
  creation and inherited on an existing file).
- Structural pattern: `TestSkillWriteGuardRefusesAMismatchedDirectoryName`
  (`skills_test.go:580`) and `TestSkillWriteGuardRefusesABuiltinNameCollision`'s
  existing-file half (`:611-622`); `TestCreateRefusesWhatTheSpecRefuses`
  (`service_test.go:502`) for the `errors.Is` shape.
- Regression: `pkg/skill`, `pkg/run`, `pkg/turn`, `pkg/tool`, `pkg/gateway`,
  `pkg/tui`, `pkg/architecture`.

## Done criteria

ALL must hold:

- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/skill ./pkg/run ./pkg/turn ./pkg/tool -count=1` exits 0
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -c '^--- FAIL'` prints **4** (the four names under "Commands you will need")
- [ ] `gofmt -l pkg/skill pkg/run` prints nothing; `CGO_ENABLED=1 go vet -tags fts5 ./pkg/skill ./pkg/run` exits 0
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run '^TestSkillWriteGuard' -count=1 -v | grep -c '^--- PASS: TestSkillWriteGuard'` prints **11**, and the same run prints no `no tests to run`
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -run '^TestValidateSpecEditRefusesOnlyWhatTheEditWorsens$' -count=1 -v | grep -c '^--- PASS'` prints **1**
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -run 'TestParse' -count=1 -v | grep -c '^--- PASS: TestParse'` prints **13**, with no `no tests to run`
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/skill -run '^TestPromote' -count=1 -v | grep -c '^--- PASS: TestPromote'` prints **7**
- [ ] `grep -c '^func ValidateSpecEdit(' pkg/skill/discover.go` = 1 and `grep -c 'skill.ValidateSpecEdit(' pkg/run/skills.go` = 1
- [ ] `grep -c 'strings.EqualFold(name, slug)' pkg/run/skills.go` prints 0
- [ ] `grep -cF 'model-invocation: true\ndisable-model-invocation: true' pkg/skill/skill_test.go` = 1
- [ ] `grep -c '^func specWarnings(' pkg/skill/discover.go` = 1; `grep -c 'Warnings: specWarnings(parsed)' pkg/skill/discover.go` = 1; `grep -c 'Warnings: SpecWarnings(raw)' pkg/skill/discover.go` = 0
- [ ] `grep -c 'warning bool' pkg/skill/discover.go` = 0 and `grep -c 'warning: true' pkg/skill/discover.go` = 0
- [ ] `git status --porcelain -- pkg/` lists only the five in-scope files; `pkg/skill/system_assets/` untouched
- [ ] `plans/README.md` row for 433 updated

## STOP conditions

Stop and report back (do not improvise) if:

- `validateSkillWrite` has a third call site (`grep -n 'validateSkillWrite(' pkg/run/skills.go`
  → `:915`, `:959`, plus the definition at `:1015`), or `skillRootChildDir`
  no longer returns the directory whose `SKILL.md` is the written file.
- Any of the eight existing `TestSkillWriteGuard*` tests or
  `TestValidateSkillWriteRefusesAnOffSpecName` is red after Step 2 for a
  reason other than the behavior this plan changes; do not edit an existing
  expectation to make it pass — report the assertion.
- The edit path is reached with a `content` that is not the whole resulting
  file (an `apply_patch` path that passes a diff rather than the result):
  `ValidateSpecEdit` compares whole files.
- `pkg/architecture` reports a failing test other than the four named.
- The fix appears to need a file outside the in-scope list.

## Maintenance notes

- The rule is one sentence: **creation and renames are held to the spec;
  an edit inherits whatever it leaves untouched.** Keep `ValidateSpecWrite`
  and `ValidateSpecEdit` refusing with the same sentences; a third gate is
  not wanted.
- `Create`/`Update`/`DraftPublishable` (pkg/skill/service.go) stay on the
  creation gate and still do not compare the frontmatter name with the
  directory they derive (pre-existing; no first-party UI calls the two API
  handlers, and the scan's "name does not match its directory" warning reports
  it). If the owner wants that closed, it is one `EqualFold`-free comparison
  after `ValidateSpecWrite` in each — its own small plan, because it changes
  an API response.
- A reviewer should scrutinize: that `renamed` is computed from the parsed
  prior file and not from the request's path spelling; that the directory
  rule still applies when the name is changed into a file whose directory was
  fine before; and that `TestSkillWriteGuardRefusesABuiltinNameCollision`'s
  existing-file half was not edited.
- `specWarnings(parsed)` is the one place the read-path warnings are built;
  `logSpecWarnings` (install/pull) still parses from bytes because that is
  all it holds.
- Deferred with a reason: excluding inherited off-spec skills from the scan's
  name-vs-directory warning — the warning is correct (they are off-spec) and
  is logged once per process.
