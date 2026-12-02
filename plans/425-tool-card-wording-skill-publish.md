# 425 — Tool card wording for `skill_publish` (and the failed-tool body), three surfaces

**Status**: DONE (v7, approved after seven review rounds; executed 2026-12-02 by `alibaba/deepseek-v4.1-flash-1017`, tech-lead review APPROVE — see Implementation Status at the end)
**Priority / size / risk**: P1 / M / MED
**Baseline**: dev `375529c8` (owner 2026-12-02: all WIP committed, dispatch from dev; the earlier `403e2c7e` anchors were re-verified on this commit — every §10 excerpt and key line number is unchanged). Working tree at dispatch: no dirty path in §5 scope (only e7's untracked `plans/427`, `plans/428`).
**Owner's words (2026-12-02)**: 「skill_publish工具的消息卡卡头和output区域的UI必须重新设计，改成对用户更加友好的UI，失败消息卡的output区域直接显示失败原因，不要加 tool skill_publish: 这样的冗余啰嗦的废话文案，消息卡头不要直接出现skill_publish工具名，消息卡头必须改成语义化的，说人话的文案」+「web端、vscode插件端和tui端的同类文案问题必须本期一并修复」+「`.claude/skills`、`.agents`、跨工具目录、内置层是 forebrain 读但不版本化的 root 里的技能就不应该显示截图中 skills Draft run-forebrain saved /skills to publish 消息卡，定位根因，本期一并修复」(→ D8: the card is re-checked against the store at emit; the unversioned-root case never produces it in the first place)

## Owner rulings (binding)

| # | Ruling |
|---|---|
| R1 | Header never shows the raw tool name. States: awaiting approval → **`Asking to publish skill <name>`**; approved & running → `Publishing skill <name>`; success → `Published skill <name>` + suffix `v<N>`; failure → `Could not publish skill <name>`; denied/canceled keep the generic `Denied` / `Canceled` (target kept). Chinese table entries for each. |
| R2 | Success body is the human sentence **`v<N> published. It takes effect in the next session.`**; the JSON dump goes. Model-facing tool result (`pkg/run/skills.go:368`) unchanged. Body stays English like every other tool body (trade-off, §3 D4). |
| R3 | **Every** failed tool card, on every surface, shows the bare reason — the `tool <name>: ` prefix is stripped from the user-facing text. Model-facing text keeps it. |
| R4 | `skill_publish` refusals split in **three**: versioned skill present but no draft → **`<name> has no draft to publish`**; nothing owns the name → **`no skill named <name> is installed`**; skill lives in a root forebrain reads but does not version → **`<name> is installed in a read-only skill location. Only skills under <projectRoot>/.forebrain/skills, <workspaceRoot>/skills or <home>/skills can be published here.`** (owner 2026-12-02: the sentence must say *which* locations are version-managed, so the reader knows where to move or recreate the skill; the three paths are `VersionedSkillLayers`, `pkg/skill/versions.go:849-873`, spelled with the service's real `ProjectRoot`/`Workspace()`/`Home`, **omitting any that are empty** — `NewServiceForWorkspace` leaves `ProjectRoot` empty (`service.go:156-158`) and an empty piece would render a blank entry). The `skill` tool's own refusal (`pkg/run/skills.go:200-208`, user-only deliberately indistinguishable) is untouched. |
| R5 | Approval surfaces speak publish: TUI overlay title `Publish skill`, decision lines `✔ You approved publishing <name>` / `✗ You did not approve publishing <name>` / `You canceled publishing <name>`; web/VS Code approval card question `Publish <name> as its next version?` (`要将 <name> 发布为新版本吗？`), buttons `发布` / `不发布` (`Publish` / `Don't publish`). **The handler's `justification` shrinks to the effect sentence** `It takes effect in the next session: this conversation keeps loading the copy it started with.` so the card does not say the question twice (review problem 1). |

Standing UI rules: no `·`/`•` separators; copy cut to what is necessary; zh table entries carry no ASCII letters (`'MCP'` excepted, golden-enforced).

## 1. Why — reproduced

Reviewer probes (now step 0.5 of this plan, kept as real tests) on `403e2c7e`:

```
FAILED    head="Failed to call skill_publish"  status="failed"
          body="**error** (skill_publish)\n\n```\ntool skill_publish: no skill named \"run-forebrain\" is available in this session\n```"
          summary="failed: tool skill_publish: no skill named \"run-forebrain\" is available in this session"
COMPLETED head="Called skill_publish"
          body="output:\n\n```json\n{ \"skill_name\": \"run-forebrain\", \"skill_path\": \"…\", \"skill_version\": 2 }\n```"
          summary="ran skill_publish {\"name\":\"run-forebrain\",\"note\":\"fix driver\"}"
AWAITING  head="Calling skill_publish"  status="awaiting approval"  body=""
INSTALLED-NO-DRAFT (v1 published, draft removed) refusal = "no skill named \"publish-me\" is available in this session"
ABSENT                                refusal = "no skill named \"never-here\" is available in this session"   ← identical
COPIED-DIR-NO-STATE                   version state after Refresh = Current:1 (Refresh bootstraps a `created` v1)
```

Three defects in the owner's card: generic head naming the tool identifier; body repeating the tool name around the one sentence that matters; and the sentence is false — the skill **is** installed. Web/VS Code add a fourth: live shows `step.error` once, reload renders the `**error** (skill_publish)` envelope as markdown → tool name twice.

## 2. Current state (verbatim, `403e2c7e`)

### 2.1 Header vocabulary — shared
`pkg/tool/header_parts.go` `DisplayHeaderParts` (25-607); `skill_publish` has no case → `default` (557-576): `Failed to call` / `Calling` / `Called`, `target = title`. TUI renders `DisplayParts` (`pkg/tui/tool_header.go:42-44` → `render.go:2265`); gateway sends `header` + `header_parts` from the same function (`pkg/gateway/wsevents.go:837-860`); VS Code webview reuses `ToolCallCard.vue` via aliases (`editors/vscode/webview/vite.config.ts:33-35`, `ThreadView.vue:278`). TUI has **no** zh table (`tool_header.go:10-13`); web words actions through `HEADER_ACTION_ZH` (`ai-elements-vue/packages/elements/src/tool/headerWords.ts:14-139`), golden `pkg/tool/testdata/header_actions.json` (`header_parts_test.go:298-318`, `UPDATE_HEADER_ACTIONS=1`), `frontend/src/locales/toolHeader.test.ts:12-20` fails on a missing entry.

### 2.2 Failure envelope and its consumers
`pkg/tool/format.go:175-183` builds `**error** (<tool>)\n\n\`\`\`\n<evt.Error>\n\`\`\``. `evt.Error` has one producer — `pkg/run/orchestration_llm.go:2741-2743` `toolCompletedPayload`: `errText := errorString(err)` — fed by the handler wrapper `2493`: `fmt.Errorf("tool %s: %w", name, err)`. Consumers of that field: display body (format.go:181), `skill` card body (format.go:234), summary (`format.go:367-369` `"failed: " + evt.Error`), gateway `error` (`pkg/tool/notification.go:136` → `server.go:467`), notification hook fallback (`notification.go:205-212`), TUI fanout `CallError` (`reducer.go:1067`), `event.ClassifyToolError` (substring match — safe). The model reads the tool **result string** (`2553-2561`), never the field.

### 2.3 Web reload divergence
`frontend/src/composables/useChatStream.ts:1176-1213 toolStepFromRow` sets `output: display.body` (1200), never `error`; row projection `pkg/gateway/api_extra.go:2458-2482` attaches header/shell_card/file_diff/readable_answer, no error. `TaskDetailView.vue:110-112` renders `row.errorText` for batch rows — also fed from the gateway `error`, benefits from D1/D2, no change of its own.

### 2.4 Success body
Output `{preview_kind:"skill_publish", skill_name, skill_version, skill_path}` (`skills.go:359-368`); `formatGenericToolStep` (`format.go:1470-1511`) renders a JSON dump; the sentence at `skills.go:368` never reaches the card (`toolCompletedPayload` prefers the captured map, 2767-2778).

### 2.5 Approval surfaces
- TUI `pkg/tui/overlays.go`: title switch 547-562 (default `"Tool approval"`); body 743-750 (`Tool: skill_publish` + `approvalInputLines` JSON rows); `Description:` 752-757 and Explain `936-947` print only when `req.Description != ""` — **it is always empty for skill_publish** (`pkg/turn/approval.go:2234-2237 shellApprovalNarrative` returns `"",""` for every non-shell tool; verified), so those lines never appear and are not a change site. Decision lines `pkg/tui/channels.go:365-435 approvalConfirmationText`; generic tail 413-435 says "run skill_publish".
- Web/VS Code: `frontend/src/lib/approvalGates.ts:73-104 approvalFamily` → `'fallback'`; `withRationale` 356-362 prepends `payload.justification`; facts 364-525; question 528-566; labels `usePendingActions.ts:620-668`. i18n zh ~2064-2084, en ~4694-4714; `en: Record<keyof typeof zh, string>` (`index.ts:2653`).
- Handler payload (`skills.go:324-329`): `{name, note, draft_path, justification: "Publish %q as its next version? It takes effect next session: this conversation keeps loading the copy it started with."}`.

### 2.6 Refusal wording and ownership
`skills.go:302-308` one string for every cause. `skillPublishDraftFile` (`400-424`) walks `VersionedSkillRoots` only; a root **owns** the name when `State(name)` has `Current > 0 || HasDraft` **or** its directory `<root>/<name>` exists (406-409). `Refresh` bootstraps a `created` v1 manifest for a copied directory (probe C above), so the directory check is reachable only before a `Refresh` has run — keep it (review problem 5), it costs nothing. `VersionedSkillRoots` (`pkg/skill/versions.go:829-836`) = exactly `<projectRoot>/.forebrain/skills`, `<workspaceRoot>/skills`, `<home>/skills` (`VersionedSkillLayers` 849-873); everything else forebrain reads — `.claude/skills`, `.codex/skills`, `.agents`, cross-tool user dirs, the built-in layer — is loaded, readable, and can never be published. `svc.List()` (`service.go:176`) returns loaded skills with `RootPath` (664-666), which is how D5 tells "loaded from a read-only location" apart from "not installed".

### 2.7 Identity on the step
`loadedSkillIdentity` (`orchestration_llm.go:2461-2483`) knows only `skill`/`read_file`. **Do not add `skill_publish` there**: `Category="skill"` routes into the *load* card four ways — header `Skill <name>` (`header_parts.go:53-63`), body `Loaded from …` (`format.go:166-174`), TUI ✗ (`render.go:2222-2240`, `2316-2340`), web `isSkill` error suppression (`ToolCallCard.vue:300-301`).

## 3. Design

### D1. Strip the prefix at the source (R3)
`pkg/run/orchestration_llm.go`: replace 2493 with a typed wrapper `toolHandlerError{name string; err error}` — `Error()` = `"tool "+name+": "+err.Error()` (unchanged text), `Unwrap()` = `err`. In `toolCompletedPayload`, after `2743`: `var he *toolHandlerError; if errors.As(err, &he) { errText = he.err.Error() }`. The `RequiresActionError` blanking at `2746` stays after it (a gate error is never wrapped); `errors.Is(err, context.Canceled)` at `2383` keeps working through `Unwrap`. `unknown tool %q` (2489) has no prefix.
Every consumer in §2.2 turns clean with no further change. The notification hook's `Error` wording changes for external consumers (review problem 8) — recorded in §4 as a consequence, not a defect.

### D2. Web reload parity (R3 on reload)
- `pkg/tool/format.go`: `FailedToolDisplayReason(body string) (reason string, ok bool)` — the inverse of 175-183 for the shapes `normalizeFailedToolContent` (`render.go:2736-2757`) already accepts: heading+fence, heading+remainder, inline `(**error** (x) text)`.
- `pkg/gateway/api_extra.go:2458-2471`: `meta.Status == "failed"` and the body parses → `m.Error = strings.TrimPrefix(reason, "tool "+meta.ToolName+": ")` (so rows persisted before D1 reload clean too). DTO (2270-2300) gains `Error string \`json:"error,omitempty"\``.
- `frontend/src/lib/api.ts:155-229`: `error?: string`. `useChatStream.ts:1191-1212`: `...(row.error ? { error: row.error } : {})`.

### D3. Header case + version fact (R1)
- `pkg/tool/format.go BuildToolMeta` (239-295): project `SkillVersion int \`json:"skill_version,omitempty"\`` from `evt.Output["skill_version"]` when `tool_name == "skill_publish"` (precedent `ResultLines`/`Preview*`/`PlanOnly`, 254-295). Mirrors: `pkg/tool/notification.go:329-385`, `pkg/event/tool_events.go:63-108`, `notification.go:67-85`, `pkg/gateway/server.go:355-441`, `pkg/gateway/wsevents.go:431-470` (445 precedent), `pkg/tui/notify.go:1600-1660`. Tests per precedent: `format_test.go:3683-3712`, `wsevents_test.go:2360-2385`, `notify_test.go:1162-1182`. **Round-trip test** (review problem 7): a stored `tool_meta_json` carrying `skill_version` rebuilt through **`storedToolRowHeaderParts`/`storedToolRowMeta`** (`wsevents.go:867-892`, the reload path; `toolCallMetaFromWS` at 428-470 is the live mirror and is covered by the mirror test) yields a header with suffix `v<N>` (`wsevents_test.go:2011` precedent).
- `pkg/tool/header_parts.go` — add `strconv` import; insert before `default` (557):
```go
case lower == "skill_publish":
	// A publish card speaks of the skill, never of the tool. The name is
	// the call's own input in every state (a failure's Output is empty);
	// the version is a fact the meta projects from the output.
	switch {
	case isFailed:
		action = "Could not publish skill"
	case hdrStatus(f, "awaiting approval"):
		action = "Asking to publish skill"
	case isRunning:
		action = "Publishing skill"
	default:
		action = "Published skill"
		if v := meta.SkillVersion; v > 0 { suffix = "v" + strconv.Itoa(v) }
	}
	target = InputString(meta, "name")
```
  Not added to `toolStatesOwnCanceledLabel`/`DeniedLabel` (`display_header.go:90-105`) so the generic overwrite (579-586) applies. `HeaderActions()` (711-713 group) gains the four words. `TestHeaderActionsCoverEveryKnownTool` inputs (`header_parts_test.go:207-230`) gain `"skill_publish": {"name":"publish-me","note":"first release"}`. `default` branch untouched → `TestToolDisplayHeaderUnknownToolIsNamedByItsOwnName` (`chat_session_test.go:21094`) stays green.
- `headerWords.ts`: `'Asking to publish skill': '正在请求发布技能'`, `'Publishing skill': '正在发布技能'`, `'Published skill': '已发布技能'`, `'Could not publish skill': '发布技能 … 失败'` (slot precedent line 124).
- Accepted: sub-second `Publishing skill` before the gate flips it to `Asking to publish skill` (started event precedes GuardTool/draft stat/hook, `2336-2348` vs `skills.go:281-330`); distinguishing the approved replay would need another projected fact.

### D4. Success body (R2)
`FormatToolStepResult`: `case "skill_publish"` on completed + no error → `fmt.Sprintf("v%d published. It takes effect in the next session.", version)` (no version → `Published. It takes effect in the next session.`). Add to `toolBodyHasOwnReading` (format.go:4461-4471); note this routes the web body to `ToolAnswerBody` (text) rather than `ToolOutput` — harmless, text-only. Body stays English (trade-off stated in R2).

### D5. Refusal split, three ways (R4)
`skills.go`: `skillPublishDraftFile` → `skillPublishDraft(svc, name) (path, refusal string)`. Walk `VersionedSkillRoots`; a root **owns** the name when `State(name).Current > 0 || HasDraft` **or** `<root>/<name>` is a directory. Owned + no draft / draft without `SKILL.md` → `"%s has no draft to publish"`. No owner → find where the skill *is* loaded from: `svc.List()` (`pkg/skill/service.go:176`; `ListManagedDTO` over every layer's roots, `hub.go:137-149` — unfiltered by origin and **including disabled** skills, entries carry `RootPath` at 664-666); a hit → the read-only-location sentence of R4 with the non-empty roots of `svc.ProjectRoot`/`svc.Workspace()`/`svc.Home` substituted (a disabled alias in a read-only location gets the same sentence: it is installed there, which is the fact the reader needs); no hit → `no skill named %s is installed`. `svc == nil` keeps the "installed" wording (`TestSkillPublishWithoutAServiceRefusesLikeAMissingSkill`).
Tests: update `skills_test.go:1153` (`never-drafted` → `no skill named never-drafted is installed`) and `:1382`; **add** `TestSkillPublishRefusesAnInstalledSkillWithNoDraft` (fixture `publish-me`, publish then remove draft → `publish-me has no draft to publish`; the reviewer's probe), **add** `TestSkillPublishRefusesASkillInAReadOnlyLocation` — the cross-tool roots come from `UserSkillRoots()` → `os.UserHomeDir()` (`pkg/skill/roots.go:66-83`), **not** the service's `Home`, so the test must `t.Setenv("HOME", home)` before writing `<home>/.claude/skills/x/SKILL.md` and calling `Refresh`; assert the sentence starts `x is installed in a read-only skill location` and names `<workspace>/skills`, **add** `TestSkillPublishRefusesACopiedDirectoryBeforeRefresh` (directory only → `has no draft`, keeps the 406-409 branch honest). Baseline 24 → **27**.

### D6. Approval surfaces (R5)
- `pkg/run/skills.go:328` justification → `"It takes effect in the next session: this conversation keeps loading the copy it started with."` The handler's own justification contains no "next version" any more; `TestSkillPublishAsksThenPublishesOnApproval` (`skills_test.go:1168`) asserts `next session` — still true.
- TUI `pkg/tui/overlays.go`: `isSkillPublishApproval(req)` beside `approvalToolName` (1929-1942); title switch (547-562, memory-note precedent 556-557) → `Publish skill`; body branch (671-701 precedent) → `Publish <name> as its next version` + `Note: <note>` (no JSON rows); Explain (920-927 precedent) same first line + the effect sentence, **and the branch must skip the unconditional `Sandbox: %s (%s)` line at 941-949** — that line prints `n/a (n/a)` for every tool and is the one residue a publish panel would otherwise show (review round 2, problem 1). `Description:` (752-757, 938-940) prints only when non-empty and **is always empty for skill_publish** (`pkg/turn/approval.go:2234-2237 shellApprovalNarrative` returns `"",""` for non-shell; verified) — not a change site. Final panel: title `Publish skill`; body `Publish run-forebrain as its next version` / `Note: fix driver` / effect sentence; Explain repeats those and nothing else. Tests assert the **rendered pane** (copy `chat_session_test.go:4242`, `:3197`), with an explicit `!strings.Contains(pane, "Sandbox:")`.
- `pkg/tui/channels.go approvalConfirmationText` (365-435): `skill_publish` branch after the memory-note branch (409-411) writing Approved / Denied / **Cancelled** (`You canceled publishing <name>` — the generic tail would leak the tool name).
- Web `approvalGates.ts`: `approvalFamily` → `'skill_publish'`; `familyFacts` → `note` as the one fact; `approvalQuestion` (553-554 precedent) → `t('chat.approvalSkillPublishQuestion', { name })`; `withRationale` keeps prepending the (now effect-only) justification. `usePendingActions.ts:620-668`: accept → `t('chat.approvalSkillPublishAccept')`, cancel → `t('chat.approvalSkillPublishDecline')`. Keys zh first then en: question `要将 {name} 发布为新版本吗？` / `Publish {name} as its next version?`; accept `发布` / `Publish`; decline `不发布` / `Don't publish`. `ApprovalCard.vue:42-53` + `ToolCallCard` via `approvalGateOf` (574-578) — one change, two cards, two surfaces. Tests: `approvalGates.test.ts` (copy ~306 memory-note case), a decision-label case.

### D7. Summary label (persisted, cheap)
`format.go toolInvocationNamedLabel` (2857-2931): `case "skill_publish"` → `publish skill <name>`. Not drawn on cards today; the stored summary stops reading `ran skill_publish {…}`.

### D8. The "Draft … saved /skills to publish" hint (owner 2026-12-02, second screenshot)
**Root cause.** `pkg/tui/chat_turn.go:280-283` records a skill name whenever a completed write step carries `output.skill_draft` (`file_tools.go:1126`/`1376`, which also emits `draft_path`), and `emitSkillDraftNotes` (`pkg/tui/skills_versions.go:1083-1092`) prints one `skills` card per recorded name at turn end (`chat_session.go:2453`, `chat_turn.go:944`) **without looking at the draft again**. Three ways that card is false when it lands:
1. *Stale on arrival* (this session's transcript): the draft was published or discarded within the same turn — here `rm -rf .drafts` + a hand publish — and the hint still said "to publish".
2. *Empty instruction*: the hint promises `/skills` can publish; a draft whose `SKILL.md` is missing, or whose content fails the publish gate (`pkg/skill/service.go:876-898 validateDraftForPublish`: description required, parseable frontmatter, frontmatter name = directory name), leads to a panel that refuses.
3. *Location*: a skill in a read-only location can never be published — but this case **never produces the hint in the first place**: writes into unversioned roots are not redirected (`ResolveDraftTarget` walks `VersionedSkillRoots` only, `versions.go:928-979`), `res.Draft == nil`, no `skill_draft` output. The hint's only source is a versioned root, so the fix is a re-check at emit, not a root filter. (Web/VS Code have no equivalent card: `emitSkillDraftNotes` is TUI-only; the web `/skills` panel lists drafts itself.)
**Fix — use the seam the step already carries (owner 2026-12-02: validation included, copy parenthesised).**
- **The step must carry the draft directory, not the written file.** `output.skill_draft.draft_path` is `DraftTarget.Target` = `filepath.Join(draftDir, rest)` (`pkg/skill/versions.go:904-909`, `972-974`) — `<draftDir>/SKILL.md` for the SKILL.md write, `<draftDir>/scripts/x.sh` for a sub-file write — so no string rule on it recovers the directory for a sub-file write. Add `draft_dir` to the `skill_draft` output at both emitters (`pkg/tool/file_tools.go:1126-1129` and `1376-1379`): `filepath.Join(res.Draft.Root, ".drafts", res.Draft.SkillName)` (the three fields `DraftTarget` already carries; `draftsDirName` is unexported in `pkg/skill`, so the literal `.drafts` is spelled where `pkg/tui/skills_versions.go:31` already spells it as `tuiSkillDraftsDir` — reuse that constant via the same spelling, no new export). Keep `draft_path` for the model-facing note. Both keys ride the same `skill_draft` map the model reads as its write result, so `draft_dir` is model-visible as well — harmless (a path it was already told in the note) and useful to a model that wants the directory.
- `skillDraftNameFromStep` → `skillDraftSavedFromStep(output) (skillDraftNote, bool)` returning `{Name, DraftDir}` from `output.skill_draft.{skill,draft_dir}`. **`draft_dir` absent → not a note, no fallback** (owner's standing rule: no defensive code for an impossible case — the field is produced and consumed in one process; and a `draft_path`-derived fallback would silently reintroduce the round-4 defect). `skillDraftNotes []skillDraftNote`. (`noteSkillDraftSaved` keeps its dedupe by name.)
- `pkg/skill/service.go`: export **`DraftPublishable(draftDir string) error`** = the body of `validateDraftForPublish` minus `EnsureDraft` (never create a draft from a hint check): `<draftDir>/SKILL.md` readable, `ValidateSkillContent`, parse, frontmatter-name match against `filepath.Base(draftDir)` (the draft directory is named after the skill). `validateDraftForPublish` becomes `EnsureDraft` + `DraftPublishable(draft)` so the gate and the hint share one rule.
- `emitSkillDraftNotes`: for each note, `skill.DraftPublishable(note.DraftDir) == nil` → emit; else silent. No service, no root walk.
- Copy per the standing rule (owner 2026-12-02, "加括号"): `Draft <name> saved (/skills to publish)`.
**Tests** (`pkg/tui/skills_versions_test.go`): the existing `TestSkillDraftNameFromStep` (71-82) calls the helper directly and asserts a `string` — renaming it to `skillDraftSavedFromStep(output) (skillDraftNote, bool)` breaks its compilation, so **rewrite that test to the struct form first** (keep its three assertions: nil output → `ok=false`; output without `skill_draft` → `ok=false`; name extracted), then **add** the `draft_dir`-missing case (`skill` + `draft_path` only → `ok=false`) and cases a–e. Fixture for a–e: `skillPublishFixture` lives in `pkg/run` and is unreachable — build it locally — the store alone is enough (`EnsureDraft` is a `VersionStore` method and `emitSkillDraftNotes` consults no service): `workspace := filepath.Join(t.TempDir(), "workspace")`, `draft, _ := skill.VersionStore{Root: filepath.Join(workspace, "skills")}.EnsureDraft(name)`, write `SKILL.md` into the returned directory (`service_test.go:435` shows the service shape should a case ever need a project layer): (a) draft directory removed after the step → no card (the transcript's case; red today); (b) draft present, no `SKILL.md` → no card; (c) draft present, `SKILL.md` without `description` → no card; (d) valid draft → exactly one card, text `Draft <name> saved (/skills to publish)`; (e) **a sub-file write** (`<draftDir>/scripts/x.sh`) recorded from an `output.skill_draft` with `draft_dir` → same verdict as (d) (the case a `draft_path`-derived directory would have got wrong). Plus `pkg/skill`: `DraftPublishable` on a valid draft → nil, on each of the three failures → the gate's error. Plus `pkg/tool/file_tools_test.go` (a **new** case — that file has no draft-redirect tests today): a write redirected into a draft emits `skill_draft.draft_dir == <root>/.drafts/<name>` for both the `write_file` and `edit_file` emitters.
Check: `go test -tags fts5 ./pkg/tui ./pkg/skill -run 'SkillDraftNotes|DraftPublishable'`.

## 4. Out of scope / consequences recorded
- Model-facing texts (result string prefix, `RejectedStopText`, the model's double `Error executing tool 'x': tool x: …` — pre-existing).
- `skill` tool refusal wording; `Description`/`Description: tool x` payload fields (not rendered).
- Tool-body i18n across tools (R2 trade-off).
- Notification hook `Error` field now carries the bare reason for external consumers — intended consequence of D1.
- Old persisted rows keep their envelopes; D2 cleans the reason they reload with.
- R4's read-only sentence names three local paths in a card body and in the model-facing result; accepted under the ruling (the reader needs the locations), recorded here as a disclosure of local layout.

## 5. Files to change
Go: `pkg/run/orchestration_llm.go`, `pkg/run/skills.go`, `pkg/skill/service.go` (D8 `DraftPublishable`), `pkg/tool/format.go`, `pkg/tool/header_parts.go`, `pkg/tool/testdata/header_actions.json` (regen), `pkg/tool/file_tools.go` (D8 `draft_dir` on both `skill_draft` emitters), `pkg/tool/notification.go`, `pkg/event/tool_events.go`, `pkg/gateway/server.go`, `pkg/gateway/wsevents.go`, `pkg/gateway/api_extra.go`, `pkg/tui/notify.go`, `pkg/tui/overlays.go`, `pkg/tui/channels.go`, `pkg/tui/skills_versions.go` (D8), `pkg/tui/chat_turn.go:280-283` (D8 call site: `skillDraftNameFromStep` → `skillDraftSavedFromStep`; clean in the working tree, no §7 coordination needed).
TS/Vue: `ai-elements-vue/packages/elements/src/tool/headerWords.ts`, `frontend/src/lib/approvalGates.ts`, `frontend/src/composables/usePendingActions.ts`, `frontend/src/lib/api.ts`, `frontend/src/composables/useChatStream.ts`, `frontend/src/locales/index.ts`.
Tests: `pkg/run/skills_test.go`, `pkg/run/orchestration_llm_test.go`, `pkg/tool/format_test.go`, `pkg/tool/header_parts_test.go`, `pkg/tool/file_tools_test.go` (D8 `draft_dir`), `pkg/tool/notification_test.go` / `pkg/event` meta tests, `pkg/gateway/wsevents_test.go`, `pkg/gateway/api_extra_test.go`, `pkg/tui/chat_session_test.go`, `pkg/tui/notify_test.go`, `pkg/tui/skills_versions_test.go` (exists — append; `pkg/tui` sits at 33/34 production files, so no new production file may be added to it), `pkg/skill/service_test.go`, `frontend/src/lib/approvalGates.test.ts`, `usePendingActions` test, `frontend/src/composables/useChatStream.test.ts`. `toolHeader.test.ts` unchanged, must pass.
Not touched: `pkg/tui/render.go`, `pkg/tui/tool_header.go`, `ToolCallCard.vue`, `ToolOutput.vue`, `ToolHeader.vue`, `TaskDetailView.vue`, anything under `editors/vscode/`.

## 6. Steps (each ends with a check; project stays usable between steps)

0. **Baseline gates on the working tree**: `gofmt -l cmd pkg third_party plugins`; `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool ./pkg/run ./pkg/tui ./pkg/gateway -count=1`; `cd frontend && pnpm typecheck && pnpm exec vitest run`; `cd editors/vscode/webview && pnpm typecheck && pnpm exec vitest run`. Record pass counts. (`-tags fts5` is mandatory: without it `TestSkillPublishRefusalWithoutWordsStopsTheTurnAndWritesNothing` is a false red.)
0.5. **Red before green** — turn the reviewer's probes into permanent tests and watch them fail where they can:
   - `pkg/tool/format_test.go` `TestSkillPublishCardStates`: the three `StepEvent`s of §1, built **with a bare `Error`** (`run-forebrain has no draft to publish`, i.e. what D1 will hand the layer) so the test pins what `format.go`/`header_parts.go` owe and not what D1 owes: failed head `Could not publish skill run-forebrain`, body = the bare reason; completed head `Published skill run-forebrain` suffix `v2`, body `v2 published. It takes effect in the next session.`; awaiting head `Asking to publish skill run-forebrain`. Red today on the head strings and the body sentence (`Called skill_publish`, `output:\n\n\`\`\`json…`). The R3 prefix strip itself is proven by step 1's `toolCompletedPayload` test (the layer never strips — `format.go:177-182` writes `evt.Error` verbatim) and by step 11.
   - `pkg/run/skills_test.go` `TestSkillPublishRefusesAnInstalledSkillWithNoDraft` (→ `publish-me has no draft to publish`) and `TestSkillPublishRefusesASkillInAReadOnlyLocation` (→ the read-only sentence). Red today: both answer `no skill named "…" is available in this session` (§1).
   Check: the three tests **fail** with exactly those strings.
1. **D1** wrapper + strip + test (`orchestration_llm_test.go`: handler `boom` → step `Error == "boom"`, result text still `tool x: boom`; `RequiresActionError` still blanks `Error`; `context.Canceled` still `errors.Is`). Check: `go test -tags fts5 ./pkg/run -run 'TestToolCompletedPayload|TestExecuteToolHandler'`; `grep -c '"tool %s: %w"' pkg/run/orchestration_llm.go` = 0.
2. **D5** three-way refusal + tests (update 2, add 3 incl. the copied-directory one). Check: `go test -tags fts5 ./pkg/run -run 'SkillPublish|SkillTool|UserOnly'` green (baseline 24 → 27).
3. **D3 meta** `SkillVersion` + six mirrors + round-trip test through **`storedToolRowHeaderParts`/`storedToolRowMeta`** (`pkg/gateway/wsevents.go:867-892` — the reload path; `toolCallMetaFromWS` at 428-470 is the live path and is covered by the mirror test): a stored `tool_meta_json` carrying `skill_version` rebuilds a header with suffix `v<N>` (`wsevents_test.go:2011` precedent). Check: `go test -tags fts5 ./pkg/tool ./pkg/event ./pkg/gateway ./pkg/tui -run 'ToolMeta|ToolCallMeta|SubagentToolStep|BuildToolMeta|StoredToolRow'`.
4. **D3 zh table** in `headerWords.ts`. Check: `cd frontend && pnpm exec vitest run src/locales/toolHeader.test.ts` green (unchanged golden — this is additive, nothing red yet).
5. **D3 header case** + `strconv` + `HeaderActions` + `UPDATE_HEADER_ACTIONS=1 go test ./pkg/tool -run TestHeaderActionsGolden` + cover-test input. Check: `go test -tags fts5 ./pkg/tool -run 'TestHeaderActions|TestDisplayHeaderParts|TestSkillPublishCardStates'` — the golden is 118 → 122 and step 0.5's header assertions flip green; the frontend golden stays green because step 4 already added the words.
6. **D4 + D7** body, `toolBodyHasOwnReading`, label. Check: step 0.5 body assertions green; `go test -tags fts5 ./pkg/tool -run 'FormatToolStepResult|DisplayHeader|SkillPublish'`.
7. **D2** parser + row error + DTO + `api.ts` + `toolStepFromRow` + tests (parser three shapes + prefix strip; `api_extra_test` failed row has `error`, completed row has none; `useChatStream.test` failed row and live payload yield equal `step.error`). Check: `go test -tags fts5 ./pkg/gateway -run 'ToolRow|ToolDisplay|MessageRecord'`; `pnpm exec vitest run src/composables/useChatStream.test.ts`.
8. **D6 TUI**: `skills.go:328` justification; overlay title/body/Explain; confirmation lines incl. cancel; tests. Check: `go test -tags fts5 ./pkg/tui -run 'Approval|Overlay|Confirmation'`; `go test -tags fts5 ./pkg/run -run TestSkillPublishAsksThenPublishesOnApproval` (asserts `next session`, still true).
9. **D6 web**: family/facts/question/labels + i18n keys + tests. Check: `pnpm typecheck`; `pnpm exec vitest run src/lib/approvalGates.test.ts src/composables/usePendingActions.test.ts`; `cd editors/vscode/webview && pnpm typecheck && pnpm exec vitest run`.
9.5. **D8 hint re-check** (four files: `pkg/skill/service.go`, `pkg/tool/file_tools.go`, `pkg/tui/skills_versions.go`, `pkg/tui/chat_turn.go:280-283`): `pkg/skill` exports **`DraftPublishable(draftDir string) error`** and `validateDraftForPublish` becomes `EnsureDraft` + it; `pkg/tool/file_tools.go:1126-1129` and `1376-1379` add **`draft_dir`** (`filepath.Join(res.Draft.Root, ".drafts", res.Draft.SkillName)`) to the `skill_draft` output — `draft_path` stays (it is the written *file*, unusable as a directory); `skillDraftSavedFromStep` records `{Name, DraftDir}` from `draft_dir`; `emitSkillDraftNotes` emits only when `DraftPublishable(note.DraftDir) == nil`; copy parenthesised. Tests: **rewrite** the existing `TestSkillDraftNameFromStep` (71-82) to the struct form — it asserts a `string` and would otherwise fail to compile before any new case runs — then TUI cases **a–e** (e = a sub-file write), `pkg/skill` gate cases, and a **new** case in `pkg/tool/file_tools_test.go` asserting `skill_draft.draft_dir` on a redirected write (that file has no draft tests today — do not "extend" what is not there). Check: `go test -tags fts5 ./pkg/tui ./pkg/skill ./pkg/tool -run 'SkillDraftNotes|DraftPublishable|ValidateDraft|SkillDraft'`; red first — the "draft removed" case emits a card today. A green run with `draft_path` instead of `draft_dir` is the failure mode: the hint would be silently dead for every draft, so the executor must see case (d) and (e) emit exactly one card. A missing `draft_dir` is likewise a **silent skip, never a repair** — there is no fallback by design.
10. **Full gates** = step 0. Check: all green; `pkg/architecture` gains no failure from this change (no new files).
11. **Real run** (driver.sh, isolated `FOREBRAIN_RUN_WORK`/`SESSION`/`PORT`; `driver.sh` is committed in `375529c8` with the `$SKILL`-dir fix, use it as is): fake provider mode `reply` with a script that emits a `skill_publish` call for a name with no draft. Expected TUI: `● Could not publish skill never-drafted` / `never-drafted has no draft to publish`, `$D screen | grep -c skill_publish` = 0. Approval path: create a real draft under the isolated home's workspace skills, call again → overlay titled `Publish skill`; Enter → `✔ You approved publishing <name>` and `● Published skill <name> v1` + body; Esc → `You canceled publishing <name>`. Web: `gateway start` on the same home, reload the chat → the failed card shows the bare reason once. If the fake provider cannot script a tool call for `skill_publish`, say so in the Implementation Status and leave the TUI card to the unit tests; do not fake it.

## 7. Working-tree coordination (STOP 5's real set)
**Superseded 2026-12-02**: the owner committed all WIP before dispatch (dev `375529c8`); the executor's worktree starts from that commit and no file in §5 is held by another agent. STOP 5 therefore has nothing to fire on unless a *new* WIP appears in the main tree while the executor runs — in that case the executor stays inside its worktree (it never edits the main tree) and the reviewer handles the merge question. `git status --porcelain` at dispatch: only e7's untracked `plans/426–429`.
## 8. STOP conditions
1. §2/§10 excerpt content mismatch — stop, re-anchor.
2. Golden cannot be regenerated, or the TS golden is red after step 5 — stop.
3. D1 breaks `errors.Is(context.Canceled)` at 2383 or the `RequiresActionError` blanking — stop, the wrapper lost its chain.
4. `TestToolDisplayHeaderUnknownToolIsNamedByItsOwnName` red — the `default` branch was touched; revert that part.
5. A shared file in §7 needs editing and the holding agent has not acked — stop and coordinate.
6. `pkg/architecture` reports a **new** failure attributable to this change — stop.
7. Step 11's fake provider cannot script a `skill_publish` call — report it, do not fake the run.

## 9. Done criteria
- Step 0.5's tests exist, were seen red with the §1 strings, and are green at the end; the three-sentence card reads on all three surfaces: head `Could not publish skill <name>`, body `<name> has no draft to publish`, tool name absent.
- Golden + zh table carry the four actions; `SkillVersion` round-trips from a stored row.
- Web live and reload show the same failed card for any tool (D2 test).
- The "Draft … saved" hint appears only for a draft directory that exists **and passes `DraftPublishable`** at turn end (D8 tests a–e); the transcript's stale card (draft removed in-turn) is the red case.
- No file outside §5 changed; no new production file; step-0 gates green at step 10.

## 10. Content baseline (drift check anchors)
- `pkg/run/orchestration_llm.go:2493` `return execution.Result, nil, execution.Timing, fmt.Errorf("tool %s: %w", name, err)`; `:2743` `errText := errorString(err)`.
- `pkg/run/skills.go:307` `return "", fmt.Errorf("no skill named %q is available in this session", name)`; `:328` justification starts `Publish %q as its next version?`.
- `pkg/tool/format.go:177-182` `**error** (` … `\`\`\``; `:368` `return "failed: " + truncateSummary(errText)`.
- `pkg/tool/header_parts.go:557-576` default branch `Failed to call` / `Calling` / `Called`; `:711-713` `"Loading skill", "Skill",` / `"MCP",`.
- `pkg/gateway/api_extra.go` target regions 2270-2300 (row DTO) and 2458-2482 (row projection) — content per `git show 403e2c7e:pkg/gateway/api_extra.go`.
- `frontend/src/composables/useChatStream.ts:1200` `output: display.body,`.
- `frontend/src/lib/approvalGates.ts:103` `return 'fallback'`.
- `pkg/tui/overlays.go:561` default title `"Tool approval"`; `pkg/tui/channels.go:413-435` generic confirmation tail.

## 11. Maintenance notes
- Reviewer must scrutinize D1's ordering inside `toolCompletedPayload` and the six `ToolMeta` mirrors (a missed mirror compiles, silently drops the version on one surface — the round-trip test is the guard).
- The user-only leak: an installed user-only skill **inside a versioned root** with no draft is told "has no draft to publish" (R4 branch 1); one in a read-only location gets the read-only sentence (branch 3). Accepted under R4; revisit if the `skill` tool's indistinguishability should extend here.
- D4's English body is the entry point if tool bodies get i18n later.
- Deferred: other tools' summary labels, notification hook title, old-row envelope cleanup beyond the reason.

## Implementation Status

**Verdict**: APPROVE (tech lead review, 2026-12-02). **Merged to dev `02d773a0`** (owner 2026-12-02: 「合并回主树dev，再删除worktree和同名分支」) — the parallel agents' WIP (70's present_files card rewording + e7's plans 426–430) was first committed as-is as `1908ee04` per the owner's standing rule, 425 rebased onto it (one real conflict: `header_actions.json` sorted golden + `header_parts_test.go` cover-test inputs — both sides kept, golden regenerated from the merged `HeaderActions()` = 122 entries), merged-state gates re-run green in the worktree (gofmt/vet, Go six packages, frontend typecheck + 1700 tests, webview typecheck + 139 tests), then `--ff-only` into dev (`1908ee04..02d773a0`). Worktree `.worktrees/exec-425-skill-publish-card` and branch removed.
**Worktree**: (removed) `.worktrees/exec-425-skill-publish-card`, branch `exec-425-skill-publish-card`, 10 commits `78a77d11..02d773a0` after rebase (original `ccb66292..d16c068c` off `375529c8`). Not pushed.
**Executor**: alibaba/deepseek-v4.1-flash-1017 (one round, no revisions needed).

### Scope
40 files, all in §5 except two, both judged in-scope on merit (undocumented in the report's FILES CHANGED list but explained under NOTES / necessary consequences of D8):
- `pkg/tui/chat_session.go` (+12/−12): the `skillDraftNotes []string` field it owns becomes `[]skillDraftNote`. §5's "not edited by this plan" was the plan's own error (the field definition lives there; D8 cannot change the type without touching it).
- `pkg/tool/skill_catalog.go` (+4) and `skill_catalog_test.go` (+2/−2): `tool.SkillDraftTarget` gains `Root`, which D8's `draft_dir` expression needs; the tool-side port struct did not carry it. The alternative — a path rule on `draft_path` — is exactly what the plan rejects for sub-file writes. Declared deviation, accepted.
No new production files. Working tree clean at review.

### Checks (reviewer's own run in the worktree)
- gofmt: clean. go vet (tool/run/skill/gateway/tui/event): clean.
- Go full suites: pkg/tool 26.0s, pkg/run 51.0s, pkg/skill 18.6s, pkg/gateway 18.2s, pkg/event 1.4s, pkg/tui 214.4s — all ok.
- frontend: typecheck ok; vitest 203 files / 1697 tests ok. editors/vscode/webview: typecheck ok; 12 files / 139 tests ok.
- pkg/architecture: the same four pre-existing failures as dev `375529c8` plus `TestWebBuildLoadsNoExternalAsset` (a fresh worktree has no `pkg/gateway/dist`) — no new failure; STOP 6 does not fire.
- Red/green, D1: with `errors.As(err, &handlerErr)` short-circuited to false, `TestToolHandlerErrorKeepsTheModelTextAndBaresTheReason` fails with `card reason = "tool explode: boom", want the bare reason`; restored, shasum identical to HEAD.
- Red/green, D8: with the `DraftPublishable` re-check short-circuited, `TestSkillDraftNotesFollowTheDraftOnDisk` fails at `skills_versions_test.go:307` (a removed draft still emits the hint); restored, shasum identical to HEAD.
- Test audit: `TestSkillPublishCardStates` asserts action/target/suffix/body verbatim for all three states plus the stored summary; `TestFailedToolDisplayReasonReadsTheEnvelopeBack` is table-driven with exact `want`s; `api_extra_test` seeds a failed row, a published row and a legacy `tool x:`-prefixed row and asserts `rows[0].Error == "never-drafted has no draft to publish"`; `useChatStream.test.ts` asserts `reloaded.error === live.error` and `output` carries no `tool skill_publish:` prefix. Nothing asserts nothing.
- Real run (driver.sh, isolated `/tmp/fb-425-review`, port 8793, binary built from the worktree):
  - failed: `● Could not publish skill never-drafted` / `└ no skill named never-drafted is installed` — no tool name on the card.
  - gate: card `○ Asking to publish skill publish-me`; overlay `Publish skill` / `Publish publish-me as its next version` / `Note: fix driver` — no `Tool:` line, no JSON rows, no `Sandbox: n/a`.
  - approve: `✔ You approved publishing publish-me` / `● Published skill publish-me v1` / `└ v1 published. It takes effect in the next session.`
  - Esc: `✗ You canceled publishing publish-me`; card head `Canceled publish-me` (generic overwrite kept by design).
  - stored row (sqlite on the isolated home): model-facing `content` keeps `Error executing tool 'skill_publish': tool skill_publish: …` (R3: model side untouched); the display part's `body` is the envelope with the **bare** reason, `summary` is `failed: no skill named ghost is installed`, `invocation` is `publish skill ghost` — D1's three consumers and D7 all clean.
  - Web reload (D2): covered by the Go row test and the frontend parity test above plus the executor's own `GET /messages` run; the reviewer did not re-launch the gateway (the driver's `serve` address/token were not read in time; the three other pieces of evidence agree).

### Deviations recorded
- Step 0.5's failed-body assertion was narrowed from "bare reason, tool name absent" to "reason present, no `tool <name>:` prefix": `format.go` still writes the `**error** (name)` heading by design (D2 is its documented inverse), and each surface strips that heading on the way in. Correct call.
- Step 11's `screen | grep -c skill_publish = 0` is not achievable with the harness: the fake provider writes the assistant text `calling skill_publish` itself. The card lines and the stored row carry no tool name — which is the actual criterion.
- `pnpm install --frozen-lockfile` runs in `frontend/` (the workspace root), not the repo root; `driver.sh`'s `model_seed.sh` lookup still names `.claude/skills/run-forebrain/` (fixed on dev by the earlier `$SKILL` commit, but this worktree predates nothing — the executor symlinked it temporarily and removed the symlink; tree clean).

### Not done / left to the owner
- Merge (expected trivial sorted-list conflicts with agent 70's present_files work in `header_actions.json` / `headerWords.ts`; regions otherwise disjoint).
- Human look at the web/VS Code approval card in a real browser (the unit tests and the gateway row test cover it; no screenshot was taken).
- Deferred as planned: tool-body i18n (D4 body stays English), other tools' summary labels, notification hook title, old-row envelope cleanup beyond the reason text.
