# Plan 645: Gate Mattermost and Matrix inbound senders, and stop Matrix re-ingesting its own replies

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. The advisor maintains the `plans/README.md` index
> row for this plan; do not edit the index unless told to.
>
> **Drift check (run first)**: `git diff --stat 8f398631 -- pkg/channel/mattermost.go pkg/channel/matrix.go pkg/channel/channel.go pkg/config/channels.go`
> and `git status --porcelain -- pkg/channel/mattermost.go pkg/channel/matrix.go pkg/channel/channel.go pkg/config/channels.go`.
> On a content mismatch with the "Current state" excerpts, STOP. Moved line
> numbers alone are not a mismatch.

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: LOW
- **Depends on**: none (sibling of the still-TODO `plans/570-slack-inbound-sender-gate.md`; mirror its decisions, do not modify it)
- **Category**: security
- **Planned at**: commit `8f398631`, 2026-12-29

## Why this matters

Six channel adapters (telegram, discord, dingtalk, qq, weixin, feishu) gate
every inbound sender through the shared `senderAllowed` policy. Mattermost and
Matrix do not: their config sections carry only `enabled/outbound_url/token`,
and their inbound loops publish every message from any member of any channel
or room the bot occupies. The gateway turns each inbound message into an agent
turn — and in a **batch** project into an *unattended* task execution that is
approval-exempt by design. So any Mattermost channel member or Matrix room
member can inject prompts that run under the operator's agent preset. Matrix
is worse: it has no bot-self filter and no dedup, so it re-ingests the bot's
own outbound replies as new inbound messages — a self-amplifying loop any room
member can seed. This adds the shared sender gate to both channels and the
self-filter + dedup Matrix lacks.

## Current state

Files (roles):

- `pkg/channel/inbound_auth.go` — the shared `senderAllowed(policy, senderID, allowFrom)` gate (the one place a sender is admitted).
- `pkg/channel/mattermost.go` — Mattermost adapter; `handlePosts` publishes posts (lines 241–263); already filters the bot's own posts and duplicates, but has no sender policy.
- `pkg/channel/matrix.go` — Matrix adapter; `syncOnce` publishes every `m.room.message` (lines 172–189); no sender gate, no bot-self filter, no dedup; the `Matrix` struct (lines 25–33) has no bot identity.
- `pkg/config/channels.go` — channel config structs + normalize/default; `Feishu` (lines 309–317) is the group-only precedent (`GroupPolicy`/`GroupAllowFrom`); defaults set near lines 86–93.
- `pkg/channel/channel.go` — `BuildProjectChannel` wires config into each adapter.
- `pkg/channel/wecom.go` — `acceptMessage` dedup precedent (5-minute window, prune-then-check).

Excerpts as they exist today:

`pkg/channel/inbound_auth.go:16-34` — the gate to reuse (empty/unknown policy refuses):
```go
func senderAllowed(policy, senderID string, allowFrom []string) bool {
	sender := strings.TrimSpace(senderID)
	if sender == "" {
		return false
	}
	switch strings.TrimSpace(policy) {
	case "open":
		return true
	case "allowlist":
		for _, entry := range allowFrom {
			if strings.TrimSpace(entry) == sender {
				return true
			}
		}
		return false
	default:
		return false
	}
}
```

`pkg/channel/mattermost.go:252-262` — self + dedup filters exist, no sender gate:
```go
if post.UserID == m.botUserID || strings.TrimSpace(post.ChannelID) == "" || strings.TrimSpace(post.Message) == "" || strings.TrimSpace(post.Type) != "" {
	continue
}
if m.isDuplicate(post.ID) {
	continue
}
_ = m.bus.PublishInbound(ctx, Inbound{
	ChannelID: "mattermost",
	SessionID: post.ChannelID,
	Text:      strings.TrimSpace(post.Message),
})
```

`pkg/channel/matrix.go:172-188` — publishes every room message, no filters at all:
```go
for roomID, room := range out.Rooms.Join {
	for _, ev := range room.Timeline.Events {
		if strings.TrimSpace(matrixString(ev["type"])) != "m.room.message" {
			continue
		}
		content, _ := ev["content"].(map[string]any)
		text := strings.TrimSpace(matrixString(content["body"]))
		if text == "" {
			continue
		}
		_ = m.bus.PublishInbound(ctx, Inbound{
			ChannelID: "matrix",
			SessionID: roomID,
			Text:      text,
			Raw:       ev,
		})
	}
}
```

`pkg/config/channels.go:410-420` — Mattermost/Matrix have no policy fields:
```go
type Mattermost struct {
	Enabled     bool   `yaml:"enabled" json:"enabled"`
	OutboundURL string `yaml:"outbound_url,omitempty" json:"outbound_url,omitempty"`
	Token       string `yaml:"token,omitempty" json:"token,omitempty"`
}

type Matrix struct {
	Enabled     bool   `yaml:"enabled" json:"enabled"`
	OutboundURL string `yaml:"outbound_url,omitempty" json:"outbound_url,omitempty"`
	Token       string `yaml:"token,omitempty" json:"token,omitempty"`
}
```

Conventions: mirror `Feishu` (group-only `GroupPolicy`/`GroupAllowFrom`) — both
Mattermost channels and Matrix rooms are multi-member group contexts, so the
group policy applies to all their inbound. Default `GroupPolicy` to
`"allowlist"` (fail-closed), matching telegram/discord (`channels.go:91,93`) and
the sibling Slack plan 570. Dedup mirrors `wecom.go`'s `acceptMessage`. Refused
inbound is dropped via `continue` with no per-message redelivery: `nextBatch`
advances on a successful sync, so a refused event is not re-pulled. (Matrix's
`syncOnce` does return an error on a non-2xx and `syncLoop` retries the whole
sync with backoff — that transport-level retry is covered by dedup; it is not a
per-message redelivery like Slack's non-2xx retry.)

## Commands you will need

| Purpose | Command | Expected on success |
|---------|---------|---------------------|
| Env (PDFium cgo) | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"` | exit 0 |
| Config tests | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/config -count=1` | ok |
| Channel focused (Mattermost) | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run '^TestMattermost' -count=1` | ok |
| Channel whole | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -count=1` | ok |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/channel ./pkg/config` | exit 0 |
| Format | `gofmt -l pkg/channel/mattermost.go pkg/channel/matrix.go pkg/channel/channel.go pkg/config/channels.go` | prints nothing |

Combined focused command (kept out of the table because it contains `|`):
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run '^(TestMattermost|TestMatrix)' -count=1 -v`
→ expected `--- PASS` for the new + existing cases, 0 `--- FAIL`, no "no tests to
run". Go `-run` uses RE2: alternation is `|` inside `^(...)`, never `\|` (a
backslash-pipe matches a literal pipe and selects nothing). Run every `go`
command in the worktree shell AFTER the bootstrap (Git workflow) with
`PKG_CONFIG_PATH` exported.

## Scope

**In scope** (the only files you should modify):
- `pkg/config/channels.go` (only the `Mattermost`/`Matrix` structs + their normalize/default/env-source rows)
- `pkg/channel/mattermost.go`, `pkg/channel/mattermost_test.go`
- `pkg/channel/matrix.go`, `pkg/channel/matrix_test.go`
- `pkg/channel/channel.go` (only the mattermost/matrix branches of `BuildProjectChannel`)

**Out of scope** (do NOT touch):
- `pkg/channel/slack.go` and plan 570 — Slack is a separate TODO plan; do not fold it in.
- The other adapters (email/sms/whatsapp/bluebubbles/http_bridge/ws_bridge) — report any same-family gap in your final report, do not fix here.
- `pkg/channel/inbound_auth.go` — reuse `senderAllowed` unchanged.
- Session keys (`SessionID` = channel/room id) — unchanged; the allowlist does not split sessions per sender.
- Feishu p2p open-DM behavior — an explicit in-code decision (`feishu.go:85-117`), not a finding.
- Web channel-settings form fields for the new keys — yaml-configured; note in report if the form does not render them.

## Git workflow

- Worktree `.worktrees/645-mattermost-matrix-sender-gate` under the project's
  main worktree, created from HEAD by the dispatch; never push or merge into
  the user's branch.
- **Bootstrap the worktree first**: a fresh worktree lacks the gitignored
  `third_party/*` and `pkg/gateway/dist`. From the main worktree, symlink
  `third_party/libtokenizers`, `third_party/pdfium`, `third_party/silk` into the
  worktree (or run the `scripts/fetch-*.sh`), and COPY `pkg/gateway/dist`
  (go:embed `all:dist` does not follow symlinks). Then export `PKG_CONFIG_PATH`
  as in Commands. `pkg/channel`'s silk decoder is cgo (`CGO_ENABLED=1`); the
  bootstrap keeps the whole test dependency graph buildable.
- Commit per step; conventional commits (`fix(channel): gate mattermost/matrix inbound senders`),
  `Signed-off-by` (DCO) + `Executed-by:` display model name.

## Steps

### Step 1: Config fields (mirror Feishu's group-only shape)

In `pkg/config/channels.go`, add to both `Mattermost` and `Matrix`:
```go
	GroupPolicy    string   `yaml:"group_policy,omitempty" json:"group_policy,omitempty"`
	GroupAllowFrom []string `yaml:"group_allow_from,omitempty" json:"group_allow_from,omitempty"`
```
Add the matching `strings.TrimSpace(c.Mattermost.GroupPolicy)` /
`c.Matrix.GroupPolicy` normalization (same group as lines 62–72),
`setDefault(&c.Mattermost.GroupPolicy, "allowlist")` and
`setDefault(&c.Matrix.GroupPolicy, "allowlist")` (same group as 86–93), and the
env-source registration rows if that table exists (mirror the `Feishu.GroupPolicy`
rows).

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/config -count=1` → ok.

### Step 2: Mattermost sender gate

- `pkg/channel/mattermost.go`: add `GroupPolicy string` / `GroupAllowFrom []string`
  to `MattermostConfig`; `NewMattermost` stores them.
- `pkg/channel/channel.go`: in the mattermost branch of `BuildProjectChannel`,
  pass `GroupPolicy: ch.Mattermost.GroupPolicy, GroupAllowFrom: ch.Mattermost.GroupAllowFrom`.
- In `handlePosts`, after the existing self/duplicate filters (line 257) and
  before `PublishInbound`, gate the sender:
```go
if !senderAllowed(m.cfg.GroupPolicy, post.UserID, m.cfg.GroupAllowFrom) {
	slog.Warn("mattermost inbound from a sender the allowlist refuses", "user", post.UserID, "channel", post.ChannelID)
	continue
}
```
- **Update the existing Mattermost inbound tests IN THIS STEP** (the gate breaks
  them otherwise — `senderAllowed("", …)` refuses everything). Every existing
  case that expects inbound (e.g. `TestMattermostConnectAndConsume`,
  `mattermost_test.go:238/254`) constructs `MattermostConfig{…}` with no policy;
  add `GroupPolicy: "allowlist", GroupAllowFrom: []string{<the fixture's sender>}`.
  The allowlist match is case-sensitive and exact (`inbound_auth.go:26`): use the
  fixture's ACTUAL `user_id` (read it from the test's event JSON — it is `"u"`,
  not `"U1"`), or set the fixture's `user_id` to match your allowlist entry.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run '^TestMattermost' -count=1` → ok (existing cases updated in this step stay green; the gate refuses an unlisted sender).

### Step 3: Matrix bot identity, self-filter, dedup, sender gate

- `pkg/channel/matrix.go`: add `GroupPolicy string` / `GroupAllowFrom []string`
  to `MatrixConfig`; add `botUserID string`, `dedupMu sync.Mutex`,
  `seenMsg map[string]time.Time` to the `Matrix` struct; init the map in `NewMatrix`.
- Fetch the bot's own user id once at `Start` (after the enabled/credential
  checks): `GET {OutboundURL}/_matrix/client/v3/account/whoami` with the bearer
  token, decode `{"user_id": "..."}` into `m.botUserID`. On failure, log and
  leave it empty (soft-fail, so the existing `Start` tests at
  `matrix_test.go:363/384` whose test server has no whoami handler still pass).
  Caveat: the self-filter then no-ops; the sender gate still protects under
  `allowlist`, but under `group_policy: open` + whoami failure the self-amplifying
  loop risk remains (dedup cannot stop it — each outbound reply is a new
  `event_id`). Recorded in Maintenance.
- Add `acceptEvent(eventID string) bool` mirroring `wecom.go`'s `acceptMessage`
  (5-minute window, prune-then-check, empty id returns true).
- In `syncOnce`'s event loop, after the `m.room.message` type check, read
  `sender := strings.TrimSpace(matrixString(ev["sender"]))` and
  `eventID := strings.TrimSpace(matrixString(ev["event_id"]))`; then:
```go
if m.botUserID != "" && sender == m.botUserID {
	continue
}
if !m.acceptEvent(eventID) {
	continue
}
if !senderAllowed(m.cfg.GroupPolicy, sender, m.cfg.GroupAllowFrom) {
	slog.Warn("matrix inbound from a sender the allowlist refuses", "user", sender, "room", roomID)
	continue
}
```
- `pkg/channel/channel.go`: wire `GroupPolicy`/`GroupAllowFrom` in the matrix branch.
- **Update the existing Matrix sync tests IN THIS STEP** (the gate breaks them
  otherwise — an empty `sender` is refused even under `"open"`). The current
  fixtures (`matrix_test.go:166-169`) have NO `sender`/`event_id` keys; add
  `"sender":"@u:server"` and a unique `"event_id"` to each `m.room.message` event
  that should publish, and set `MatrixConfig{GroupPolicy: "allowlist",
  GroupAllowFrom: []string{"@u:server"}}` (match the fixture sender exactly).
  Apply the same to the "publish error is ignored" subtest
  (`matrix_test.go:260-278`) so its `publishFn` is still reached.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run '^TestMatrix' -count=1` → ok (existing cases updated in this step stay green).

### Step 4: New test cases

In `pkg/channel/mattermost_test.go` and `pkg/channel/matrix_test.go` (model on
the existing inbound tests and `inbound_auth_test.go`). The existing cases were
already updated in Steps 2/3; this step adds ONLY new cases:
1. allowlist contains sender → message reaches the bus.
2. allowlist refuses sender → bus empty.
3. `GroupPolicy: "open"` → any identified sender admitted.
4. empty sender → refused even under "open".
5. Matrix: an event whose `sender` equals the bot's own id is skipped (no self-loop).
6. Matrix: the same `event_id` twice → bus has one.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run '^(TestMattermost|TestMatrix)' -count=1` → ok, new cases PASS.

### Step 5: Whole package + gates

**Verify**:
- `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel ./pkg/config -count=1` → ok
- `CGO_ENABLED=1 go vet -tags fts5 ./pkg/channel ./pkg/config` → exit 0
- `gofmt -l pkg/channel/mattermost.go pkg/channel/matrix.go pkg/channel/channel.go pkg/config/channels.go` → prints nothing

## Test plan

See Step 4. Regression points: Mattermost still filters its own posts and
duplicates; Matrix sync still advances `nextBatch`; outbound delivery unchanged.
The new default is fail-closed (`allowlist` with an empty allowlist refuses
everyone) — this is an intentional behavior change for existing deployments,
mirroring plan 570; document it in the commit body and the report.

## Done criteria

Machine-checkable. ALL must hold:

- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel ./pkg/config -count=1` exits 0; the new gate/self-filter/dedup cases exist and pass.
- [ ] `grep -n 'senderAllowed' pkg/channel/mattermost.go pkg/channel/matrix.go` shows one gate in each inbound path.
- [ ] `grep -n 'botUserID' pkg/channel/matrix.go` shows the self-sender filter.
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/channel ./pkg/config` exits 0.
- [ ] `gofmt -l` on the four in-scope production files prints nothing.
- [ ] No in-scope-adjacent source files outside the in-scope list are modified: `git status --porcelain -- pkg/channel pkg/config` shows only the in-scope files (untracked sibling `plans/64x-*.md` from parallel sessions are expected, not a violation).
- [ ] The `plans/README.md` index row for this plan exists and reflects the final status (advisor maintains the index).

## STOP conditions

Stop and report back (do not improvise) if:

- The code at the locations in "Current state" doesn't match the excerpts.
- A step's verification fails twice after a reasonable fix attempt.
- The fix appears to require touching an out-of-scope file.
- You discover Mattermost or Matrix already has a sender gate (assumption false) — report its location.
- The Matrix `whoami` endpoint shape differs from `{"user_id": ...}` on the homeserver you test against — report; do not guess a different field.

## Maintenance notes

- Default policy is fail-closed `allowlist`; operators must list allowed senders
  (or set `group_policy: open`) — same migration note as plan 570.
- If a future change adds DM-specific handling, mirror dingtalk's
  `DmPolicy`/`GroupPolicy` split (`dingtalk.go:107-109`); today both channels use
  the group policy for all inbound, like Feishu.
- Reviewer should scrutinize: the Matrix self-filter must compare against the
  bot's full `@user:server` id (not a localpart), and dedup must not drop a
  legitimate first event when `event_id` is empty.
- Matrix whoami soft-fail: under `group_policy: open` with a failed whoami the
  self-amplifying loop risk remains (each outbound reply is a new `event_id`, so
  dedup cannot stop it). The default `allowlist` mitigates this; a hard-fail
  whoami (mirroring Mattermost's `Start` error) would close it but needs whoami
  handlers in the `Start` tests (`matrix_test.go:363/384`) — deferred.
- Deferred (report, do not fix): the other ungated adapters (email/sms/whatsapp/
  bluebubbles/http_bridge/ws_bridge) — same family, separate plans.

## Review notes

- Independent cold review (plan reviewer, baseline 8f398631): round 1 REVISE
  (F1 MAJOR — the gate breaks the existing inbound tests, so their updates must
  land in Steps 2/3, not Step 4; match the real Mattermost fixture sender `"u"`
  case-sensitively and add `sender`/`event_id` keys to the Matrix fixtures;
  F2 MINOR — whoami soft-fail "still protects" holds only under `allowlist`;
  F3 MINOR — Matrix `syncLoop` does retry a non-2xx at the transport level).
  All three folded into this text. (A first reviewer stalled on an external
  spec fetch and was replaced; this verdict is from the fresh bounded reviewer.)

## Implementation Status

- **Verdict**: APPROVE（执行阶段 0 修订轮；执行器 `qoqo/Kimi-K3.2-Flash`）
- **Executor worktree / branch**: `.worktrees/645-mattermost-matrix-sender-gate`（已随合入清理）
- **Commits / merge**: `51315d26`（config 字段）→ `508b5e25`（Mattermost 门）→ `fe506d5e`（Matrix 身份/自过滤/去重/门）→ `d62121cf`（测试）。作为第一波首个合入项直接从 `8f398631` `--ff-only` 落到 `dev` `d62121cf`；4 条提交均过 `scripts/check-commit-message.sh`。
- **Documented deviations accepted**: 实际方法名为 `connectAndConsume`（计划写的 `handlePosts` 不存在），门禁位置与摘录一致；env 展开为反射机制无注册表；除计划点名的既有用例外，另有两个阻塞等待 inbound 的 Mattermost 既有子测试同步补 allowlist 配置以防超时；新增测试超出最低 6 条（空 allowlist、空 event_id 不去重、完整 `@user:server` vs localpart、whoami URL/鉴权/非 2xx 与 Start 端到端自过滤/软失败）。
- **Advisor verification (own runs)**: worktree 内 `go test ./pkg/channel ./pkg/config` PASS、`go test -race` Mattermost/Matrix 聚焦 PASS、vet/gofmt/grep/scope/提交信息全部通过；一次性 detached worktree 中仅禁用两处 `senderAllowed` 条件，拒收类子测试全部如期 FAIL（准入正例仍 PASS）。
- **Known residual / follow-ups (not in scope)**:
  - `whoami` 软失败且 `group_policy: open` 时自放大回路风险仍在（计划已记录的取舍；默认 `allowlist` 可挡住未显式白名单 bot 自身的回复）。
  - 相邻既有问题（未改，供后续立项）：Web 渠道设置弹窗 `frontend/src/components/project/ChannelEditDialog.vue:86,104` 把 `[]string` 的 `group_allow_from` 经 `String(...)`/原样 draft 存成字符串，导致 `ParseChannelsSectionJSON` 反序列化失败（Feishu/Telegram/Discord 同类字段同样存在）；YAML/JSON 数组配置正常。
  - 其余无 `senderAllowed` 的入站适配器（bluebubbles/http_bridge/ws_bridge/whatsapp/homeassistant/wecom/signal/email/sms 及 TODO 570 的 slack）按计划只报告未修改。