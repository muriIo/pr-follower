import { Injectable, effect, inject, signal, untracked } from '@angular/core';
import { READINESS_GATEWAY } from '../../domain/gateways/readiness.gateways';
import { ActionRequestOptions } from '../../domain/gateways/workspace.gateways';
import { ActionError, ActionErrorCode } from '../../domain/models/action-error.models';
import { WorkspaceStore, formatClock } from './workspace.store';
import { ReadinessItemKey, ReadinessSummary, RepositoryReadiness } from '../../domain/models/readiness.models';

/** A failed call: the code picks `actions.error.<code>`; detail and time fill its `{detail}` and `{time}`. */
export interface ReadinessFailure {
  readonly code: ActionErrorCode;
  readonly detail: string;
  readonly time: string;
}

/** How long "desfazer" stays offered after a dismissal. */
export const UNDO_WINDOW_MS = 8000;

/**
 * Repository readiness checklists (docs/implementation-plan.md §6), cached per repository for the
 * card's readiness face.
 */
@Injectable({ providedIn: 'root' })
export class ReadinessStore {
  private readonly gateway = inject(READINESS_GATEWAY);
  private readonly workspace = inject(WorkspaceStore);

  /** The last checklist the API answered, by repository id. */
  readonly views = signal<Readonly<Record<number, RepositoryReadiness>>>({});
  /** The last failed call (`actions.error.<code>` and its params), by repository id; unset once a call works. */
  readonly errors = signal<Readonly<Record<number, ReadinessFailure>>>({});
  /** A call for the repository is in flight. */
  readonly busy = signal<Readonly<Record<number, boolean>>>({});

  /** Loads in flight, by repository id: one per repository, abortable when a newer snapshot supersedes it. */
  private readonly loading = new Map<number, AbortController>();
  private undoTimer: ReturnType<typeof setTimeout> | null = null;

  /** The last dismissal, while "desfazer" is offered. */
  readonly undo = signal<{ readonly repoId: number; readonly key: ReadinessItemKey } | null>(null);

  /** "Não se aplica": shared by the repository's followers; "desfazer" is offered for a few seconds. */
  async dismiss(repoId: number, key: ReadinessItemKey): Promise<void> {
    const worked = await this.call(repoId, (options) => this.gateway.dismissItem(repoId, key, options));
    if (worked) {
      this.offerUndo({ repoId, key });
    }
  }

  async restore(repoId: number, key: ReadinessItemKey): Promise<void> {
    await this.call(repoId, (options) => this.gateway.restoreItem(repoId, key, options));
    const offered = this.undo();
    if (offered?.repoId === repoId && offered.key === key) {
      this.clearUndo();
    }
  }

  /** "Verificar de novo": re-queues the check. The answer is `pending`, so the face shows "verificando…". */
  async recheck(repoId: number): Promise<void> {
    await this.call(repoId, (options) => this.gateway.requestCheck(repoId, options));
  }

  /** The toast's "desfazer": restores what was dismissed last. */
  async undoDismissal(): Promise<void> {
    const offered = this.undo();
    if (offered) {
      await this.restore(offered.repoId, offered.key);
    }
  }

  /** Forgets the failure the face showed once the user has read it. */
  clearError(repoId: number): void {
    this.errors.update((errors) => withoutKey(errors, repoId));
  }

  constructor() {
    // The workspace snapshot carries each repository's ring numbers and check status and is kept
    // live by the event stream: when they no longer match the checklist held here, read it again
    // so an open face follows what the server just found.
    effect(() => {
      const repos = this.workspace.repos();
      untracked(() => {
        for (const repo of repos) {
          const held = repo.id === undefined ? undefined : this.views()[repo.id];
          if (repo.id !== undefined && repo.readiness && held && !sameSummary(held, repo.readiness)) {
            void this.refresh(repo.id);
          }
        }
      });
    });
  }

  /** Loads the checklist when a card flips; a second call while one is loading joins it. */
  async open(repoId: number): Promise<void> {
    if (this.loading.has(repoId)) {
      return;
    }
    await this.load(repoId);
  }

  /** A newer snapshot supersedes a load still running: its answer would be older than the snapshot. */
  private async refresh(repoId: number): Promise<void> {
    this.loading.get(repoId)?.abort();
    await this.load(repoId);
  }

  private async load(repoId: number): Promise<void> {
    const controller = new AbortController();
    this.loading.set(repoId, controller);
    try {
      await this.call(repoId, () => this.gateway.fetchReadiness(repoId, { signal: controller.signal }), controller.signal);
    } finally {
      if (this.loading.get(repoId) === controller) {
        this.loading.delete(repoId);
      }
    }
  }

  /** Runs one gateway call: busy while it runs, the answer replaces the cached view, a failure is kept as a code. */
  private async call(
    repoId: number,
    run: (options: ActionRequestOptions) => Promise<RepositoryReadiness>,
    superseded?: AbortSignal,
  ): Promise<boolean> {
    this.setFlag(this.busy, repoId, true);
    try {
      // Not crypto.randomUUID: browsers offer it only on https or localhost, and a panel may be served
      // over plain http inside a company network. The id only names the request (nothing cancels it).
      const answer = await run({ operationId: `op-readiness-${repoId}-${Date.now()}` });
      if (superseded?.aborted) {
        return true;
      }
      this.views.update((views) => ({ ...views, [repoId]: answer }));
      this.errors.update((errors) => withoutKey(errors, repoId));
      return true;
    } catch (error) {
      if (superseded?.aborted) {
        return true;
      }
      const failure: ReadinessFailure =
        error instanceof ActionError
          ? { code: error.code, detail: error.detail, time: error.retryAt ? formatClock(error.retryAt) : '' }
          : { code: 'unknown', detail: '', time: '' };
      this.errors.update((errors) => ({ ...errors, [repoId]: failure }));
      return false;
    } finally {
      // A superseded load leaves the flag to the load that replaced it.
      if (!superseded?.aborted) {
        this.setFlag(this.busy, repoId, false);
      }
    }
  }

  private offerUndo(offer: { readonly repoId: number; readonly key: ReadinessItemKey }): void {
    this.clearUndo();
    this.undo.set(offer);
    this.undoTimer = setTimeout(() => this.clearUndo(), UNDO_WINDOW_MS);
  }

  private clearUndo(): void {
    if (this.undoTimer !== null) {
      clearTimeout(this.undoTimer);
      this.undoTimer = null;
    }
    this.undo.set(null);
  }

  private setFlag(target: typeof this.busy, repoId: number, on: boolean): void {
    target.update((flags) => (on ? { ...flags, [repoId]: true } : withoutKey(flags, repoId)));
  }
}

function sameSummary(a: ReadinessSummary, b: ReadinessSummary): boolean {
  return a.done === b.done && a.applicable === b.applicable && a.unknown === b.unknown && a.status === b.status && a.errorCode === b.errorCode;
}

function withoutKey<T>(record: Readonly<Record<number, T>>, key: number): Record<number, T> {
  const { [key]: _removed, ...rest } = record;
  return rest;
}
