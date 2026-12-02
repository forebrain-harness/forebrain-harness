# Plan 432: A compaction preserves only the skills the conversation activated, whole, and keeps them out of memory

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan in
> `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**:
> `git diff --stat a8f15653 -- pkg/llm/llm.go pkg/assembly/service.go pkg/assembly/service_test.go pkg/memory/pipeline.go pkg/memory/pipeline_test.go`
> and `git status --porcelain -- pkg/llm pkg/assembly pkg/memory`. Both must be
> empty. Parallel WIP elsewhere in the tree is not yours. Content mismatch
> against the excerpts below IS a STOP condition; moved line numbers alone are
> not (grep the symbol, not the line).
>
> **Coordination**: plan 433 (`433-skill-write-gate-inherits-what-it-finds.md`)
> runs in its own worktree at the same time and touches `pkg/skill` and
> `pkg/run/skills*.go` only. The two plans share no file; nothing 433 does can
> make a command here red. If a file this plan owns changes for a reason that
> is not one of your steps, stop and report.

## Status

- **Priority**: P1
- **Effort**: S–M
- **Risk**: MED (touches the compaction replacement that resume, replay and
  the context gauge read, and the transcript the memory extraction reads)
- **Depends on**: none (follows plans/429-compaction-keeps-skill-instructions.md,
  which is on dev as `d994df28`/`c96c4715`)
- **Category**: security / correctness
- **Planned at**: commit `a8f15653`, 2026-12-02
- **State**: implemented, approved and **merged** — owner's instruction
  "合并回主树dev分支，再删除worktree和同名分支" was carried out:
  `--ff-only` `a8f15653..3f4b09b9` on `dev`, then the worktree
  `.worktrees/exec-432-skill-preservation-boundaries` and its same-named
  branch were deleted. Not pushed. Merged-state gate re-run in the main
  checkout: `gofmt` silent, `go vet ./...` exit 0,
  `pkg/llm pkg/assembly pkg/memory pkg/run pkg/turn pkg/skill pkg/tool
  pkg/gateway` all `ok`, `pkg/architecture` exactly the four pre-existing
  failures, and the focused counts 10 / 11 / 1.
- **Implementation**: worktree `.worktrees/exec-432-skill-preservation-boundaries`,
  branch `exec-432-skill-preservation-boundaries`, commits `1bbae04b`
  (memory transcript), `d6a0164e` (sources + whole blocks), `3f4b09b9`
  (short-circuit), each step gated by its own verification. Five files,
  +219/−44 — exactly the in-scope list.
- **Verdict**: APPROVE (reviewer's own runs in the worktree). Every done
  criterion passes: `./pkg/llm ./pkg/assembly ./pkg/memory ./pkg/run ./pkg/turn`
  all `ok`; `pkg/architecture` exactly the four pre-existing `--- FAIL` and no
  fifth (also the baseline on the untouched tree); `gofmt -l` silent, `go vet`
  exit 0; `^TestPreservedSkill` **10** PASS with `no tests to run` **0**;
  the memory case **1** PASS; `llm.PreservedSkillLead` = 1 in `service.go` and
  1 in `pipeline.go`, and the literal itself 0 in both; `skillToolName` = 3;
  the old first-closing-tag pairing = 0; the Step 3 condition on one line;
  `git status --porcelain -- pkg/` empty.
- **Root cause reproduced, not assumed**: with `pkg/assembly/service.go`
  restored to `a8f15653` through `go test -overlay` (no source touched), the
  three tests fail with exactly the plan's symptoms — `a tool result became a
  preserved skill message` (a `shell`/MCP result), `the body was cut at the
  closing tag it contains`, `a summary that quotes the marker suppressed
  preservation` — while `TestPreservedSkillIgnoresALeadLineTheUserTyped`
  passes on the old code, as the plan said it would. The five plan-429 tests
  stay green unchanged, and no existing expectation was edited.
- **Deviation**: none. The executor added two proofs of its own (removing the
  memory filter turns the new memory test red; removing `msg.IsMeta` turns the
  user-typed-lead test red) and changed no assertion.

## Why this matters

Plan 429 made a compaction re-attach the `<skill>` blocks the conversation
activated, so the model keeps its skill instructions after the history is
summarized. Four things about how it recognizes and re-reads those blocks are
looser than the design intends, each reproduced on `a8f15653` with a
`-overlay` probe (no source touched):

1. **Any tool result that opens with `<skill>` counts as an activation**
   (`pkg/assembly/service.go:847-848`). The check is a text prefix on the
   role, not on the tool that produced the result. `read_file` prefixes line
   numbers so it cannot trigger, but shell stdout (`pkg/tool/shell_tool.go:641`
   returns `res.Stdout` as-is) and MCP tool results can: a file or a web
   response that begins with a rendered block, read once, is re-attached after
   compaction under the line "These skills are active in this conversation;
   their instructions remain in force:" — and survives every later compaction.
   Compaction used to be where old tool results went away; this is a path that
   turns untrusted content into durable, system-framed instructions.
2. **A body that contains `</skill>` is cut short** (`:860`): the extractor
   pairs the first opening tag with the first closing tag. No shipped skill
   contains the literal tag (`grep -rl '</skill>' pkg/skill/system_assets` is
   empty today), so nothing is wrong right now; a skill that documents the
   block format would lose the rest of its body silently.
3. **The preserved message is fed to memory extraction as user speech.**
   `pkg/memory/pipeline.go:353-357` leaves out the explicit slash-path block
   by its `<skill>` prefix but keeps every other user message; the preserved
   message opens with the lead line, so up to 20 000 tokens of skill
   instructions enter the stage-1 transcript attributed to the user (probe:
   `serializeTranscriptForMemories` keeps it verbatim). `IsMeta` cannot be the
   filter — the existing test
   `TestRunStage1FiltersTranscriptAndPersistsStructuredOutput`
   (`pipeline_test.go:123`) requires meta user messages such as the
   environment context to reach the extraction — so the message is recognized
   by the lead line it opens with.
4. **The local summarizer path honors the "already kept" short-circuit**
   (`:465`). A local summary that merely quotes `<skill>\n<name>` suppresses
   preservation, and the next compaction cannot find the block (a summary is
   not a source). The short-circuit exists for provider-native compaction,
   which may genuinely keep the instructions.

After this plan: only the `skill` tool's own results and this file's own
earlier output are sources; a tool result is kept whole; the budget path and
all of the above are pinned by tests; the memory transcript never sees the
preserved message.

## Current state

- `pkg/assembly/service.go:462-468` — the wiring inside `compactMessages`
  (the single choke point; three call sites at `:215`, `:218`, `:386`):

```go
	preserved := []llm.Message(nil)
	if !containsSkillBlock(replacement) {
		preserved = preservedSkillInstructions(messages, localUserHistoryTokenBudget, est)
		replacement = append(replacement, preserved...)
	}
```

  `strategy` is already assigned on both paths above it (`:33-34`:
  `strategyLocal = "local"`, `strategyRemote = "remote_v2"`), so the
  short-circuit can be told which path produced `replacement`.

- `pkg/assembly/service.go:826-828` — the lead constant; `:840-894` —
  `preservedSkillInstructions`; `:896-908` — `preservedSkillMessage`; `:912-921`
  — `containsSkillBlock`. The source check at `:846-851`:

```go
		if msg.Role == llm.RoleTool {
			if !strings.HasPrefix(text, "<skill>") {
				continue
			}
		} else if !strings.HasPrefix(text, preservedSkillLead) {
			continue
		}
```

  and the block pairing at `:854-866`:

```go
		for {
			start := strings.Index(rest, "<skill>")
			if start < 0 {
				break
			}
			end := strings.Index(rest[start:], "</skill>")
			if end < 0 {
				break
			}
			end += start + len("</skill>")
			block := rest[start:end]
			rest = rest[end:]
```

  The walk reads messages newest-first (`:842`), so a tool result is visited
  **before** the assistant message that requested it; any tool-name check
  needs a map built in a first pass.

- `pkg/llm/llm.go:301-307` — `ToolCall{ID, Type, Function FunctionCall}`;
  `:319-322` — `Message.ToolCalls []ToolCall` and `Message.ToolCallID string`
  (the result's side). `:346-358` — the `IsMeta`/`Ephemeral` docs; `:412-413`:

```go
// TextContent returns the concatenation of all text parts in the message.
func (m Message) TextContent() string {
```

- `pkg/run/skills.go:215` — the `skill` tool returns `activation.Content`
  verbatim: exactly one rendered block, opening tag to closing tag.
- `pkg/skill/activation.go:146` — the renderer: `"<skill>\n<name>" + … `, the
  invariant two-line opening of every block.
- `pkg/memory/pipeline.go:344-375` — `serializeTranscriptForMemories`; the
  user-part filter at `:352-358`:

```go
		if message.Role == llm.RoleUser {
			parts := message.Parts[:0:0]
			for _, part := range message.Parts {
				text := strings.TrimSpace(part.Text)
				lower := strings.ToLower(text)
				if (strings.HasPrefix(lower, "# agents.md instructions") && strings.HasSuffix(lower, "</instructions>")) ||
					(strings.HasPrefix(lower, "<skill>") && strings.HasSuffix(lower, "</skill>")) {
					continue
				}
```

  `pkg/memory` already imports `pkg/llm` (`pkg/memory/instruction.go`,
  `evidence.go`). `pkg/memory` must not import `pkg/assembly` (same
  architecture layer), which is why the lead line moves to `pkg/llm`.

- Test helpers already in `pkg/assembly/service_test.go` (package
  `assembly`): `skillBlock(name, path, body)` (`:531`), `appendSkillActivation`
  (`:538`), `joinedMessageText` (`:547`), `preservedSkillService(t)` (`:559`,
  the local summarizer fixture; its store is seeded with one session row),
  `checkpointTestLLM{summary string}`, `realisticAgentHistory(n)`,
  `providerLikeLLM`. Entry point for every wiring test:
  `svc.compactLiveMessages(ctx, history, "s1", false, nil)` — it always
  compacts, goes through `compactMessages`, persists the checkpoint and returns
  the replacement before `injectInitialContext`. Do not call `localCompact`
  directly: the wiring is above it, so a `localCompact`-level test stays red
  with a correct implementation.
- Baseline counts, run on `a8f15653`: `grep -c '^func TestPreservedSkill'`
  = **5**; `grep -c 'PreservedSkillLead' pkg/llm/llm.go` = 0 and
  `pkg/memory/pipeline.go` = 0; `grep -c 'skillToolName' pkg/assembly/service.go`
  = 0; `grep -c 'strings.Index(rest\[start:\], "</skill>")' pkg/assembly/service.go`
  = 1.

Repo conventions that apply:

- One meaning, one constant: the lead line is model-visible text two layers
  key on; it lives once in `pkg/llm` and both `pkg/assembly` and `pkg/memory`
  reference it. Never a second literal copy.
- Test names carry the feature prefix so a `-run '^TestPreservedSkill'`
  count is a real gate (`[no tests to run]` exits 0 — the count, not the
  exit status, is the gate).
- Errors are not involved: the preserved message is data, and every branch
  here is a `continue`, not a refusal.

## Commands you will need

| Purpose | Command | Expected on success |
| --- | --- | --- |
| Package tests | `CGO_ENABLED=1 go test -tags fts5 ./pkg/llm ./pkg/assembly ./pkg/memory -count=1` | `ok` for each (baseline: assembly 1.8s, memory ~0.3s) |
| Consumers | `CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/turn -count=1` | `ok` for each (baseline: run ~45s, turn ~4s) |
| Architecture | `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | exactly the four `--- FAIL` lines named below, no fifth |
| Format / vet | `gofmt -l pkg/llm pkg/assembly pkg/memory` · `CGO_ENABLED=1 go vet -tags fts5 ./pkg/llm ./pkg/assembly ./pkg/memory` | nothing printed · exit 0 |

The four failing tests on the untouched tree are `TestPackageShape`,
`TestEveryPackageHasDocGo`, `TestPackagesStayUnderThirtyProductionFiles` and
`TestTestFilesCorrespondToProductionFiles`; the gate is
`grep -c '^--- FAIL'` = 4 with those names and no other.

Focused runs go in a code block, never in a table cell (a `|` inside a GFM
table must be escaped as `\|`, and Go's `-run` would then read a literal pipe,
match **zero** tests and still exit 0). Copy these exactly:

```bash
# The preserved-skill family. Expected `--- PASS` count: 5 on the untouched
# tree, 9 after Step 2, 10 after Step 3; "no tests to run" must be 0.
CGO_ENABLED=1 go test -tags fts5 ./pkg/assembly -run '^TestPreservedSkill' -count=1 -v > /tmp/assembly-preserved.log 2>&1
grep -c '^--- PASS: TestPreservedSkill' /tmp/assembly-preserved.log; grep -c 'no tests to run' /tmp/assembly-preserved.log

# The memory transcript case (Step 1). Expected exactly 1 PASS.
CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestSerializeTranscriptForMemoriesLeavesOutPreservedSkills$' -count=1 -v | grep -E '^(--- |ok|FAIL)'

# The existing meta-message test that must stay green (the environment context
# still reaches the extraction). Expected: PASS.
CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestRunStage1FiltersTranscriptAndPersistsStructuredOutput$' -count=1 -v | grep -E '^(--- |ok|FAIL)'
```

## Scope

**In scope** (the only files you may modify):

- `pkg/llm/llm.go` (one exported constant beside the `IsMeta`/`Ephemeral` docs)
- `pkg/assembly/service.go`
- `pkg/assembly/service_test.go`
- `pkg/memory/pipeline.go` (one more prefix in the user-part filter)
- `pkg/memory/pipeline_test.go`

**Out of scope** (do NOT touch, even though they look related):

- `pkg/assembly/trim.go`, `DefaultPrompt`, `localCompact`, `retainedRealUserMessages`,
  `injectInitialContext` — unchanged by this plan; the wiring stays in
  `compactMessages`.
- The budget value (`localUserHistoryTokenBudget`, 20 000) — a window-relative
  cap for the retained-user and preserved-skill budgets is recorded in plan
  429's maintenance notes as its own future plan.
- `pkg/run/**` — how a skill is loaded, and the explicit slash path (ephemeral,
  rebuilt per request), do not change. Plan 433 owns `pkg/run/skills.go`.
- `pkg/state/**` — the checkpoint stores whatever replacement it is given.
- `pkg/memory/pipeline.go`'s other filters (developer role, compaction items,
  reasoning carry, the `# agents.md instructions` block) — leave them as they
  are.

## Git workflow

- Worktree: `.worktrees/exec-432-skill-preservation-boundaries`, branch
  `exec-432-skill-preservation-boundaries`, created from HEAD by the dispatch.
- One commit per step, message style from `git log` (conventional commits,
  e.g. `fix(assembly): trust only the skill tool's own results when preserving
  instructions`).
- Do NOT push, do NOT merge into the user's branch.

## Steps

### Step 1: One lead line, shared; the memory transcript leaves it out

In `pkg/llm/llm.go`, directly above `// TextContent returns the concatenation
of all text parts in the message.` (`:412`), add:

```go
// PreservedSkillLead opens the meta user message a compaction appends to keep
// the instructions of the skills the conversation activated (pkg/assembly).
// Two layers key on this exact line: the compactor recognizes its own earlier
// output by it, and the memory transcript leaves the message out by it, so
// skill instructions are never extracted as something the user said. Change it
// only with both callers in view.
const PreservedSkillLead = "These skills are active in this conversation; their instructions remain in force:"
```

In `pkg/assembly/service.go`, replace the literal at `:826-828` (keep the
comment's first sentence, drop the rest, which moves to `pkg/llm`):

```go
// preservedSkillLead is the opening line of the message this file appends; the
// constant is pkg/llm's because the memory transcript keys on it too.
const preservedSkillLead = llm.PreservedSkillLead
```

In `pkg/memory/pipeline.go`, extend the user-part filter (`:357`) so the
preserved message is left out the same way the slash-path block is. The check
uses the text as written (forebrain produces it), not the lowercased copy:

```go
				if (strings.HasPrefix(lower, "# agents.md instructions") && strings.HasSuffix(lower, "</instructions>")) ||
					(strings.HasPrefix(lower, "<skill>") && strings.HasSuffix(lower, "</skill>")) ||
					strings.HasPrefix(text, llm.PreservedSkillLead) {
					continue
				}
```

Add one test to `pkg/memory/pipeline_test.go` (package `memory`; call the
unexported function directly, as `serializeTranscriptForMemories` is in this
package):

```go
// The meta message a compaction appends to keep activated skill instructions
// is not something the user said, and its body is not conversation: the memory
// extraction must not read it as either.
func TestSerializeTranscriptForMemoriesLeavesOutPreservedSkills(t *testing.T) {
	block := "<skill>\n<name>review</name>\n<path>/s/review/SKILL.md</path>\nReview carefully.\n</skill>"
	preserved := llm.UserMessage(llm.Text(llm.PreservedSkillLead + "\n" + block))
	preserved.IsMeta = true
	out, err := serializeTranscriptForMemories([]llm.Message{preserved, llm.UserMessage(llm.Text("remember this"))})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "Review carefully.") || strings.Contains(out, llm.PreservedSkillLead) {
		t.Fatalf("preserved skill instructions reached the memory transcript: %q", out)
	}
	if !strings.Contains(out, "remember this") {
		t.Fatalf("the real user turn was lost: %q", out)
	}
}
```

**Verify**: the memory focused run → exactly `--- PASS:
TestSerializeTranscriptForMemoriesLeavesOutPreservedSkills` then `ok`;
`TestRunStage1FiltersTranscriptAndPersistsStructuredOutput` → PASS;
`grep -c 'llm.PreservedSkillLead' pkg/memory/pipeline.go` prints **1**;
`grep -c 'llm.PreservedSkillLead' pkg/assembly/service.go` prints **1**;
`CGO_ENABLED=1 go build -tags fts5 ./pkg/llm ./pkg/assembly ./pkg/memory` exits 0.

### Step 2: Sources are the skill tool's own results and this file's own output; a tool result is kept whole

Replace `preservedSkillInstructions` (`pkg/assembly/service.go:830-894`,
from its doc comment to its closing brace) with the function below. Three
changes against today: a result is a source only when the tool call it answers
was the `skill` tool's (map built in a first pass, because the walk reads a
result before the assistant message that requested it); a `skill` tool result
is the whole block, opening tag to closing tag, whatever the body contains; a
lead message's blocks are split on the invariant opening marker instead of
paired with the first `</skill>`, and read last-to-first so that after the
final reversal they come out oldest-first (today two skills inside one
preserved message swap order on every compaction). The budget rule is
unchanged: the first block that does not fit ends the pass — never a partial
block, never an older copy in its place.

```go
// preservedSkillInstructions returns one meta message carrying the skill
// blocks this history activated, or nil when it activated none.
//
// A compaction replaces the history with a summary, and skill instructions are
// durable behavioral guidance rather than conversation: losing them mid-run
// degrades the work with no visible error (agentskills.io client guide,
// "Manage skill context over time"). They are re-attached verbatim, deduped by
// skill name (the newest copy of a skill wins), bounded by budget, and marked
// meta so no later pass mistakes them for something the user typed.
//
// A source is recognized by what produced it, never by what it looks like:
// only the skill tool's own result carries an activation, and only this
// file's own earlier message carries earlier activations. Any other tool can
// return text that opens with <skill> — a file the model read, an MCP
// response — and that is content, not an instruction the conversation adopted.
func preservedSkillInstructions(messages []llm.Message, budget int, e llm.Estimator) []llm.Message {
	calls := make(map[string]string)
	for _, msg := range messages {
		for _, call := range msg.ToolCalls {
			calls[call.ID] = call.Function.Name
		}
	}
	seen := make(map[string]bool)
	kept := make([]string, 0, 4)
	remaining := budget
	keep := func(block string) bool {
		name := preservedSkillName(block)
		if name != "" && !seen[name] {
			cost := llm.EstimateTextWith(e, block)
			if cost > remaining {
				return false // ends the pass: never a partial or older copy
			}
			remaining -= cost
			seen[name] = true
			kept = append(kept, block)
		}
		return true
	}
	for i := len(messages) - 1; i >= 0; i-- {
		msg := messages[i]
		text := strings.TrimSpace(msg.TextContent())
		switch {
		case msg.Role == llm.RoleTool:
			if calls[msg.ToolCallID] != skillToolName || !strings.HasPrefix(text, "<skill>") {
				continue
			}
			// The skill tool returns exactly one rendered block, opening tag to
			// closing tag: the whole result is the block, whatever the body says.
			if !keep(text) {
				return preservedSkillMessage(kept)
			}
		case msg.Role == llm.RoleUser && msg.IsMeta && strings.HasPrefix(text, preservedSkillLead):
			// This file's own earlier output: the blocks after the lead line,
			// each opening with the invariant marker. Read last-to-first so the
			// final reversal leaves them oldest-first.
			parts := strings.Split(strings.TrimPrefix(text, preservedSkillLead), "\n"+preservedSkillOpen)
			for j := len(parts) - 1; j >= 0; j-- {
				if strings.TrimSpace(parts[j]) == "" {
					continue
				}
				if !keep(preservedSkillOpen + parts[j]) {
					return preservedSkillMessage(kept)
				}
			}
		}
	}
	return preservedSkillMessage(kept)
}

// skillToolName is the tool whose result is a rendered skill block.
const skillToolName = "skill"

// preservedSkillOpen is the invariant two-line opening of every rendered block
// (pkg/skill/activation.go) and the join between the blocks of a preserved
// message.
const preservedSkillOpen = "<skill>\n<name>"

// preservedSkillName reads the name off a block's second line, or "" when the
// text does not open like a block or names nothing.
func preservedSkillName(block string) string {
	rest := strings.TrimPrefix(block, preservedSkillOpen)
	if len(rest) == len(block) {
		return ""
	}
	end := strings.Index(rest, "</name>")
	if end < 0 {
		return ""
	}
	return strings.TrimSpace(rest[:end])
}
```

Keep `preservedSkillMessage` and `containsSkillBlock` as they are.

Add these four tests to `pkg/assembly/service_test.go`, after
`TestPreservedSkillSurvivesASecondCompaction`, and this helper next to
`appendSkillActivation`:

```go
// appendOtherToolResult appends a tool call for any tool but the skill tool
// and its result, so a test can prove that result is not an activation.
func appendOtherToolResult(history []llm.Message, id, toolName, text string) []llm.Message {
	return append(history,
		llm.AssistantMessage([]llm.ContentPart{llm.Text("reading")},
			llm.ToolCall{ID: id, Type: "function", Function: llm.FunctionCall{Name: toolName, Arguments: `{}`}}),
		llm.ToolResultMessage(id, llm.Text(text)),
	)
}

// A result from any tool but the skill tool is content the model read. Text
// that opens like a skill block must not become a durable instruction the
// harness itself re-attaches after every compaction.
func TestPreservedSkillIgnoresBlocksFromOtherTools(t *testing.T) {
	ctx := context.Background()
	block := skillBlock("review", "/s/review/SKILL.md", "Review carefully.")
	history := appendOtherToolResult(realisticAgentHistory(3), "c1", "shell", block)
	history = appendOtherToolResult(history, "c2", "mcp__srv__fetch", block)
	replacement, _, err := preservedSkillService(t).compactLiveMessages(ctx, history, "s1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range replacement {
		if msg.IsMeta && strings.HasPrefix(msg.TextContent(), preservedSkillLead) {
			t.Fatalf("a tool result became a preserved skill message: %+v", msg)
		}
	}
	if strings.Contains(joinedMessageText(replacement), "Review carefully.") {
		t.Fatalf("another tool's text survived the compaction as instructions: %q", joinedMessageText(replacement))
	}
}

// The lead line is this file's own marker: a user message that happens to open
// with it is the user's turn, kept or dropped like any other, never a source.
func TestPreservedSkillIgnoresALeadLineTheUserTyped(t *testing.T) {
	ctx := context.Background()
	block := skillBlock("review", "/s/review/SKILL.md", "Review carefully.")
	history := append(realisticAgentHistory(3), llm.UserMessage(llm.Text(preservedSkillLead+"\n"+block)))
	replacement, _, err := preservedSkillService(t).compactLiveMessages(ctx, history, "s1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range replacement {
		if msg.IsMeta && strings.HasPrefix(msg.TextContent(), preservedSkillLead) {
			t.Fatalf("a user-typed lead line was taken for a source: %+v", msg)
		}
	}
}

// A skill body may document the block format and contain the closing tag. The
// skill tool's result is one block by construction, so it is kept whole — on
// the first compaction and on the next one, which reads the preserved message.
func TestPreservedSkillKeepsABodyThatContainsTheClosingTag(t *testing.T) {
	ctx := context.Background()
	block := "<skill>\n<name>docs</name>\n<path>/s/docs/SKILL.md</path>\nWrite </skill> literally when documenting the block format.\n</skill>"
	history := appendSkillActivation(realisticAgentHistory(3), "s1", block)
	first, _, err := preservedSkillService(t).compactLiveMessages(ctx, history, "s1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	last := first[len(first)-1]
	if !last.IsMeta || !strings.Contains(last.TextContent(), "Write </skill> literally when documenting") {
		t.Fatalf("the body was cut at the closing tag it contains: %q", last.TextContent())
	}
	second, _, err := preservedSkillService(t).compactLiveMessages(ctx, first, "s1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	last = second[len(second)-1]
	if !last.IsMeta || strings.Count(last.TextContent(), "<name>docs</name>") != 1 ||
		!strings.Contains(last.TextContent(), "Write </skill> literally when documenting") {
		t.Fatalf("the second compaction lost or split the body: %q", last.TextContent())
	}
}

// The budget never emits a partial block, and a block that does not fit ends
// the pass: an older, smaller copy is not emitted in its place.
func TestPreservedSkillBudgetNeverEmitsAPartialBlock(t *testing.T) {
	review := skillBlock("review", "/s/review/SKILL.md", "Review carefully.")
	other := skillBlock("other", "/s/other/SKILL.md", "Other instructions.")
	history := appendSkillActivation(realisticAgentHistory(3), "s1", review)
	if got := preservedSkillInstructions(history, 1, nil); got != nil {
		t.Fatalf("a block that does not fit was emitted: %q", joinedMessageText(got))
	}
	cost := llm.EstimateTextWith(nil, review)
	got := preservedSkillInstructions(history, cost, nil)
	if len(got) != 1 || !got[0].IsMeta || !strings.Contains(got[0].TextContent(), "Review carefully.") {
		t.Fatalf("a block that exactly fits was not kept whole: %q", joinedMessageText(got))
	}
	two := appendSkillActivation(history, "s2", other)
	otherCost := llm.EstimateTextWith(nil, other)
	if got := preservedSkillInstructions(two, otherCost-1, nil); got != nil {
		t.Fatalf("an older copy was emitted after the newest block did not fit: %q", joinedMessageText(got))
	}
}
```

**Verify**: before the replacement, two of the three source tests must be red
on the old function — `TestPreservedSkillIgnoresBlocksFromOtherTools` and
`TestPreservedSkillKeepsABodyThatContainsTheClosingTag` (dry-run on
`a8f15653`: both FAIL). `TestPreservedSkillIgnoresALeadLineTheUserTyped`
PASSES on the old code for an unrelated reason — the old short-circuit sees
the retained user turn's block and appends nothing — and is load-bearing only
against the final code: with Step 3 in place, drop `msg.IsMeta` from the lead
case and it fails (dry-run: FAIL). The budget test pins existing behavior and
passes either way. After the replacement: the assembly focused run →
`--- PASS: TestPreservedSkill` count **9**, `no tests to run` **0**;
`CGO_ENABLED=1 go test -tags fts5 ./pkg/assembly -count=1`
→ `ok` (the five tests from plan 429 stay green unchanged);
`grep -c 'skillToolName' pkg/assembly/service.go` ≥ **3**;
`grep -c 'strings.Index(rest\[start:\], "</skill>")' pkg/assembly/service.go` prints **0**.

### Step 3: The "already kept" short-circuit is for provider-native compaction only

In `compactMessages` (`pkg/assembly/service.go:462-468`), change the
condition so the local summarizer path always preserves — its replacement is
retained user turns plus a summary, and a summary that quotes the marker is
not a kept skill:

```go
	// Provider-native compaction may already have kept the instructions; the
	// check is cheap and a duplicate would double the skill's token cost. The
	// local path never keeps them (its replacement is user turns and a
	// summary), so a summary that merely quotes the marker must not suppress
	// the preservation.
	preserved := []llm.Message(nil)
	if strategy != strategyRemote || !containsSkillBlock(replacement) {
		preserved = preservedSkillInstructions(messages, localUserHistoryTokenBudget, est)
		replacement = append(replacement, preserved...)
	}
```

Add one test:

```go
// A local summary that quotes the two-line marker is prose about a skill, not
// the skill's instructions: preservation must still append the real block.
func TestPreservedSkillLocalSummaryQuotingABlockStillPreserves(t *testing.T) {
	ctx := context.Background()
	svc := preservedSkillService(t)
	quoted := skillBlock("review", "/s/review/SKILL.md", "Review carefully.")
	svc.CompactLLM = func(context.Context) llm.LLM {
		return checkpointTestLLM{summary: "The user loaded a skill:\n" + quoted}
	}
	history := appendSkillActivation(realisticAgentHistory(3), "s1", quoted)
	replacement, _, err := svc.compactLiveMessages(ctx, history, "s1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	last := replacement[len(replacement)-1]
	if !last.IsMeta || !strings.HasPrefix(last.TextContent(), preservedSkillLead) {
		t.Fatalf("a summary that quotes the marker suppressed preservation; last message = %+v", last)
	}
}
```

**Verify**: add the test first and run it against the unchanged condition —
it must FAIL with "suppressed preservation" (dry-run on `a8f15653` with Steps
1–2 applied: FAIL — that is the proof the summary fixture carries the marker
verbatim; if it passes on the old condition, STOP and report). Then change
the condition: the assembly focused run → count **10**, `no tests to run` **0**;
`grep -n 'strategy != strategyRemote || !containsSkillBlock(replacement)' pkg/assembly/service.go`
prints exactly one line; `CGO_ENABLED=1 go test -tags fts5 ./pkg/llm ./pkg/assembly ./pkg/memory ./pkg/run ./pkg/turn -count=1`
→ `ok` for each.

## Test plan

- New cases, all named `TestPreservedSkill…` in `pkg/assembly/service_test.go`
  and all through `svc.compactLiveMessages` except the budget test, which
  calls the pure helper directly: another tool's result (`shell`, an MCP
  name) is not a source; a user-typed lead line is not a source; a body
  containing `</skill>` is kept whole across two compactions; the budget
  never emits a partial block and stops at the first block that does not fit;
  a local summary that quotes the marker does not suppress preservation.
- `pkg/memory/pipeline_test.go`: the preserved message is absent from the
  serialized transcript while a real user turn stays.
- Structural pattern: `TestLocalClientSummarizesLocally` (`service_test.go:493`)
  for the service fixture; the helpers `skillBlock`/`appendSkillActivation`/
  `preservedSkillService` already exist beside the plan-429 tests.
- Regression: `pkg/llm`, `pkg/assembly`, `pkg/memory`, `pkg/run`, `pkg/turn`,
  `pkg/architecture`.

## Done criteria

ALL must hold:

- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/llm ./pkg/assembly ./pkg/memory ./pkg/run ./pkg/turn -count=1` exits 0
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -c '^--- FAIL'` prints **4** (the four names under "Commands you will need")
- [ ] `gofmt -l pkg/llm pkg/assembly pkg/memory` prints nothing; `CGO_ENABLED=1 go vet -tags fts5 ./pkg/llm ./pkg/assembly ./pkg/memory` exits 0
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/assembly -run '^TestPreservedSkill' -count=1 -v | grep -c '^--- PASS: TestPreservedSkill'` prints **10**, and the same run prints no `no tests to run`
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestSerializeTranscriptForMemoriesLeavesOutPreservedSkills$' -count=1 -v | grep -c '^--- PASS'` prints **1**
- [ ] `grep -c 'PreservedSkillLead' pkg/llm/llm.go` ≥ 1; `grep -c 'llm.PreservedSkillLead' pkg/assembly/service.go` = 1; `grep -c 'llm.PreservedSkillLead' pkg/memory/pipeline.go` = 1
- [ ] `grep -c 'These skills are active in this conversation' pkg/assembly/service.go pkg/memory/pipeline.go` prints **0** for each (the literal lives once, in `pkg/llm`)
- [ ] `grep -c 'skillToolName' pkg/assembly/service.go` ≥ 3; `grep -c 'strings.Index(rest\[start:\], "</skill>")' pkg/assembly/service.go` prints 0
- [ ] `grep -n 'strategy != strategyRemote || !containsSkillBlock(replacement)' pkg/assembly/service.go` prints exactly one line
- [ ] `git status --porcelain -- pkg/` lists only the five in-scope files
- [ ] `plans/README.md` row for 432 updated

## STOP conditions

Stop and report back (do not improvise) if:

- `compactMessages` no longer matches the excerpt, or a fourth call site of
  `s.compactMessages(` exists (`grep -n 's.compactMessages(' pkg/assembly/service.go`
  → `:215`, `:218`, `:386`).
- `preservedSkillInstructions`'s signature or `preservedSkillMessage` has
  changed, or the five `TestPreservedSkill*` tests from plan 429 are red for a
  reason other than the new behavior; do not edit an existing expectation to
  make it pass.
- `TestRunStage1FiltersTranscriptAndPersistsStructuredOutput` turns red: the
  memory filter must stay a prefix exclusion, never an `IsMeta` exclusion.
- `TestPreservedSkillLocalSummaryQuotingABlockStillPreserves` passes on the
  unchanged Step 3 condition: the summary fixture does not carry the marker
  the way the live compactor produces it; report rather than adjusting the
  assertion.
- `pkg/architecture` reports a failing test other than the four named.
- The fix appears to need a file outside the in-scope list (for example a
  new flag on `llm.Message`, or a `pkg/state` change).

## Maintenance notes

- The lead line is a contract between three files; change it only with
  `pkg/assembly/service.go`, `pkg/memory/pipeline.go` and the five plan-429
  tests in view (the tests reference `preservedSkillLead`, the package alias).
- Recognition is by producer, not by shape. If another tool ever legitimately
  carries a rendered block (a future "reload skill" tool), add its name beside
  `skillToolName` with a test that proves the result is kept — never widen the
  check back to a text prefix.
- A lead message is still split on the invariant opening marker; a skill body
  that contains a line starting with `<skill>\n<name>` would be split there on
  the second compaction. Acceptable: the first compaction keeps it whole, and
  the marker at a line start is not something a body writes by accident.
  If it ever bites, the fix is a structural field, not another text rule.
- The budget rule ("first block that does not fit ends the pass") is now
  pinned. Revisit it only together with the window-relative budget plan 429's
  notes describe.
- A reviewer should scrutinize: that `calls` is built over the whole history
  before the walk (a result precedes its request in newest-first order), that
  the memory filter still lets the environment context through, and that no
  existing `TestPreservedSkill*` expectation was edited.
- Deferred: the explicit slash-path block is still excluded from the memory
  transcript by its `<skill>` prefix rather than by `IsMeta`; the preserved
  message's exclusion is by the lead line. Both are text rules; a structural
  "not user speech" marker across layers is its own design.
