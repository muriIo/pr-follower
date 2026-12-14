import { TestBed } from '@angular/core/testing';
import { describe, expect, it, vi } from 'vitest';
import { BOT_FINDINGS_GATEWAY, BotFindingsGateway } from '../../domain/gateways/bot-findings.gateways';
import { ActionRequestOptions, TRANSLATION_GATEWAY } from '../../domain/gateways/workspace.gateways';
import { ActionError } from '../../domain/models/action-error.models';
import { BotFindingsView } from '../../domain/models/bot-findings.models';
import { PullRequestItem, ReviewItem } from '../../domain/models/workspace.models';
import { BotFindingsStore } from './bot-findings.store';
import { WorkspaceStore, formatClock } from './workspace.store';

function view(summary = 'Guard the map.'): BotFindingsView {
  return {
    enabled: true,
    threadsTotal: 1,
    truncated: false,
    findings: [
      {
        bot: 'coderabbitai',
        botAvatarUrl: '',
        severity: 'high',
        summary,
        text: summary,
        path: 'a.go',
        line: 1,
        owned: true,
        resolved: false,
        resolvedBy: '',
        outdated: false,
        replies: 0,
        url: 'https://github.com/x',
      },
    ],
  };
}

function pr(id: number, reviews: readonly ReviewItem[] = []): PullRequestItem {
  return { id, number: id * 10, repo: 'acme/web', reviews } as unknown as PullRequestItem;
}

const review: ReviewItem = { reviewer: 'coderabbitai', state: 'commented', current: true } as ReviewItem;

function setup(fetch: BotFindingsGateway['fetchBotFindings']) {
  const gateway = { fetchBotFindings: vi.fn(fetch) };
  TestBed.configureTestingModule({
    providers: [
      { provide: BOT_FINDINGS_GATEWAY, useValue: gateway },
      { provide: TRANSLATION_GATEWAY, useValue: { loadDictionary: async () => ({}) } },
    ],
  });
  const store = TestBed.inject(BotFindingsStore);
  const workspace = TestBed.inject(WorkspaceStore);
  workspace.prs.set([pr(1), pr(2)]);
  return { gateway, store, workspace };
}

/** Opens the drawer on a PR and lets the store's effect run. */
function open(workspace: WorkspaceStore, prId: number | null): void {
  workspace.selectedPrId.set(prId);
  TestBed.tick();
}

describe('BotFindingsStore', () => {
  it('loads the open PR’s findings: loading first, then ready', async () => {
    let answer!: (v: BotFindingsView) => void;
    const { gateway, store, workspace } = setup(() => new Promise((resolve) => (answer = resolve)));

    open(workspace, 1);
    expect(gateway.fetchBotFindings).toHaveBeenCalledWith('acme/web', 10, expect.objectContaining({ signal: expect.any(AbortSignal) }));
    expect(store.state()).toEqual({ prId: 1, status: 'loading', view: null, failure: null });

    answer(view());
    await vi.waitFor(() => expect(store.state()?.status).toBe('ready'));
    expect(store.state()?.view?.findings[0].summary).toBe('Guard the map.');
  });

  it('shows a PR’s last findings at once when reopened, and refreshes them quietly', async () => {
    const answers = [view('first'), view('second')];
    const { gateway, store, workspace } = setup(async () => answers.shift()!);
    open(workspace, 1);
    await vi.waitFor(() => expect(store.state()?.status).toBe('ready'));
    open(workspace, null);
    expect(store.state()).toBeNull();

    open(workspace, 1);
    expect(store.state()).toEqual({ prId: 1, status: 'ready', view: view('first'), failure: null });
    await vi.waitFor(() => expect(store.state()?.view?.findings[0].summary).toBe('second'));
    expect(gateway.fetchBotFindings).toHaveBeenCalledTimes(2);
  });

  it('reports a failure with its code when there is nothing cached, and retries on demand', async () => {
    const failures = [new ActionError('rate_limited', 'slow down', '2026-12-14T15:00:00Z')];
    const { gateway, store, workspace } = setup(async () => {
      const failure = failures.shift();
      if (failure) throw failure;
      return view();
    });
    open(workspace, 1);
    await vi.waitFor(() => expect(store.state()?.status).toBe('error'));
    expect(store.state()?.failure).toEqual({ code: 'rate_limited', detail: 'slow down', time: formatClock('2026-12-14T15:00:00Z') });

    await store.retry();
    expect(store.state()?.status).toBe('ready');
    expect(gateway.fetchBotFindings).toHaveBeenCalledTimes(2);
  });

  it('keeps showing cached findings when a refresh fails', async () => {
    let fail = false;
    const { store, workspace } = setup(async () => {
      if (fail) throw new Error('boom');
      return view();
    });
    open(workspace, 1);
    await vi.waitFor(() => expect(store.state()?.status).toBe('ready'));
    open(workspace, null);
    fail = true;
    open(workspace, 1);
    await vi.waitFor(() => expect(store.state()).toEqual({ prId: 1, status: 'ready', view: view(), failure: null }));
  });

  it('aborts a load when the drawer moves to another PR, and keeps the newer answer', async () => {
    const signals: AbortSignal[] = [];
    const { store, workspace } = setup(
      (_repo: string, number: number, options?: ActionRequestOptions) =>
        new Promise((resolve) => {
          signals.push(options!.signal!);
          if (number === 20) resolve(view('pr 2'));
        }),
    );
    open(workspace, 1);
    open(workspace, 2);
    expect(signals[0].aborted).toBe(true);
    await vi.waitFor(() => expect(store.state()).toMatchObject({ prId: 2, status: 'ready' }));
    expect(store.state()?.view?.findings[0].summary).toBe('pr 2');
  });

  it('reads again when the open PR gets a new review (a bot may have just reviewed)', async () => {
    const { gateway, store, workspace } = setup(async () => view());
    open(workspace, 1);
    await vi.waitFor(() => expect(store.state()?.status).toBe('ready'));

    workspace.prs.set([pr(1, [review]), pr(2)]);
    TestBed.tick();
    await vi.waitFor(() => expect(gateway.fetchBotFindings).toHaveBeenCalledTimes(2));

    workspace.prs.set([pr(1, [review]), pr(2, [review])]); // another PR's review changes nothing here
    TestBed.tick();
    expect(gateway.fetchBotFindings).toHaveBeenCalledTimes(2);
  });

  it('loads nothing for a PR the workspace does not hold', () => {
    const { gateway, store, workspace } = setup(async () => view());
    open(workspace, 99);
    expect(gateway.fetchBotFindings).not.toHaveBeenCalled();
    expect(store.state()).toBeNull();
  });
});
