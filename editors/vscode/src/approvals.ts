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
import { approvalDetail, approvalHeadline } from './approvalText';
import type { PendingApproval, SessionState } from './sessionState';

const RECONCILE_MS = 4_000;

/** One row of `GET /api/actions?status=pending&session_id=…`. */
interface PendingAction {
  readonly id: string;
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
    const headline = approvalHeadline(pending);
    const detail = approvalDetail(pending.permissionInput);
    const text = detail ? `${headline}\n${detail}` : headline;
    // Only a tool approval can be answered with two buttons here; a question
    // (`user_interaction` and the like) needs the card in the panel.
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
}