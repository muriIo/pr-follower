import { TestBed } from '@angular/core/testing';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { READINESS_GATEWAY, ReadinessGateway } from '../../domain/gateways/readiness.gateways';
import { TRANSLATION_GATEWAY } from '../../domain/gateways/workspace.gateways';
import { ActionError } from '../../domain/models/action-error.models';
import { ReadinessItemKey, ReadinessItemView, RepositoryReadiness } from '../../domain/models/readiness.models';
import { ReadinessStore, UNDO_WINDOW_MS } from './readiness.store';
import { WorkspaceStore, formatClock } from './workspace.store';

function item(key: ReadinessItemKey, state: ReadinessItemView['state'], dismissedBy?: string): ReadinessItemView {
  return { key, state, dismissal: dismissedBy ? { byLogin: dismissedBy, at: '2026-12-13T10:00:00Z' } : null };
}

function view(repositoryId: number, overrides: Partial<RepositoryReadiness> = {}): RepositoryReadiness {
  return {
    repositoryId,
    done: 1,
    applicable: 2,
    unknown: 0,
    status: 'done',
    items: [item('codeowners', 'done'), item('ci_workflows', 'missing')],
    ...overrides,
  };
}

function setup(initial: RepositoryReadiness = view(7)) {
  const gateway = {
    fetchReadiness: vi.fn(async (id: number) => ({ ...initial, repositoryId: id })),
    dismissItem: vi.fn(async (id: number) => ({ ...initial, repositoryId: id, items: [item('ci_workflows', 'missing', 'ana')] })),
    restoreItem: vi.fn(async (id: number) => ({ ...initial, repositoryId: id })),
    requestCheck: vi.fn(async (id: number) => ({ ...initial, repositoryId: id, status: 'pending' as const })),
  } satisfies ReadinessGateway;
  TestBed.configureTestingModule({
    providers: [
      { provide: READINESS_GATEWAY, useValue: gateway },
      { provide: TRANSLATION_GATEWAY, useValue: { loadDictionary: async () => ({}) } },
    ],
  });
  return { gateway, store: TestBed.inject(ReadinessStore), workspace: TestBed.inject(WorkspaceStore) };
}

describe('ReadinessStore', () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it('loads a repository checklist once and caches it by repository id', async () => {
    const { gateway, store } = setup();

    await store.open(7);

    expect(gateway.fetchReadiness).toHaveBeenCalledTimes(1);
    expect(store.views()[7].items.length).toBe(2);
    expect(store.errors()[7]).toBeUndefined();
  });

  it('works where the browser has no crypto.randomUUID (a panel served over plain http)', async () => {
    vi.stubGlobal('crypto', {});
    try {
      const { gateway, store } = setup();

      await store.open(7);
      await store.dismiss(7, 'ci_workflows');

      expect(store.errors()[7]).toBeUndefined();
      expect(gateway.dismissItem).toHaveBeenCalledWith(7, 'ci_workflows', expect.objectContaining({ operationId: expect.stringMatching(/^op-readiness-7-/) }));
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('does not fetch twice when the card is opened again while the first load runs', async () => {
    const { gateway, store } = setup();

    await Promise.all([store.open(7), store.open(7)]);

    expect(gateway.fetchReadiness).toHaveBeenCalledTimes(1);
  });

  it('reads the checklist again when a card that was already loaded flips back open', async () => {
    const { gateway, store } = setup();

    await store.open(7);
    await store.open(7);

    expect(gateway.fetchReadiness).toHaveBeenCalledTimes(2);
  });

  it('keeps the error code of a failed load and clears it when the next load works', async () => {
    const { gateway, store } = setup();
    gateway.fetchReadiness.mockRejectedValueOnce(new ActionError('unavailable', 'no readiness'));

    await store.open(7);
    expect(store.errors()[7]?.code).toBe('unavailable');
    expect(store.views()[7]).toBeUndefined();

    await store.open(7);
    expect(store.errors()[7]).toBeUndefined();
    expect(store.views()[7]).toBeDefined();
  });

  it('keeps what the ActionError carries: GitHub\'s detail and, for a limit, the time to come back', async () => {
    const { gateway, store } = setup();
    const retryAt = '2026-12-13T15:30:00Z';
    gateway.fetchReadiness.mockRejectedValueOnce(new ActionError('rate_limited', 'slow down', retryAt));

    await store.open(7);

    expect(store.errors()[7]).toEqual({ code: 'rate_limited', detail: 'slow down', time: formatClock(retryAt) });
  });

  it('reports a failure that is not an ActionError as the unknown code', async () => {
    const { gateway, store } = setup();
    gateway.fetchReadiness.mockRejectedValueOnce(new TypeError('network'));

    await store.open(7);

    expect(store.errors()[7]?.code).toBe('unknown');
  });

  it('marks the repository busy while a call is in flight', async () => {
    const { gateway, store } = setup();
    let release!: (value: RepositoryReadiness) => void;
    gateway.fetchReadiness.mockReturnValueOnce(new Promise((resolve) => (release = resolve)));

    const pending = store.open(7);
    expect(store.busy()[7]).toBe(true);

    release(view(7));
    await pending;
    expect(store.busy()[7]).toBeFalsy();
  });

  it('dismisses an item through the gateway, shows the answer and offers an undo', async () => {
    const { gateway, store } = setup();
    await store.open(7);

    await store.dismiss(7, 'ci_workflows');

    expect(gateway.dismissItem).toHaveBeenCalledWith(7, 'ci_workflows', expect.anything());
    expect(store.views()[7].items[0].dismissal?.byLogin).toBe('ana');
    expect(store.undo()).toEqual({ repoId: 7, key: 'ci_workflows' });
  });

  it('undoes the last dismissal by restoring the item', async () => {
    const { gateway, store } = setup();
    await store.dismiss(7, 'ci_workflows');

    await store.undoDismissal();

    expect(gateway.restoreItem).toHaveBeenCalledWith(7, 'ci_workflows', expect.anything());
    expect(store.views()[7].items[1].state).toBe('missing');
    expect(store.undo()).toBeNull();
  });

  it('lets the undo lapse after a few seconds', async () => {
    const { store } = setup();
    await store.dismiss(7, 'ci_workflows');

    vi.advanceTimersByTime(UNDO_WINDOW_MS - 1);
    expect(store.undo()).not.toBeNull();
    vi.advanceTimersByTime(1);

    expect(store.undo()).toBeNull();
  });

  it('keeps the view and offers no undo when the dismissal fails', async () => {
    const { gateway, store } = setup();
    await store.open(7);
    gateway.dismissItem.mockRejectedValueOnce(new ActionError('not_found'));

    await store.dismiss(7, 'ci_workflows');

    expect(store.errors()[7]?.code).toBe('not_found');
    expect(store.views()[7].items.length).toBe(2);
    expect(store.undo()).toBeNull();
  });

  it('restores a dismissed item and drops an undo that pointed at it', async () => {
    const { gateway, store } = setup();
    await store.dismiss(7, 'ci_workflows');

    await store.restore(7, 'ci_workflows');

    expect(gateway.restoreItem).toHaveBeenCalledWith(7, 'ci_workflows', expect.anything());
    expect(store.undo()).toBeNull();
  });

  it('re-queues the check and shows the pending answer', async () => {
    const { gateway, store } = setup();
    await store.open(7);

    await store.recheck(7);

    expect(gateway.requestCheck).toHaveBeenCalledWith(7, expect.anything());
    expect(store.views()[7].status).toBe('pending');
  });

  describe('freshness', () => {
    const summary = (done: number, status: RepositoryReadiness['status'] = 'done') => ({ done, applicable: 2, unknown: 0, status });

    it('reads a loaded repository again when the workspace reports a different readiness summary', async () => {
      const { gateway, store, workspace } = setup();
      workspace.repos.set([{ id: 7, name: 'acme/web', branch: 'main', readiness: summary(1) }]);
      await store.open(7);
      TestBed.tick();
      expect(gateway.fetchReadiness).toHaveBeenCalledTimes(1);

      workspace.repos.set([{ id: 7, name: 'acme/web', branch: 'main', readiness: summary(2) }]);
      TestBed.tick();
      await vi.advanceTimersByTimeAsync(0);

      expect(gateway.fetchReadiness).toHaveBeenCalledTimes(2);
    });

    it('leaves repositories that were never opened, and unchanged summaries, alone', async () => {
      const { gateway, store, workspace } = setup();
      workspace.repos.set([
        { id: 7, name: 'acme/web', branch: 'main', readiness: summary(1) },
        { id: 8, name: 'acme/api', branch: 'main', readiness: summary(1) },
      ]);
      await store.open(7);
      TestBed.tick();

      workspace.repos.set([
        { id: 7, name: 'acme/web', branch: 'main', readiness: summary(1) },
        { id: 8, name: 'acme/api', branch: 'main', readiness: summary(2) },
      ]);
      TestBed.tick();
      await vi.advanceTimersByTimeAsync(0);

      expect(gateway.fetchReadiness).toHaveBeenCalledTimes(1);
    });

    it('aborts a read in flight when a newer snapshot arrives, and keeps only the newer answer', async () => {
      const { gateway, store, workspace } = setup();
      workspace.repos.set([{ id: 7, name: 'acme/web', branch: 'main', readiness: summary(1) }]);
      await store.open(7);
      TestBed.tick();

      const reads: { signal?: AbortSignal; answer: (done: number) => void }[] = [];
      gateway.fetchReadiness.mockImplementation(
        (id: number, options?: { signal?: AbortSignal }) =>
          new Promise<RepositoryReadiness>((resolve) =>
            reads.push({ signal: options?.signal, answer: (done) => resolve(view(id, { done, applicable: 2 })) }),
          ),
      );
      workspace.repos.set([{ id: 7, name: 'acme/web', branch: 'main', readiness: summary(2) }]);
      TestBed.tick();
      workspace.repos.set([{ id: 7, name: 'acme/web', branch: 'main', readiness: summary(2, 'checking') }]);
      TestBed.tick();

      expect(reads.length).toBe(2);
      expect(reads[0].signal?.aborted).toBe(true);
      expect(reads[1].signal?.aborted).toBe(false);

      reads[1].answer(2);
      await vi.advanceTimersByTimeAsync(0);
      reads[0].answer(1);
      await vi.advanceTimersByTimeAsync(0);

      expect(store.views()[7].done).toBe(2);
      expect(store.busy()[7]).toBeFalsy();
    });
  });
});
