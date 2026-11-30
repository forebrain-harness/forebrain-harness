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
import { approvalDetail, approvalHeadline } from './approvalText';
import type { PendingApproval, SessionState } from './sessionState';

const RECONCILE_MS = 4_000;

/** One row of `GET /api/actions?status=pending&session_id=…`. */
interface PendingAction {
  readonly id: string;
  /** The row's stored AskForm, snake_case; the question card reads it. */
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
    const text = this.notificationText(pending);
    // Only a tool approval can be answered with two buttons here.
    const approve = this.deps.l10n.t('Approve');
    const openPanel = this.deps.l10n.t('Open panel');
    const choice = pending.toolName
      ? await this.deps.notify.warning(text, approve, this.deps.l10n.t('Deny'), openPanel)
      : await this.deps.notify.information(text, openPanel);
    if (choice === openPanel) {
      this.deps.focusPanel();
      return;
    }
    if (choice === undefined) return; // dismissed: the card in the panel still stands
    await this.decide(pending.actionId, choice === approve ? 'accept' : 'deny');
  }

  /** The notification's first and second line, shared by both paths. */
  private notificationText(pending: PendingApproval): string {
    const headline = approvalHeadline(pending);
    const detail = approvalDetail(pending.permissionInput);
    return detail ? `${headline}\n${detail}` : headline;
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

  /**
   * The ask form behind one pending id, or null when it is not the one-question
   * subset this surface may answer. The form is not in the socket frame; the
   * pending list already fetched from the app server is where it lives.
   */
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
}