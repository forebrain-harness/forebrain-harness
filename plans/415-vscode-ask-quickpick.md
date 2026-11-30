# Plan 415（方向→小实现）: 单问题 `user_interaction` 的原生 QuickPick 应答

> **Drift check（先跑）**：`git status --porcelain -- editors/vscode/src editors/vscode/l10n`（本计划只动这几个路径下的文件，外加 `editors/vscode/package.nls.json` 之外的零文件）。有并行会话未提交改动时避让并记一行；`frontend/**`、`plans/**` 的改动与本计划无关。

## Status

- **Priority**: P2
- **Effort**: M
- **Risk**: MED（选项解析错误会把问题误答；必须保守回退）
- **Depends on**: **plans/409**（同一个文件的同一处接缝：`ApprovalDeps` 由 409 引入 `l10n`/`notify`，本计划再补一个 `pick`。409 未落地时先做 409）
- **Category**: direction / feature
- **Planned at**: commit `b9554901`，2026-11-30

## Why this matters（产品价值）

代理问一个是/否或选择题时，用户不必切回面板，在通知里直接选。这是「面板不可见时也能推进回合」的最后一块。

顺带修掉一个**现存的误答**：今天问题类审批被当成工具审批渲染——`approvals.ts:72-74` 只按 `pending.toolName` 是否非空分流，而真实的 ask 带 `toolName: 'user_interaction'`（见证据 §1），于是通知里出现 **Approve/Deny**；点 Approve 走 `POST /api/actions/:id/approve {decision:'accept'}`，引擎对 `user_interaction` 的 accept 语义是「**每个问题都选第一个选项**」（`state/action_service.go:644-670` `AskAnswerSelectFirstOptionEachQuestion`）。用户以为在批准一个工具，实际替自己答完了问题。

## 证据（仓库内，按基线 `b9554901` 实读）

1. **ask 在通知里长什么样**：`pkg/tool/registry.go:513-517` 的闸门带 `ToolName: "user_interaction"`、`ActionKind: "user_interaction"`、`ToolInput: map{"action_id":…, "kind":"user_interaction"}`；`pkg/safety/runtime.go:633-648` 的 default 分支把它变成 `permission_tool_name = "user_interaction"`、`permission_input = {"action_id":…,"kind":"user_interaction"}`。插件侧 `sessionState.ts:33-41` 的 `PendingApproval.permissionInput` 拿到的是**这段 JSON 字符串**，不是问题表单。
2. **问题表单不在 WS 帧里，在 actions 表里**：`state.AskForm`（`pkg/state/action_service.go:609-632`，snake_case：`questions[].{id,prompt,options[].{id,label},allow_multiple,allow_other}`）以 `payload_json` 存进 `fb_actions`（`CreateAsk` :175-215）。
3. **REST 已经把它交出来**：`GET /api/actions?status=pending&session_id=…&limit=50`（`pkg/gateway/api_extra.go:4312-4360`）的行结构 `actionListRow`（:4361-4378）内嵌 `state.Action`，因此带 `payload_json`。插件的 `Approvals.reconcile()`（`approvals.ts:115-130`）**已经在调这个端点**，只是它的 `PendingAction`（:21-23）只声明了 `id`。
4. **解析先例**：web 侧 `frontend/src/composables/usePendingActions.ts:219-245` 的 `parseAskForm` 就是照这份 payload 写的（`allow_multiple`/`allowOther` 两种拼写都认）。照它写，不要自己发明形状。
5. **回答端点**：`POST /api/actions/:id/answer`（路由 `api_extra.go:274`，handler `handleActionsAnswer` :4428 起），body 为 `state.AskAnswer`（:634-641）：`{"answers":[{"question_id":"q1","option_ids":["yes"],"other_text":""}]}`。插件侧 `HttpBackendLike.postJson` 已具备（`approvals.ts:25-28`），今天从未用于 answer。
6. **现状的按钮**：`approvals.ts:72-74`（`pending.toolName ? 警告框含 Approve/Deny : 信息框只给 Open panel`）；`PendingApproval.kind` 已带（`sessionState.ts:33-41`）。

## 设计要点

- **只覆盖子集**：`kind === 'user_interaction'` ＋ 恰好一个问题 ＋ 至少一个带 id 的选项。多问题、`allow_other`、解析失败、REST 失败 → **只给 `Open panel`**（保持现状的安全侧，绝不误答）。
- 表单从 REST list 取（证据 §3），不在 `sessionState` 里做——reducer 是纯函数，没有 http。
- `announce` 是异步的且由 fold 触发，此时可能还没有任何 reconcile 结果 → ask 分支自己去取一次（每窗一次一个 GET，ask 很少见）。
- 工具审批（`shell`/`apply_patch`/`exit_plan_mode`/`request_permissions` 等）**保持** Approve/Deny；只有 `user_interaction` 走新分支。

## Steps

### Step 1: 纯解析函数 ＋ 单测

新建 `editors/vscode/src/askChoice.ts`：

```ts
export interface AskChoice {
  readonly questionId: string;
  readonly prompt: string;
  readonly options: readonly { readonly id: string; readonly label: string }[];
}

/**
 * The one-question subset this surface may answer in place. Mirrors the web's
 * parseAskForm (frontend/src/composables/usePendingActions.ts): the stored
 * payload is snake_case, every shape it cannot fully trust returns null.
 */
export function parseAskChoice(payload: unknown): AskChoice | null;
```

语义：入参可以是 `payload_json` 的字符串或已解析对象；`questions` 不是长度 1 的数组 → `null`；缺 `id`/`prompt` → `null`；`allow_other` 为真 → `null`（自由文本本计划不做）；选项过滤掉缺 `id` 或 `label` 的项，过滤后为空 → `null`。任何畸形输入返回 `null`，**绝不抛**。

新建 `src/askChoice.test.ts` 覆盖：单问题两选项 → 解析出 `questionId/prompt/options`；两个问题 → `null`；问题无选项 → `null`；`allow_other: true` → `null`；畸形 JSON 字符串 → `null`；已解析对象与字符串两种入参等价。

**Verify**：`cd editors/vscode && npm run typecheck && npm test` → 全绿。

### Step 2: 从 REST list 取表单（复用 `reconcile` 的端点）

- `approvals.ts` 的 `PendingAction`（:21-23）改为：
  ```ts
  interface PendingAction {
    readonly id: string;
    readonly payload_json?: string;   // the row's stored AskForm, snake_case
  }
  ```
- 加一个私有取数方法（不要改 `reconcile` 的既有职责）：
  ```ts
  private async fetchAsk(actionId: string): Promise<AskChoice | null> {
    const session = this.deps.boundSession();
    if (!session) return null;
    try {
      const rows = await this.deps.http().getJson<readonly PendingAction[]>(
        `/api/actions?status=pending&session_id=${encodeURIComponent(session)}&limit=50`,
      );
      const row = rows.find((r) => r.id === actionId);
      return row ? parseAskChoice(row.payload_json) : null;
    } catch (err) {
      this.deps.log(`approvals: ask fetch failed: ${err instanceof Error ? err.message : String(err)}`);
      return null;
    }
  }
  ```

**Verify**：`cd editors/vscode && npm run typecheck && npm test` → 全绿。

### Step 3: 接线——ask 不再给 Approve/Deny，改用 QuickPick

- `ApprovalDeps`（409 之后的形状）再加一枚接缝，**不要**直接调 `vscode.window.showQuickPick`（`commands.ts`/`deliverables.ts` 之外的文件同样不走 `node --test`）：
  ```ts
  readonly pick: (items: readonly { label: string }[], placeHolder: string) => Promise<string | undefined>;
  ```
  `extension.ts` 的 `new Approvals({...})` 里补 `pick: (items, placeHolder) => vscode.window.showQuickPick(items.map((i) => ({ label: i.label })), { placeHolder }).then((p) => p?.label)`。
- `announce`（:64-81）按 kind 分流：
  ```ts
  if (pending.kind === 'user_interaction') return this.announceAsk(pending);
  ```
  `announceAsk`：`fetchAsk` → `null` 时走今天的「只给 Open panel」信息框；成功则信息框文案用 `choice.prompt`、按钮 `Answer…`（`this.deps.l10n.t('Answer…')`）＋ `Open panel`；点 `Answer…` 调 `this.deps.pick(choice.options.map((o) => ({ label: o.label })), choice.prompt)`，选中后：
  ```ts
  await this.deps.http().postJson(`/api/actions/${encodeURIComponent(pending.actionId)}/answer`, {
    answers: [{ question_id: choice.questionId, option_ids: [chosenId] }],
  });
  ```
  取值靠 label → id 的映射（`pick` 只回 label；同名 label 视为歧义 → 直接回退 `Open panel`）。失败（reject）时 `notify.error` 提示并保持 `Open panel` 可用。
- 工具审批分支保持原样（`pending.toolName` 非空 → Approve/Deny/Open panel）；ask 走不到那里。
- 文案走 `this.deps.l10n.t(...)`（409 的接缝命名），并同步 `editors/vscode/l10n/bundle.l10n.zh-cn.json`——`src/l10n.test.ts:38-52` 会强制每条 `l10n.t('…')` 字面量都有译文。

**Verify**：`cd editors/vscode && npm run typecheck && npm test` → 全绿。

### Step 4: 单测 ＋ 真机验收

- `src/approvals.test.ts`（409 建的文件）追加：ask（`kind: 'user_interaction'`）＋ `fetchAsk` 返回单问题 → 不出现 Approve/Deny，按钮是 `Answer…`/`Open panel`；点 `Answer…` → `pick` 被调、选中后 `postJson` 打到 `/api/actions/<id>/answer` 且 body 是 `{answers:[{question_id, option_ids:[id]}]}`；多问题/`allow_other`/REST 抛错 → 只有 `Open panel`，**不出现 Approve**。
- 真机：面板不可见时让代理问一个是/否问题（`user_interaction` 工具）→ 通知里出现问题文本与 `Answer…`；选择后回合继续、面板里该卡变成已答。再点一次「Approve 会替用户答题」的路径确认已不可达：通知里不再有 Approve。

**Verify**：`cd editors/vscode && npm test` 全 pass；真机现象写进报告。

## Commands

| 用途 | 命令 | 预期 |
|---|---|---|
| 类型检查 | `cd editors/vscode && npm run typecheck` | exit 0 |
| 测试 | `cd editors/vscode && npm test` | 全 pass（基线 94，1 skip 正常） |

## Scope

**In scope**：`editors/vscode/src/askChoice.ts`（新建）、`src/askChoice.test.ts`（新建）、`src/approvals.ts`、`src/approvals.test.ts`、`src/extension.ts`（只加 `pick` 接线）、`editors/vscode/l10n/bundle.l10n.zh-cn.json`。
**Out of scope**：多问题/自由文本的 native 输入；审批卡本体；webview 侧；引擎侧（`/approve` 对 `user_interaction` 的「选第一个」语义不改，本计划只是不再从原生通知里触发它）。

## Done criteria

- [ ] `parseAskChoice` 有单测（单问题/多问题/无选项/`allow_other`/畸形五态）
- [ ] `npm run typecheck && npm test` 全绿
- [ ] ask 通知里**不出现** Approve/Deny（单测＋真机各一次）
- [ ] 真机问题类审批出现 `Answer…`，选择后回合继续
- [ ] `plans/README.md` 本计划状态行更新

## STOP conditions

- REST list 的 `payload_json` 与 `parseAskChoice` 的实际形状不符（例如某个 schema 版本把它换成嵌套对象）→ 停下报告，不要放宽解析。
- 任何歧义都会导致可能误答（同名选项、多个问题、`allow_other`）→ 该情形一律 `Open panel`，不做特例。
- 需要改引擎侧（`/approve`、`AskAnswer` 形状）或 webview 侧 → 停下报告。

## Maintenance notes

- 回答体格式由 `state.AskAnswer` 决定（`pkg/state/action_service.go:634-641`）；引擎侧改格式时这里要同步。
- `parseAskChoice` 与 web 的 `parseAskForm` 是同一份 payload 的两个读者：payload 变形状时两处同改（web 那份是 `usePendingActions.ts:219-245`）。
- 明确推迟：多问题表单的 native 呈现；`allow_other` 的自由文本输入。