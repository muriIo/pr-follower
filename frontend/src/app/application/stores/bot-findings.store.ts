import { Injectable, effect, inject, signal, untracked } from '@angular/core';
import { BOT_FINDINGS_GATEWAY } from '../../domain/gateways/bot-findings.gateways';
import { ActionError, ActionErrorCode } from '../../domain/models/action-error.models';
import { BotFindingsView } from '../../domain/models/bot-findings.models';
import { WorkspaceStore, formatClock } from './workspace.store';

/** A failed load: the code picks `actions.error.<code>`; detail and time fill its `{detail}` and `{time}`. */
export interface BotFindingsFailure {
  readonly code: ActionErrorCode;
  readonly detail: string;
  readonly time: string;
}

/** What the drawer's bot section shows for the open PR. */
export interface BotFindingsState {
  readonly prId: number;
  /** `loading` only when nothing is cached: a cached answer shows at once while it refreshes. */
  readonly status: 'loading' | 'ready' | 'error';
  readonly view: BotFindingsView | null;
  readonly failure: BotFindingsFailure | null;
}

/** How many PRs' answers are kept for reopening a drawer. */
const MAX_CACHED_PRS = 50;

/**
 * Review bots' findings on the PR the drawer shows (docs/implementation-plan.md §7), read from the
 * API when the drawer opens and again when the PR gets a new review. Answers are cached per PR,
 * so a reopened drawer shows the last one while it refreshes.
 */
@Injectable({ providedIn: 'root' })
export class BotFindingsStore {
  private readonly gateway = inject(BOT_FINDINGS_GATEWAY);
  private readonly workspace = inject(WorkspaceStore);

  readonly state = signal<BotFindingsState | null>(null);

  private readonly cache = new Map<number, BotFindingsView>();
  private load: AbortController | null = null;
  /** The open PR and its review count when last read: a change to either reads again. */
  private loadedFor: { readonly prId: number; readonly reviews: number } | null = null;

  constructor() {
    effect(() => {
      const prId = this.workspace.selectedPrId();
      const pr = prId === null ? undefined : this.workspace.prs().find((p) => p.id === prId);
      const reviews = pr?.reviews?.length ?? 0;
      untracked(() => {
        if (!pr) {
          this.close();
          return;
        }
        if (this.loadedFor?.prId !== pr.id || this.loadedFor.reviews !== reviews) {
          this.loadedFor = { prId: pr.id, reviews };
          void this.fetch(pr.id, pr.repo, pr.number);
        }
      });
    });
  }

  /** "Tentar de novo" after a failure. */
  async retry(): Promise<void> {
    const current = this.state();
    const pr = current ? this.workspace.prs().find((p) => p.id === current.prId) : undefined;
    if (pr) {
      await this.fetch(pr.id, pr.repo, pr.number);
    }
  }

  private close(): void {
    this.load?.abort();
    this.load = null;
    this.loadedFor = null;
    this.state.set(null);
  }

  private async fetch(prId: number, repo: string, number: number): Promise<void> {
    this.load?.abort();
    const controller = new AbortController();
    this.load = controller;
    const cached = this.cache.get(prId) ?? null;
    this.state.set({ prId, status: cached ? 'ready' : 'loading', view: cached, failure: null });
    try {
      // Not crypto.randomUUID: browsers offer it only on https or localhost (ADR-0007 only needs a name).
      const view = await this.gateway.fetchBotFindings(repo, number, {
        signal: controller.signal,
        operationId: `op-bot-findings-${prId}-${Date.now()}`,
      });
      if (controller.signal.aborted) {
        return;
      }
      this.remember(prId, view);
      this.state.set({ prId, status: 'ready', view, failure: null });
    } catch (error: unknown) {
      if (controller.signal.aborted) {
        return;
      }
      if (cached) {
        return; // the cached answer stays on screen; the next open or review tries again
      }
      const failure: BotFindingsFailure =
        error instanceof ActionError
          ? { code: error.code, detail: error.detail, time: error.retryAt ? formatClock(error.retryAt) : '' }
          : { code: 'unknown', detail: '', time: '' };
      this.state.set({ prId, status: 'error', view: null, failure });
    } finally {
      if (this.load === controller) {
        this.load = null;
      }
    }
  }

  private remember(prId: number, view: BotFindingsView): void {
    this.cache.delete(prId);
    this.cache.set(prId, view);
    if (this.cache.size > MAX_CACHED_PRS) {
      const oldest = this.cache.keys().next().value;
      if (oldest !== undefined) {
        this.cache.delete(oldest);
      }
    }
  }
}
