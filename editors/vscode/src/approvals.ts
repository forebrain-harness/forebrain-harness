// Native approval notifications.
//
// The panel's own card is where an approval is answered in full — rules,
// prefixes and all. This is the doorway for when the panel is not on screen:
// one notification with Approve and Deny, decided over REST (the receipt of an
// `approve_action` op goes back only to the connection that sent it, so the
// socket could never learn the outcome).
//
// Nothing tells an observer connection that an approval was answered
// elsewhere, so a pending list is reconciled against this window's app server
// every few seconds. That list is also the only thing the bell icon in the
// status bar can trust: a decision made in the panel, in a terminal or in
// another window shows up here as the id disappearing.
import { parseAskChoice, type AskChoice } from './askChoice';
import { approvalDetail, approvalHeadline, isPermissionRequest, type ApprovalPayload } from './approvalText';
import type { PendingApproval, SessionState } from './sessionState';

const RECONCILE_MS = 4_000;

/** One row of `GET /api/actions?status=pending&session_id=…`. */
interface PendingAction {
  readonly id: string;
  /** The row's stored payload, snake_case: the engine's own record of what the
   *  call wants — an ask's form, a command's sandbox markers. */
  readonly payload_json?: string;
}

export interface HttpBackendLike {
  getJson<T>(path: string): Promise<T>;
  postJson<T>(path: string, body: unknown): Promise<T>;
}

export interface ApprovalDeps {
  /** The REST surface of this window's app server. */
  readonly http: () => HttpBackendLike;
  readonly boundSession: () => string | undefined;
  readonly notificationsEnabled: () => boolean;
  readonly focusPanel: () => void;
  /** The pending ids the app server still knows — the state owner drops the rest. */
  readonly reconciled: (pendingIds: readonly string[]) => void;
  readonly log: (line: string) => void;
  /**
   * The host UI seam: localized strings and the native notifications. The field
   * must stay named `l10n` so the translation-completeness gate (which scans
   * for string literals passed to `l10n.t`) still sees every message.
   */
  readonly l10n: { t: (source: string, ...args: unknown[]) => string };
  readonly notify: {
    readonly warning: (message: string, ...items: string[]) => Promise<string | undefined>;
    readonly information: (message: string, ...items: string[]) => Promise<string | undefined>;
    readonly error: (message: string) => Promise<void>;
  };
  /**
   * The one-choice seam, kept out of `vscode` so this file stays testable under
   * `node --test`. It resolves to the picked label, or undefined when dismissed.
   */
  readonly pick: (items: readonly { label: string }[], placeHolder: string) => Promise<string | undefined>;
}

export class Approvals {
  private timer?: NodeJS.Timeout;
  private disposed = false;

  constructor(private readonly deps: ApprovalDeps) {}

  /** After every fold: announce what is new, and keep the reconcile timer honest. */
  onState(previous: SessionState, next: SessionState, panelVisible: boolean): void {
    const known = new Set(previous.pending.map((p) => p.actionId));
    for (const pending of next.pending) {
      if (known.has(pending.actionId)) continue;
      // With the panel on screen the card is already in front of the user; a
      // notification on top of it would only be a second one.
      if (!panelVisible && this.deps.notificationsEnabled()) void this.announce(pending);
    }
    this.schedule(next.pending.length > 0);
  }

  dispose(): void {
    this.disposed = true;
    this.stop();
  }

  private async announce(pending: PendingApproval): Promise<void> {
    // A question is not a tool approval: the engine's accept answers every
    // question with its first option, which is not the user's answer.
    if (pending.kind === 'user_interaction') {
      await this.announceAsk(pending);
      return;
    }
    // What the approval changes is in the stored payload, which the socket
    // frame does not carry: whether a command would run outside the sandbox
    // is the one thing the headline must not leave out.
    const text = this.notificationText(pending, await this.fetchPayload(pending.actionId));
    // Only a call the panel answers with a plain yes gets two buttons here. A
    // permission request is granted for how long it lasts, over a list the
    // reader has to see — and the engine refuses a plain "accept" for it.
    const plainYes = Boolean(pending.toolName) && !isPermissionRequest(pending);
    const approve = this.deps.l10n.t('Approve');
    const openPanel = this.deps.l10n.t('Open panel');
    const choice = plainYes
      ? await this.deps.notify.warning(text, approve, this.deps.l10n.t('Deny'), openPanel)
      : await this.deps.notify.information(text, openPanel);
    if (choice === openPanel) {
      this.deps.focusPanel();
      return;
    }
    if (choice === undefined || !plainYes) return; // dismissed: the card in the panel still stands
    await this.decide(pending.actionId, choice === approve ? 'accept' : 'deny');
  }

  /** The notification's first and second line, shared by both paths. */
  private notificationText(pending: PendingApproval, payload: ApprovalPayload = {}): string {
    const headline = approvalHeadline(pending, payload, this.deps.l10n);
    // A permission request's input is the engine's name for the request, not
    // a thing to show; the panel's card lists what it asks for.
    const detail = isPermissionRequest(pending) ? '' : approvalDetail(pending.permissionInput, payload);
    return detail ? `${headline}\n${detail}` : headline;
  }

  /** The stored payload of one pending action: what the engine wrote the call
   *  wants. A row the app server cannot give leaves an empty payload, and the
   *  headline then says only what is true of every approval. */
  private async fetchPayload(actionId: string): Promise<ApprovalPayload> {
    const row = await this.fetchPendingRow(actionId);
    const raw = row?.payload_json?.trim();
    if (!raw) return {};
    try {
      const parsed: unknown = JSON.parse(raw);
      return parsed && typeof parsed === 'object' && !Array.isArray(parsed) ? (parsed as ApprovalPayload) : {};
    } catch {
      return {};
    }
  }

  /**
   * A question the user can answer without the panel: one question, no free
   * text. Anything else keeps the safe fallback — Open panel and nothing that
   * could answer for the user.
   */
  private async announceAsk(pending: PendingApproval): Promise<void> {
    const openPanel = this.deps.l10n.t('Open panel');
    const choice = await this.fetchAsk(pending.actionId);
    if (!choice) {
      const picked = await this.deps.notify.information(this.notificationText(pending), openPanel);
      if (picked === openPanel) this.deps.focusPanel();
      return;
    }
    const answer = this.deps.l10n.t('Answer…');
    const picked = await this.deps.notify.information(choice.prompt, answer, openPanel);
    if (picked === openPanel) {
      this.deps.focusPanel();
      return;
    }
    if (picked !== answer) return; // dismissed: the card in the panel still stands
    await this.answerAsk(pending, choice);
  }

  /** Posts the chosen option. The pick seam returns a label, so labels must be unique. */
  private async answerAsk(pending: PendingApproval, choice: AskChoice): Promise<void> {
    const openPanel = this.deps.l10n.t('Open panel');
    try {
      const chosen = await this.deps.pick(
        choice.options.map((option) => ({ label: option.label })),
        choice.prompt,
      );
      if (chosen === undefined) return; // dismissed: the card in the panel still stands
      const matches = choice.options.filter((option) => option.label === chosen);
      if (matches.length !== 1) {
        // Two options sharing a label cannot be told apart from the pick alone.
        this.deps.focusPanel();
        return;
      }
      await this.deps.http().postJson(`/api/actions/${encodeURIComponent(pending.actionId)}/answer`, {
        answers: [{ question_id: choice.questionId, option_ids: [matches[0].id] }],
      });
    } catch (err) {
      const detail = err instanceof Error ? err.message : String(err);
      await this.deps.notify.error(this.deps.l10n.t('Forebrain could not answer that question: {0}', detail));
      // The answer did not land; the panel's card is still the way in.
      await this.deps.notify.information(choice.prompt, openPanel);
    }
  }

  private async decide(actionId: string, decision: 'accept' | 'deny'): Promise<void> {
    const verb = decision === 'accept' ? 'approve' : 'deny';
    try {
      await this.deps.http().postJson(`/api/actions/${encodeURIComponent(actionId)}/${verb}`, {
        decision,
      });
    } catch (err) {
      const detail = err instanceof Error ? err.message : String(err);
      void this.deps.notify.error(
        decision === 'accept'
          ? this.deps.l10n.t('Forebrain could not approve that action: {0}', detail)
          : this.deps.l10n.t('Forebrain could not deny that action: {0}', detail),
      );
    }
  }

  private schedule(wanted: boolean): void {
    if (this.disposed) return;
    if (!wanted) {
      this.stop();
      return;
    }
    if (this.timer) return;
    this.timer = setInterval(() => void this.reconcile(), RECONCILE_MS);
  }

  private stop(): void {
    if (!this.timer) return;
    clearInterval(this.timer);
    this.timer = undefined;
  }

  private async reconcile(): Promise<void> {
    const session = this.deps.boundSession();
    if (!session) return;
    try {
      const actions = await this.deps
        .http()
        .getJson<readonly PendingAction[]>(
          `/api/actions?status=pending&session_id=${encodeURIComponent(session)}&limit=50`,
        );
      this.deps.reconciled(actions.map((action) => action.id));
    } catch (err) {
      // An app server that cannot answer leaves the list as it was; the next
      // tick asks again, and a restart clears it anyway.
      this.deps.log(`approvals: reconcile failed: ${err instanceof Error ? err.message : String(err)}`);
    }
  }

  private async fetchAsk(actionId: string): Promise<AskChoice | null> {
    const row = await this.fetchPendingRow(actionId);
    return row ? parseAskChoice(row.payload_json) : null;
  }

  /** One pending action's row, from the list the app server keeps; null when
   *  the app server cannot answer, and the next tick or the panel still can. */
  private async fetchPendingRow(actionId: string): Promise<PendingAction | null> {
    const session = this.deps.boundSession();
    if (!session) return null;
    try {
      const rows = await this.deps
        .http()
        .getJson<readonly PendingAction[]>(
          `/api/actions?status=pending&session_id=${encodeURIComponent(session)}&limit=50`,
        );
      return rows.find((r) => r.id === actionId) ?? null;
    } catch (err) {
      this.deps.log(`approvals: pending row fetch failed: ${err instanceof Error ? err.message : String(err)}`);
      return null;
    }
  }
}