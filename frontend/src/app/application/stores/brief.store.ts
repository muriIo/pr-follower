import { Injectable, effect, inject, signal, untracked } from '@angular/core';
import { BRIEF_GATEWAY } from '../../domain/gateways/brief.gateways';
import { ActionError, ActionErrorCode } from '../../domain/models/action-error.models';
import { BriefProviderStatus, BriefRepositorySetting, PrBriefView } from '../../domain/models/brief.models';
import { LocaleStore } from './locale.store';
import { WorkspaceStore, formatClock } from './workspace.store';

/** A failed load or generation: the code picks `actions.error.<code>`; detail and time fill it. */
export interface BriefFailure {
  readonly code: ActionErrorCode;
  readonly detail: string;
  readonly time: string;
}

/** What the drawer's "Resumo" section shows for the open PR. */
export interface BriefDrawerState {
  readonly prId: number;
  /** `generating` while the reader's or someone else's generation runs. */
  readonly status: 'loading' | 'ready' | 'generating' | 'error';
  readonly view: PrBriefView | null;
  readonly failure: BriefFailure | null;
}

/** The open PR as the store last read it: a change to any field reads the brief again. */
interface LoadedFor {
  readonly prId: number;
  readonly reviews: number;
  readonly locale: string;
}

function failureOf(error: unknown): BriefFailure {
  return error instanceof ActionError
    ? { code: error.code, detail: error.detail, time: error.retryAt ? formatClock(error.retryAt) : '' }
    : { code: 'unknown', detail: '', time: '' };
}

function isAbort(error: unknown): boolean {
  return error instanceof DOMException && error.name === 'AbortError';
}

/**
 * "Brief me" for the PR the drawer shows (docs/implementation-plan.md §8): the provider status (read
 * once per session and again when it changes), the reader's brief in their language, generating and
 * cancelling it, and each repository's "Resumos por IA" switch.
 */
@Injectable({ providedIn: 'root' })
export class BriefStore {
  private readonly gateway = inject(BRIEF_GATEWAY);
  private readonly workspace = inject(WorkspaceStore);
  private readonly locale = inject(LocaleStore);

  /** Null until first read; `off` means no "Resumo" section and no switch. */
  readonly provider = signal<BriefProviderStatus | null>(null);
  readonly state = signal<BriefDrawerState | null>(null);
  readonly settings = signal<Readonly<Record<number, BriefRepositorySetting>>>({});
  readonly settingBusy = signal<Readonly<Record<number, boolean>>>({});

  private statusLoad: Promise<BriefProviderStatus | null> | null = null;
  private load: AbortController | null = null;
  private run: { readonly controller: AbortController; readonly operationId: string; readonly before: BriefDrawerState } | null = null;
  private loadedFor: LoadedFor | null = null;

  constructor() {
    effect(() => {
      const prId = this.workspace.selectedPrId();
      const pr = prId === null ? undefined : this.workspace.prs().find((p) => p.id === prId);
      const next: LoadedFor | null = pr ? { prId: pr.id, reviews: pr.reviews?.length ?? 0, locale: this.locale.locale() } : null;
      untracked(() => {
        if (!next || !pr) {
          this.close();
          return;
        }
        const last = this.loadedFor;
        if (last?.prId !== next.prId || last.reviews !== next.reviews || last.locale !== next.locale) {
          this.loadedFor = next;
          void this.fetch(pr.id, pr.repo, pr.number, next.locale);
        }
      });
    });

    effect(() => {
      const event = this.workspace.liveEvent();
      untracked(() => {
        if (event?.type === 'brief.status_changed') {
          this.statusLoad = null;
          void this.readStatus();
        }
        const current = this.state();
        if (event?.type === 'pull_request.brief_ready' && current && event.pr === current.prId && this.run === null) {
          this.refetch();
        }
      });
    });
  }

  /** "Gerar resumo" (or "Gerar de novo" with replace). Resolves when the generation ends. */
  async generate(replace = false): Promise<void> {
    const current = this.state();
    const pr = current ? this.workspace.prs().find((p) => p.id === current.prId) : undefined;
    if (!current || !pr || this.run) {
      return;
    }
    const controller = new AbortController();
    // Not crypto.randomUUID: browsers offer it only on https or localhost (ADR-0007 only needs a name).
    const operationId = `op-brief-${pr.id}-${Date.now()}`;
    this.run = { controller, operationId, before: current };
    this.state.set({ ...current, status: 'generating', failure: null });
    try {
      const view = await this.gateway.generateBrief(pr.repo, pr.number, this.locale.locale(), replace, { signal: controller.signal, operationId });
      if (this.state()?.prId !== pr.id) {
        return;
      }
      this.state.set({ prId: pr.id, status: view.brief?.status === 'generating' ? 'generating' : 'ready', view, failure: null });
    } catch (error: unknown) {
      if (controller.signal.aborted || isAbort(error) || this.state()?.prId !== pr.id) {
        return;
      }
      this.state.set({ ...current, status: 'error', failure: failureOf(error) });
    } finally {
      if (this.run?.controller === controller) {
        this.run = null;
      }
    }
  }

  /** "Cancelar": stops the reader's generation here and on the server; the last answer comes back. */
  cancel(): void {
    const run = this.run;
    if (!run) {
      return;
    }
    this.run = null;
    run.controller.abort();
    void this.gateway.cancelOperation(run.operationId);
    this.state.set({ ...run.before, status: 'ready', failure: null });
  }

  /** "Tentar de novo": the brief there is, failed or not, is replaced; a failed request is sent again. */
  async retry(): Promise<void> {
    const current = this.state();
    if (!current) {
      return;
    }
    if (current.status === 'error' && current.view === null) {
      this.refetch();
      return;
    }
    await this.generate(!!current.view?.brief);
  }

  async loadSetting(repoId: number): Promise<void> {
    try {
      const setting = await this.gateway.fetchRepositorySetting(repoId);
      this.settings.update((all) => ({ ...all, [repoId]: setting }));
    } catch {
      // The switch stays hidden; the readiness face works without it.
    }
  }

  /** Flips a repository's switch; rejects with the ActionError so the face can say why. */
  async setEnabled(repoId: number, enabled: boolean): Promise<void> {
    this.settingBusy.update((all) => ({ ...all, [repoId]: true }));
    try {
      await this.gateway.setRepositoryEnabled(repoId, enabled);
      await this.loadSetting(repoId);
    } finally {
      this.settingBusy.update((all) => ({ ...all, [repoId]: false }));
    }
  }

  private refetch(): void {
    const current = this.state();
    const pr = current ? this.workspace.prs().find((p) => p.id === current.prId) : undefined;
    if (pr) {
      void this.fetch(pr.id, pr.repo, pr.number, this.locale.locale());
    }
  }

  private close(): void {
    this.load?.abort();
    this.load = null;
    if (this.run) {
      this.cancel();
    }
    this.loadedFor = null;
    this.state.set(null);
  }

  private readStatus(): Promise<BriefProviderStatus | null> {
    this.statusLoad ??= this.gateway.fetchStatus().then(
      (status) => {
        this.provider.set(status);
        return status;
      },
      () => {
        this.statusLoad = null; // the next drawer open asks again
        return null;
      },
    );
    return this.statusLoad;
  }

  private async fetch(prId: number, repo: string, number: number, locale: string): Promise<void> {
    this.load?.abort();
    const controller = new AbortController();
    this.load = controller;
    const status = await this.readStatus();
    if (controller.signal.aborted) {
      return;
    }
    if (status?.state === 'off') {
      this.state.set(null);
      return;
    }
    const shown = this.state()?.prId === prId ? this.state() : null;
    if (!shown) {
      this.state.set({ prId, status: 'loading', view: null, failure: null });
    }
    try {
      const view = await this.gateway.fetchBrief(repo, number, locale, {
        signal: controller.signal,
        operationId: `op-brief-read-${prId}-${Date.now()}`,
      });
      if (controller.signal.aborted || this.run) {
        return;
      }
      const now = this.state();
      if (now?.prId === prId && now.status === 'error' && now.view && view.brief?.status !== 'generating' && view.brief?.createdAt === now.view.brief?.createdAt) {
        return; // the reader's generation failed and nothing was made since: the reason stays
      }
      this.state.set({ prId, status: view.brief?.status === 'generating' ? 'generating' : 'ready', view, failure: null });
    } catch (error: unknown) {
      if (controller.signal.aborted || isAbort(error)) {
        return;
      }
      if (shown?.view) {
        return; // the last answer stays on screen
      }
      this.state.set({ prId, status: 'error', view: null, failure: failureOf(error) });
    } finally {
      if (this.load === controller) {
        this.load = null;
      }
    }
  }
}
