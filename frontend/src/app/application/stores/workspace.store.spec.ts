import { TestBed } from '@angular/core/testing';
import { describe, expect, it, vi } from 'vitest';
import {
  LIVE_EVENT_GATEWAY,
  LiveEventGateway,
  PULL_REQUEST_GATEWAY,
  PullRequestGateway,
} from '../../domain/gateways/workspace.gateways';
import { ActionError } from '../../domain/models/action-error.models';
import { NotificationItem } from '../../domain/models/notification.models';
import { PullRequestItem, RepoInfo, SyncResult, SyncStatus, TimelineEventItem } from '../../domain/models/workspace.models';
import { ActionCancellationManager } from '../use-cases/action-cancellation.manager';
import { LocaleStore } from './locale.store';
import { NotificationStore } from './notification.store';
import { WorkspaceStore } from './workspace.store';
import { createInitialPrDataset, loadWorkspaceFixture } from '../../testing/workspace-fixtures';

function createFakeGateways(): { prGateway: PullRequestGateway; sseGateway: LiveEventGateway } {
  const prGateway: PullRequestGateway = {
    fetchWorkspace: async () => null,
    approvePullRequest: async () => undefined,
    mergePullRequest: async () => ({ sha: undefined }),
    batchMergePullRequests: async (ids) => ({ mergedIds: ids }),
    commentOnPullRequest: async () => undefined,
    snoozePullRequest: async () => undefined,
    claimPullRequest: async () => undefined,
    cancelServerOperation: async () => undefined,
  };
  const sseGateway: LiveEventGateway = {
    connect: (_onEvent, onStateChange) => {
      onStateChange('conectado');
      return () => undefined;
    },
  };
  return { prGateway, sseGateway };
}

describe('WorkspaceStore (Clean Architecture Reactive Signal Store)', () => {
  it('computes Seats, CODEOWNERS Inbox, Dependabot Radar, and Inspection Drawer view models', () => {
    const { prGateway, sseGateway } = createFakeGateways();
    TestBed.configureTestingModule({
      providers: [
        ActionCancellationManager,
        WorkspaceStore,
        { provide: PULL_REQUEST_GATEWAY, useValue: prGateway },
        { provide: LIVE_EVENT_GATEWAY, useValue: sseGateway },
      ],
    });

    const store = TestBed.inject(WorkspaceStore);
    loadWorkspaceFixture(store);
    expect(store.view()).toBe('seats');
    expect(store.seats().length).toBe(4);
    expect(store.navCounts().inbox).toBe(2);
    expect(store.navCounts().radar).toBe(7);

    // Filter seats
    store.setSeatFilter('turn');
    expect(store.seats().length).toBe(2);
    store.setSeatFilter('all');

    // Open CODEOWNERS PR #142 in drawer
    store.openPr(142);
    expect(store.selectedPrId()).toBe(142);
    const d142 = store.drawer()!;
    expect(d142.focused).toBe(true);
    expect(d142.banner).toContain('/src/app/');
    expect(d142.files[0].lines.length).toBeGreaterThan(10);

    // Open Dependabot PR #233 (7 blast files) in drawer
    store.openPr(233);
    const d233 = store.drawer()!;
    expect(d233.isDep).toBe(true);
    expect(d233.rvHead).toContain('Médio Risco (Score 46/100)');
    expect(d233.blasts.length).toBe(5);
    expect(d233.hasMore).toBe(true);
    store.showAllBlastFiles();
    expect(store.drawer()!.blasts.length).toBe(7);
  });

  it('lists my own PRs back in my hands in their own section and counts them in Minha Vez', () => {
    const { prGateway, sseGateway } = createFakeGateways();
    TestBed.configureTestingModule({
      providers: [
        ActionCancellationManager,
        WorkspaceStore,
        { provide: PULL_REQUEST_GATEWAY, useValue: prGateway },
        { provide: LIVE_EVENT_GATEWAY, useValue: sseGateway },
      ],
    });
    const store = TestBed.inject(WorkspaceStore);
    const locale = TestBed.inject(LocaleStore);
    loadWorkspaceFixture(store);
    const base = store.prs().find((p) => !p.dep && p.turn)!;
    store.prs.set([
      ...store.prs(),
      {
        ...base, id: 900, number: 900, turn: false, merge: 'conflict', muteBadge: undefined, muteTip: undefined,
        authorTurn: [{ key: 'inbox.authorTurn.changes_requested' }, { key: 'inbox.authorTurn.conflicts' }],
      },
    ]);

    expect(store.navCounts().inbox).toBe(3);
    const cards = store.authorTurnInboxCards();
    expect(cards.map((c) => c.id)).toEqual([900]);
    expect(cards[0].authorBadges).toEqual([locale.translate('inbox.authorTurn.changes_requested'), locale.translate('inbox.authorTurn.conflicts')]);
    expect(cards[0].mergeLabel).toBe(locale.translate('inbox.conflicts'));
    expect(store.activeInboxCards().some((c) => c.id === 900)).toBe(false);
    expect(store.mutedInboxCards().some((c) => c.id === 900)).toBe(false);
    expect(store.activeInboxCards()[0].mergeLabel).toBe(locale.translate('inbox.noConflicts'));
  });

  it('executes PR approval, squash merge, loadWorkspace from API, and supports cooperative cancellation', async () => {
    const { prGateway, sseGateway } = createFakeGateways();
    const fetchWorkspaceSpy = vi.spyOn(prGateway, 'fetchWorkspace');

    TestBed.configureTestingModule({
      providers: [
        ActionCancellationManager,
        WorkspaceStore,
        { provide: PULL_REQUEST_GATEWAY, useValue: prGateway },
        { provide: LIVE_EVENT_GATEWAY, useValue: sseGateway },
      ],
    });

    const store = TestBed.inject(WorkspaceStore);
    loadWorkspaceFixture(store);
    expect(fetchWorkspaceSpy).not.toHaveBeenCalled();
    store.startLiveSession();
    expect(fetchWorkspaceSpy).toHaveBeenCalled();

    store.openPr(142);

    // Approve PR #142
    await store.approvePr(142);
    expect(store.approvedMap()[142]).toBe(true);
    expect(store.navCounts().inbox).toBe(1);

    // Merge PR #142
    await store.mergePr(142);
    expect(store.mergedMap()[142]).toBe(true);

    // Start slow batch approve and cancel mid-flight via cancelAction('batch')
    const batchPromise = store.runBatchApprove();
    expect(store.batchAction().running).toBe(true);
    store.cancelAction('batch');
    await batchPromise;
    expect(store.batchAction().running).toBe(false);
    expect(store.batchAction().note).toContain('Lote cancelado');
  });

  it('supports docked inspection drawer resizing, clamping, keyboard stepping, and reset', () => {
    const { prGateway, sseGateway } = createFakeGateways();
    TestBed.configureTestingModule({
      providers: [
        ActionCancellationManager,
        WorkspaceStore,
        { provide: PULL_REQUEST_GATEWAY, useValue: prGateway },
        { provide: LIVE_EVENT_GATEWAY, useValue: sseGateway },
      ],
    });

    const store = TestBed.inject(WorkspaceStore);
    store.resetDrawerWidth();
    expect(store.drawerWidth()).toBe(560);
    expect(store.isResizingDrawer()).toBe(false);

    store.startDrawerResize();
    expect(store.isResizingDrawer()).toBe(true);

    store.setDrawerWidth(680, 900);
    expect(store.drawerWidth()).toBe(680);

    // Clamps below minimum (420px) and above maximum
    store.setDrawerWidth(300, 900);
    expect(store.drawerWidth()).toBe(420);
    store.setDrawerWidth(1200, 820);
    expect(store.drawerWidth()).toBe(820);

    store.endDrawerResize();
    expect(store.isResizingDrawer()).toBe(false);

    // Keyboard step & reset
    store.resetDrawerWidth();
    expect(store.drawerWidth()).toBe(560);
    store.stepDrawerWidth(24, 900);
    expect(store.drawerWidth()).toBe(584);
    store.stepDrawerWidth(-48, 900);
    expect(store.drawerWidth()).toBe(536);
  });
});

describe('WorkspaceStore live session lifecycle (ADR-0010)', () => {
  it('stays idle until signed in, then loads and streams once, and disconnects on sign-out', () => {
    const { prGateway } = createFakeGateways();
    const fetchSpy = vi.spyOn(prGateway, 'fetchWorkspace');
    const disconnect = vi.fn();
    const connect = vi.fn((_onEvent, onState: (s: 'conectado') => void) => {
      onState('conectado');
      return disconnect;
    });

    TestBed.configureTestingModule({
      providers: [
        ActionCancellationManager,
        WorkspaceStore,
        { provide: PULL_REQUEST_GATEWAY, useValue: prGateway },
        { provide: LIVE_EVENT_GATEWAY, useValue: { connect } },
      ],
    });
    const store = TestBed.inject(WorkspaceStore);
    expect(fetchSpy).not.toHaveBeenCalled();
    expect(connect).not.toHaveBeenCalled();

    store.startLiveSession();
    store.startLiveSession();
    expect(fetchSpy).toHaveBeenCalledTimes(1);
    expect(connect).toHaveBeenCalledTimes(1);

    store.stopLiveSession();
    expect(disconnect).toHaveBeenCalledTimes(1);
    store.stopLiveSession();
    expect(disconnect).toHaveBeenCalledTimes(1);

    store.startLiveSession();
    expect(connect).toHaveBeenCalledTimes(2);
  });
});

describe('WorkspaceStore live event hint', () => {
  it('passes each live event’s type and PR on, numbered, without listing live-only ones', () => {
    const { prGateway } = createFakeGateways();
    let emit: ((evt: Omit<TimelineEventItem, 'key' | 't'>) => void) | null = null;
    const connect = vi.fn((onEvent: (evt: Omit<TimelineEventItem, 'key' | 't'>) => void) => {
      emit = onEvent;
      return () => undefined;
    });
    TestBed.configureTestingModule({
      providers: [
        ActionCancellationManager,
        WorkspaceStore,
        { provide: PULL_REQUEST_GATEWAY, useValue: prGateway },
        { provide: LIVE_EVENT_GATEWAY, useValue: { connect } },
      ],
    });
    const store = TestBed.inject(WorkspaceStore);
    store.startLiveSession();
    const before = store.events().length;
    emit!({ kind: 'info', text: '', repo: 'acme/web', pr: 7, type: 'pull_request.brief_ready', liveOnly: true });
    expect(store.liveEvent()).toEqual({ type: 'pull_request.brief_ready', pr: 7, seq: 1 });
    emit!({ kind: 'info', text: '', repo: 'acme/web', pr: 7, type: 'pull_request.brief_ready', liveOnly: true });
    expect(store.liveEvent()?.seq).toBe(2);
    expect(store.events().length).toBe(before);
  });
});

describe('WorkspaceStore repository access (ADR-0010)', () => {
  it('flags seats the GitHub App no longer reaches and reloads when access changes live', async () => {
    const { prGateway } = createFakeGateways();
    let emit: ((evt: Omit<TimelineEventItem, 'key' | 't'>) => void) | null = null;
    const fetchWorkspace = vi.fn(async () => ({
      repos: [
        { name: 'acme/web', branch: 'main', access: 'removed' as const },
        { name: 'acme/api', branch: 'main', access: 'suspended' as const },
        { name: 'acme/ok', branch: 'main', access: 'active' as const },
      ],
      prs: [],
      events: [],
    }));

    TestBed.configureTestingModule({
      providers: [
        ActionCancellationManager,
        WorkspaceStore,
        { provide: PULL_REQUEST_GATEWAY, useValue: { ...prGateway, fetchWorkspace } },
        {
          provide: LIVE_EVENT_GATEWAY,
          useValue: {
            connect: (onEvent: (evt: Omit<TimelineEventItem, 'key' | 't'>) => void) => {
              emit = onEvent;
              return () => undefined;
            },
          },
        },
      ],
    });
    const store = TestBed.inject(WorkspaceStore);
    store.startLiveSession();
    await Promise.resolve();
    await Promise.resolve();

    const byName = Object.fromEntries(store.allSeats().map((s) => [s.name, s]));
    expect(byName['acme/web'].accessKey).toBe('seats.access.removed');
    expect(byName['acme/web'].cls).toContain('pf-seat-no-access');
    expect(byName['acme/api'].accessKey).toBe('seats.access.suspended');
    expect(byName['acme/ok'].accessKey).toBeNull();

    expect(fetchWorkspace).toHaveBeenCalledTimes(1);
    vi.useFakeTimers();
    try {
      emit!({ kind: 'fail', text: 'Lost access to acme/web', repo: 'acme/web', refreshWorkspace: true });
      vi.advanceTimersByTime(300);
      expect(fetchWorkspace).toHaveBeenCalledTimes(2);
      emit!({ kind: 'info', text: 'local note', repo: 'acme/ok' });
      vi.advanceTimersByTime(300);
      expect(fetchWorkspace).toHaveBeenCalledTimes(2);
    } finally {
      vi.useRealTimers();
    }
  });

  it('coalesces a burst of live changes into one workspace reload', () => {
    vi.useFakeTimers();
    try {
      const { prGateway } = createFakeGateways();
      const fetchWorkspace = vi.spyOn(prGateway, 'fetchWorkspace');
      let emit: ((evt: Omit<TimelineEventItem, 'key' | 't'>) => void) | null = null;
      TestBed.configureTestingModule({
        providers: [
          ActionCancellationManager,
          WorkspaceStore,
          { provide: PULL_REQUEST_GATEWAY, useValue: prGateway },
          {
            provide: LIVE_EVENT_GATEWAY,
            useValue: {
              connect: (onEvent: (evt: Omit<TimelineEventItem, 'key' | 't'>) => void) => {
                emit = onEvent;
                return () => undefined;
              },
            },
          },
        ],
      });
      const store = TestBed.inject(WorkspaceStore);
      store.startLiveSession();
      expect(fetchWorkspace).toHaveBeenCalledTimes(1);

      for (const pr of [1, 2, 3, 4, 5]) {
        emit!({ kind: 'info', text: `PR #${pr} opened`, repo: 'acme/web', pr, refreshWorkspace: true });
      }
      expect(fetchWorkspace).toHaveBeenCalledTimes(1);
      vi.advanceTimersByTime(300);
      expect(fetchWorkspace).toHaveBeenCalledTimes(2);

      store.stopLiveSession();
      emit!({ kind: 'info', text: 'late', repo: 'acme/web', refreshWorkspace: true });
      vi.advanceTimersByTime(300);
      expect(fetchWorkspace).toHaveBeenCalledTimes(2);
    } finally {
      vi.useRealTimers();
    }
  });
});

describe('WorkspaceStore live stream recovery', () => {
  it('reloads the workspace after the stream reconnects, since events sent meanwhile were missed', async () => {
    const { prGateway } = createFakeGateways();
    const fetchWorkspace = vi.spyOn(prGateway, 'fetchWorkspace');
    let setState: ((s: 'conectado' | 'reconectando' | 'desconectado') => void) | null = null;

    TestBed.configureTestingModule({
      providers: [
        ActionCancellationManager,
        WorkspaceStore,
        { provide: PULL_REQUEST_GATEWAY, useValue: prGateway },
        {
          provide: LIVE_EVENT_GATEWAY,
          useValue: {
            connect: (_onEvent: unknown, onState: typeof setState) => {
              setState = onState;
              return () => undefined;
            },
          },
        },
      ],
    });
    const store = TestBed.inject(WorkspaceStore);
    store.startLiveSession();
    expect(fetchWorkspace).toHaveBeenCalledTimes(1);

    setState!('conectado'); // first open: the initial load already covers it
    expect(fetchWorkspace).toHaveBeenCalledTimes(1);
    expect(store.connectionState()).toBe('conectado');

    setState!('reconectando');
    setState!('conectado');
    expect(fetchWorkspace).toHaveBeenCalledTimes(2);
  });

  it('keeps the newest workspace when an older reload answers last', async () => {
    const { prGateway, sseGateway } = createFakeGateways();
    const all = createInitialPrDataset();
    const older = { repos: [], prs: all, events: [] };
    const newer = { repos: [], prs: all.slice(0, 1), events: [] };
    const answers: ((value: typeof older) => void)[] = [];
    prGateway.fetchWorkspace = () => new Promise((resolve) => answers.push(resolve));

    TestBed.configureTestingModule({
      providers: [
        ActionCancellationManager,
        WorkspaceStore,
        { provide: PULL_REQUEST_GATEWAY, useValue: prGateway },
        { provide: LIVE_EVENT_GATEWAY, useValue: sseGateway },
      ],
    });
    const store = TestBed.inject(WorkspaceStore);

    // A sync's reload, then a live event's reload; the server answers the second one first.
    const first = store.loadWorkspace();
    const second = store.loadWorkspace();
    answers[1](newer);
    await second;
    answers[0](older);
    await first;

    expect(store.prs()).toEqual(newer.prs);
  });
});

describe('WorkspaceStore truthful PR state', () => {
  function setup(repos: readonly RepoInfo[], prs: readonly PullRequestItem[]): WorkspaceStore {
    const { prGateway, sseGateway } = createFakeGateways();
    TestBed.configureTestingModule({
      providers: [
        ActionCancellationManager,
        WorkspaceStore,
        { provide: PULL_REQUEST_GATEWAY, useValue: prGateway },
        { provide: LIVE_EVENT_GATEWAY, useValue: sseGateway },
      ],
    });
    const store = TestBed.inject(WorkspaceStore);
    store.repos.set(repos);
    store.prs.set(prs);
    return store;
  }

  const base = createInitialPrDataset().find((p) => !p.dep)!;
  const pr = (id: number, repo: string, overrides: Partial<PullRequestItem>): PullRequestItem => ({
    ...base,
    id,
    repo,
    turn: false,
    approvedBy: undefined,
    muteBadge: undefined,
    size: undefined,
    ...overrides,
  });

  it('shows a repository without CI or CODEOWNERS as such, not as running or pending review', () => {
    const store = setup(
      [{ name: 'acme/bare', branch: 'main', codeowners: 'absent' }],
      [pr(11, 'acme/bare', { ci: 'none', owners: 'none', merge: 'unknown' })],
    );

    const seat = store.allSeats()[0];
    expect(seat.ciLabel).toBe('Sem CI');
    expect(seat.ciDot).toBe('pf-dot');

    store.openPr(11);
    const drawer = store.drawer()!;
    expect(drawer.signals[0]).toEqual({ k: 'CI', v: 'Nenhum CI reportado para este commit', dot: 'pf-dot' });
    expect(drawer.signals[1]).toEqual({ k: 'CODEOWNERS', v: 'Repositório sem CODEOWNERS', dot: 'pf-dot' });
    // Neither missing CI nor missing CODEOWNERS blocks the merge, and we do not invent an approval rule.
    expect(drawer.blocked).toBe(false);
    expect(drawer.blockedText).toBe('');
    expect(drawer.mergeDis).toBe('false');
    // Unknown size is not shown as a signal.
    expect(drawer.signals.map((sig) => sig.k)).toEqual(['CI', 'CODEOWNERS']);
  });

  it('blocks a merge only for what GitHub reported and reviews cannot change: conflicts, out of date, draft', () => {
    const store = setup(
      [{ name: 'acme/owned', branch: 'main', codeowners: 'present' }],
      [
        pr(21, 'acme/owned', { ci: 'run', owners: 'others', merge: 'clean' }),
        pr(22, 'acme/owned', { ci: 'fail', owners: 'others', merge: 'unstable' }),
        pr(23, 'acme/owned', { ci: 'ok', owners: 'ok', approvedBy: '@ana', merge: 'conflict' }),
        pr(24, 'acme/owned', { ci: 'ok', owners: 'ok', approvedBy: '@ana', merge: 'behind' }),
        pr(25, 'acme/owned', { ci: 'ok', owners: 'ok', approvedBy: '@ana', merge: 'blocked' }),
        pr(26, 'acme/owned', { ci: 'ok', owners: 'ok', approvedBy: '@ana', merge: 'draft' }),
        pr(27, 'acme/owned', { ci: 'ok', owners: 'ok', approvedBy: '@ana', merge: 'clean' }),
      ],
    );

    const seat = store.allSeats()[0];
    expect(seat.ciLabel).toBe('1 CI Falhando'); // failing CI is reported first

    const blocked = (id: number) => {
      store.openPr(id);
      return store.drawer()!.blockedText;
    };
    // Checks still running are blockers (approving and merging wait for them); a failing check is
    // a signal GitHub lets through unless the branch requires it, so it is not a blocker we invent.
    expect(blocked(21)).toBe('Há checks em andamento: aguarde terminarem para aprovar ou mesclar.');
    expect(blocked(22)).toBe('');
    expect(blocked(23)).toBe('Mesclagem bloqueada: há conflitos com a branch base.');
    expect(blocked(24)).toBe('Mesclagem bloqueada: a branch está desatualizada em relação à base.');
    // GitHub's "blocked" can lag a review or a check it has not recounted yet: a warning, never a
    // disabled button. GitHub decides when the merge is sent and says which rule refused it.
    expect(blocked(25)).toBe('');
    store.openPr(25);
    expect(store.drawer()!.mergeDis).toBe('false');
    expect(store.drawer()!.mergeCls).toBe('');
    expect(store.drawer()!.mergeNote).toBe(
      'O GitHub indicou bloqueio pela proteção da branch (revisões ou checks obrigatórios). Ao mesclar, ele confirma e, se recusar, mostramos o motivo.',
    );
    expect(blocked(26)).toBe('Mesclagem bloqueada: o PR ainda é rascunho.');
    expect(blocked(27)).toBe('');
  });

  it('says when GitHub has not told the merge state yet, without blocking the merge', () => {
    const store = setup(
      [{ name: 'acme/owned', branch: 'main' }],
      [
        pr(31, 'acme/owned', { ci: 'ok', owners: 'ok', approvedBy: '@ana', merge: 'unknown' }),
        pr(32, 'acme/owned', { ci: 'ok', owners: 'ok', approvedBy: '@ana', merge: 'clean' }),
        pr(33, 'acme/owned', { ci: 'run', owners: 'ok', merge: 'unknown' }),
      ],
    );
    const view = (id: number) => {
      store.openPr(id);
      const d = store.drawer()!;
      return { note: d.mergeNote, merge: d.mergeDis };
    };
    // GitHub decides when the merge is sent and says why if it refuses.
    expect(view(31)).toEqual({
      note: 'O GitHub ainda não calculou se este PR pode ser mesclado. Ao mesclar, ele decide e, se recusar, mostramos o motivo.',
      merge: 'false',
    });
    expect(view(32)).toEqual({ note: '', merge: 'false' });
    // A known blocker says more than "unknown": only the blocker shows.
    expect(view(33)).toEqual({ note: '', merge: 'true' });
  });

  it('shows an unchecked CODEOWNERS as unknown, never as a pending review', () => {
    const store = setup([{ name: 'acme/unchecked', branch: 'main' }], [pr(41, 'acme/unchecked', { owners: 'unknown', ownersText: '' })]);
    store.openPr(41);
    const drawer = store.drawer()!;
    expect(drawer.signals[1]).toEqual({ k: 'CODEOWNERS', v: 'CODEOWNERS ainda não verificado', dot: 'pf-dot' });
    expect(drawer.blocked).toBe(false);
  });

  it('lists every open PR of a repository in its seat, in rank order, never just the first few', () => {
    const prs = [1, 2, 3, 4, 5, 6].map((n) => pr(60 + n, 'acme/web', { number: n, rank: 7 - n }));
    const store = setup([{ name: 'acme/web', branch: 'main' }], prs);

    const stream = store.allSeats()[0].stream;
    expect(stream.map((row) => row.number)).toEqual([6, 5, 4, 3, 2, 1]); // lowest rank value first
    expect(stream).toHaveLength(6);
  });

  it('hides the risk badge on PRs that have no risk verdict', () => {
    const store = setup([{ name: 'acme/web', branch: 'main' }], [pr(51, 'acme/web', { verdict: null })]);
    store.openPr(51);
    expect(store.drawer()!.hasVerdict).toBe(false);
    const row = store.allSeats()[0].stream[0];
    expect(row.showRisk).toBe(false);
  });

  it('previews every changed file as its own collapsible card, or says the preview is not available', () => {
    const files = [
      { path: 'src/a.ts', additions: 3, deletions: 1, hunk: [{ t: 'hdr' as const, s: '@@ -1 +1 @@' }, { t: 'add' as const, s: '+ new' }] },
      { path: 'src/b.ts', additions: 1, deletions: 0, hunk: [] },
    ];
    const store = setup([{ name: 'acme/web', branch: 'main' }], [pr(61, 'acme/web', { files }), pr(62, 'acme/web', { files: [] })]);

    store.openPr(61);
    let drawer = store.drawer()!;
    expect(drawer.hasFiles).toBe(true);
    expect(drawer.files.map((f) => [f.path, f.deltaAdd, f.deltaDel, f.expanded])).toEqual([
      ['src/a.ts', '+3', '-1', true],
      ['src/b.ts', '+1', '-0', false],
    ]);
    expect(drawer.files[0].lines.length).toBe(2);
    expect(drawer.files[1].hasDiff).toBe(false);

    store.toggleChangedFile(1);
    drawer = store.drawer()!;
    expect(drawer.files[1].expanded).toBe(true);

    store.openPr(62);
    drawer = store.drawer()!;
    expect(drawer.hasFiles).toBe(false);
    expect(drawer.files).toEqual([]);
  });

  it('groups Dependabot PRs without analysis apart and never batch-merges them', () => {
    const dep = createInitialPrDataset().find((p) => p.dep)!;
    const store = setup(
      [{ name: 'acme/web', branch: 'main' }],
      [{ ...dep, id: 71, repo: 'acme/web', ci: 'ok', verdict: null, depType: 'devDependencies' }],
    );
    const groups = store.radarGroups();
    expect(groups.map((g) => g.label)).toEqual(['⚪ Sem análise — risco ainda não avaliado (1)']);
    expect(store.safeBatchSummary().has).toBe(false);
  });

  it('groups failed analyses on their own, says why in the drawer, and offers a retry only when it may work', () => {
    const dep = createInitialPrDataset().find((p) => p.dep)!;
    const failed = (id: number, retryable: boolean, reason: string): PullRequestItem => ({
      ...dep,
      id,
      repo: 'acme/web',
      ci: 'ok',
      verdict: null,
      score: undefined,
      pkg: 'axios',
      analysisFailed: true,
      analysisRetryable: retryable,
      rvDetail: { key: reason },
    });
    const store = setup(
      [{ name: 'acme/web', branch: 'main' }],
      [failed(81, true, 'impact.rvDetail.failed.forbidden'), failed(82, false, 'impact.rvDetail.failed.not_analysable'), { ...dep, id: 83, repo: 'acme/web', verdict: null, pkg: 'vitest' }],
    );
    const t = TestBed.inject(LocaleStore).translate.bind(TestBed.inject(LocaleStore));

    expect(store.radarGroups().map((g) => g.label)).toEqual([
      `${t('radar.group.failed')} (2)`,
      `${t('radar.group.none')} (1)`,
    ]);
    expect(store.safeBatchSummary().has).toBe(false);

    store.openPr(81);
    const retry = store.drawer()!;
    expect(retry.rvHead).toBe(t('risk.tier.failed'));
    expect(retry.rvDetail).toBe(t('impact.rvDetail.failed.forbidden'));
    expect(retry.showAnalyze).toBe(true);
    expect(retry.analyzeLabel).toBe(t('drawer.analyzeRetry'));

    store.openPr(82);
    expect(store.drawer()!.showAnalyze).toBe(false); // the lockfile will not become readable

    store.openPr(83);
    expect(store.drawer()!.analyzeLabel).toBe(t('drawer.analyze'));
  });

  it('labels cards without CI as "Sem CI" in the inbox and the radar', () => {
    const dep = createInitialPrDataset().find((p) => p.dep)!;
    const store = setup(
      [{ name: 'acme/bare', branch: 'main', codeowners: 'absent' }],
      [
        pr(31, 'acme/bare', { ci: 'none', owners: 'none', muteBadge: '🚧 gate' }),
        { ...dep, id: 32, repo: 'acme/bare', ci: 'none' },
      ],
    );
    expect(store.mutedInboxCards().find((c) => c.id === 31)!.ciLabel).toBe('Sem CI');
    const radar = store.radarGroups().flatMap((g) => g.items);
    expect(radar.find((c) => c.id === 32)!.ciShort).toBe('Sem CI');
    // A dependency bump nothing has verified is not a safe batch candidate.
    expect(store.safeBatchSummary().safeApproved.concat(store.safeBatchSummary().safePending)).toEqual([]);
  });
});

describe('WorkspaceStore changed-files preview', () => {
  const file = (path: string, owned: boolean) => ({ path, additions: 1, deletions: 0, hunk: [], owned });

  function setup(fetchChangedFiles: PullRequestGateway['fetchChangedFiles']) {
    const { prGateway, sseGateway } = createFakeGateways();
    TestBed.configureTestingModule({
      providers: [
        ActionCancellationManager,
        WorkspaceStore,
        { provide: PULL_REQUEST_GATEWAY, useValue: { ...prGateway, fetchChangedFiles } },
        { provide: LIVE_EVENT_GATEWAY, useValue: sseGateway },
      ],
    });
    const store = TestBed.inject(WorkspaceStore);
    loadWorkspaceFixture(store);
    return store;
  }

  it('loads the files when a PR opens, opening the first file the user owns', async () => {
    const fetch = vi.fn(async () => [file('README.md', false), file('src/app/seat.ts', true), file('src/app/x.ts', true)]);
    const store = setup(fetch);

    store.openPr(142);
    expect(store.drawer()!.filesState).toBe('loading');
    await vi.waitFor(() => expect(store.drawer()!.filesState).toBe('ready'));

    expect(fetch).toHaveBeenCalledWith('arvore/hive-web', 142, expect.objectContaining({ signal: expect.any(AbortSignal) }));
    const files = store.drawer()!.files;
    expect(files.map((f) => [f.path, f.owned, f.expanded])).toEqual([
      ['README.md', false, false],
      ['src/app/seat.ts', true, true],
      ['src/app/x.ts', true, false],
    ]);
  });

  it('cancels the previous load when another PR opens or the drawer closes', async () => {
    const signals: AbortSignal[] = [];
    const store = setup(
      vi.fn((_repo: string, _n: number, options?: { signal?: AbortSignal }) => {
        signals.push(options!.signal!);
        return new Promise<never>(() => undefined);
      }),
    );
    store.openPr(142);
    store.openPr(139);
    expect(signals[0].aborted).toBe(true);
    store.closeDrawer();
    expect(signals[1].aborted).toBe(true);
  });

  it('reports a failed load instead of an empty list', async () => {
    const store = setup(vi.fn(async () => Promise.reject(new Error('502'))));
    store.openPr(142);
    await vi.waitFor(() => expect(store.drawer()!.filesState).toBe('error'));
    expect(store.drawer()!.files).toEqual([]);
  });

  it('says why the files could not be loaded (ADR-0013)', async () => {
    const store = setup(vi.fn(async () => Promise.reject(new ActionError('rate_limited', '', '2026-11-16T14:05:00Z'))));
    store.openPr(142);
    await vi.waitFor(() => expect(store.drawer()!.filesState).toBe('error'));
    // The rate-limit sentence, up to the time it names (the clock format is the store's).
    const before = TestBed.inject(LocaleStore).translate('actions.error.rate_limited', { time: '@' }).split('@')[0];
    expect(store.drawer()!.filesError.startsWith(before)).toBe(true);
  });

  it('does not load files for Dependabot PRs, whose drawer shows the impact analysis', () => {
    const fetch = vi.fn(async () => []);
    const store = setup(fetch);
    const dep = store.prs().find((p) => p.dep)!;
    store.openPr(dep.id);
    expect(fetch).not.toHaveBeenCalled();
  });
});

describe('WorkspaceStore timeline views', () => {
  const now = Date.now();
  const ev = (id: string, minutesAgo: number, repo: string, actor: string, type = 'pr.opened'): TimelineEventItem => ({
    key: minutesAgo,
    id,
    t: now - minutesAgo * 60_000,
    kind: 'info',
    type,
    actor,
    text: id,
    repo,
  });

  function setup(events: readonly TimelineEventItem[], onEvent?: (emit: (e: Omit<TimelineEventItem, 'key' | 't'>) => void) => void) {
    const { prGateway } = createFakeGateways();
    TestBed.configureTestingModule({
      providers: [
        ActionCancellationManager,
        WorkspaceStore,
        { provide: PULL_REQUEST_GATEWAY, useValue: { ...prGateway, fetchWorkspace: async () => ({ repos: [], prs: [], events }) } },
        {
          provide: LIVE_EVENT_GATEWAY,
          useValue: {
            connect: (emit: (e: Omit<TimelineEventItem, 'key' | 't'>) => void) => {
              onEvent?.(emit);
              return () => undefined;
            },
          },
        },
      ],
    });
    const store = TestBed.inject(WorkspaceStore);
    store.repos.set([
      { name: 'acme/web', branch: 'main' },
      { name: 'acme/api', branch: 'main' },
    ]);
    store.events.set(events);
    return store;
  }

  const flat = (store: WorkspaceStore) => store.timelineGroups().flatMap((g) => g.items.map((i) => i.text));

  it('phrases server activity in the current language', () => {
    const store = setup([{ ...ev('x', 1, 'acme/web', 'bia'), text: { key: 'timeline.event.pr.opened', params: { pr: 7, title: 'feat: x' } } }]);
    expect(flat(store)).toEqual(['Abriu #7: feat: x']);
  });

  it('lists the newest activity first, grouped from now to older', () => {
    const store = setup([
      ev('two-days', 60 * 50, 'acme/web', 'bia'),
      ev('now', 1, 'acme/web', 'bia'),
      ev('half-hour', 30, 'acme/api', 'bia'),
    ]);
    expect(flat(store)).toEqual(['now', 'half-hour', 'two-days']);
    const labels = store.timelineGroups().map((g) => g.label);
    expect(labels[0]).toBe('Agora');
    expect(labels[1]).toBe('Última hora');
    expect(labels[labels.length - 1]).toBe('Mais antigas');
  });

  it('filters to my activity or to one repository of my Seats', () => {
    const store = setup([
      ev('mine-web', 1, 'acme/web', 'octocat'),
      ev('theirs-web', 2, 'acme/web', 'bia'),
      ev('theirs-api', 3, 'acme/api', 'bia'),
    ]);
    store.startLiveSession('Octocat');

    store.setTimelineScope('mine');
    expect(flat(store)).toEqual(['mine-web']);

    store.setTimelineScope('all');
    store.setTimelineRepo('acme/web');
    expect(flat(store)).toEqual(['mine-web', 'theirs-web']);
    expect(store.timelineRepoOptions()).toEqual(['acme/api', 'acme/web']);

    store.setTimelineRepo('acme/missing');
    expect(store.timelineGroups()).toEqual([]);
    store.setTimelineRepo(null);
    expect(flat(store).length).toBe(3);
  });

  it('gives every item its activity icon', () => {
    const store = setup([ev('merged', 1, 'acme/web', 'bia', 'pr.merged'), ev('opened', 2, 'acme/web', 'bia', 'pr.opened')]);
    const items = store.timelineGroups()[0].items;
    expect(items.map((i) => [i.icon, i.tone])).toEqual([
      ['merge', 'merged'],
      ['pr-open', 'open'],
    ]);
  });

  it('keeps live activity highlighted after the workspace reloads, and attributes my own actions to me', async () => {
    let emit: ((e: Omit<TimelineEventItem, 'key' | 't'>) => void) | null = null;
    const store = setup([], (e) => (emit = e));
    store.startLiveSession('octocat');
    emit!({ id: 'live-1', type: 'pr.opened', kind: 'info', text: 'live', repo: 'acme/web', actor: 'bia', fresh: true });
    expect(store.timelineGroups()[0].items[0].cls).toBe('is-new');

    store.events.set([{ ...ev('live-1', 0, 'acme/web', 'bia'), fresh: false }]); // what a reload brings back
    expect(store.timelineGroups()[0].items[0].cls).toBe('is-new');

    const pr = { ...createInitialPrDataset()[0], id: 501, repo: 'acme/web' };
    store.prs.set([pr]);
    await store.approvePr(501);
    const mine = store.events().find((e) => e.type === 'pr.approved')!;
    expect(mine.actor).toBe('octocat');
  });
});


describe('WorkspaceStore acting on GitHub as the user', () => {
  const base = createInitialPrDataset().find((p) => !p.dep)!;
  const prOf = (id: number, author: string): PullRequestItem => ({ ...base, id, repo: 'acme/web', author, approvedBy: undefined });

  function setup(overrides: Partial<PullRequestGateway>) {
    const { prGateway, sseGateway } = createFakeGateways();
    const gateway = { ...prGateway, approvePullRequest: vi.fn(prGateway.approvePullRequest), mergePullRequest: vi.fn(prGateway.mergePullRequest), ...overrides };
    TestBed.configureTestingModule({
      providers: [
        ActionCancellationManager,
        WorkspaceStore,
        { provide: PULL_REQUEST_GATEWAY, useValue: gateway },
        { provide: LIVE_EVENT_GATEWAY, useValue: sseGateway },
      ],
    });
    const store = TestBed.inject(WorkspaceStore);
    store.startLiveSession('octocat');
    store.repos.set([{ name: 'acme/web', branch: 'main', access: 'active' }]);
    store.prs.set([prOf(1, '@bia'), prOf(2, '@OctoCat')]);
    return { store, gateway, translate: (key: string, params?: Record<string, string | number>) => TestBed.inject(LocaleStore).translate(key, params) };
  }

  it('holds the merge for 10s after an approval, counting down and saying the wait is GitHub\'s', async () => {
    vi.useFakeTimers();
    try {
      const { store, translate } = setup({});
      store.openPr(1);
      expect(store.drawer()!.mergeDis).toBe('false');

      await store.approvePr(1);
      expect(store.drawer()!.mergeDis).toBe('true');
      expect(store.drawer()!.mergeNote).toBe(translate('drawer.mergeCooldown', { seconds: 10 }));
      expect(store.drawer()!.mergeTip).toBe(translate('drawer.mergeCooldown', { seconds: 10 }));

      await vi.advanceTimersByTimeAsync(4000);
      expect(store.drawer()!.mergeNote).toBe(translate('drawer.mergeCooldown', { seconds: 6 }));

      await vi.advanceTimersByTimeAsync(6000);
      expect(store.drawer()!.mergeDis).toBe('false');
      expect(store.drawer()!.mergeNote).toBe('');
    } finally {
      vi.useRealTimers();
    }
  });

  it('holds the quick Squash and the batch merge too while GitHub counts the approval', async () => {
    vi.useFakeTimers();
    try {
      const { store, translate } = setup({});
      store.prs.set([{ ...prOf(1, '@dependabot[bot]'), dep: true, verdict: 'baixo', ci: 'ok' }]);

      await store.approvePr(1);
      const row = () => store.allSeats()[0].stream.find((r) => r.id === 1)!;
      expect(row().quickDis).toBe('true');
      expect(row().quickLabel).toBe('Squash (10s)');
      expect(store.safeBatchSummary().mergeDis).toBe('true');
      expect(store.safeBatchSummary().mergeTip).toBe(translate('drawer.mergeCooldown', { seconds: 10 }));

      await vi.advanceTimersByTimeAsync(10_000);
      expect(row().quickDis).toBe('false');
      expect(row().quickLabel).toBe('Squash');
      expect(store.safeBatchSummary().mergeDis).toBe('false');
      expect(store.safeBatchSummary().mergeTip).toBe('');
    } finally {
      vi.useRealTimers();
    }
  });

  it('never approves the user\'s own PR: nothing is sent, and the drawer does not offer it', async () => {
    const { store, gateway, translate } = setup({});

    store.openPr(2);
    expect(store.drawer()!.showApprove).toBe(false);
    expect(store.drawer()!.ownNote).toBe(translate('drawer.ownPr'));

    await store.approvePr(2);
    expect(gateway.approvePullRequest).not.toHaveBeenCalled();
    expect(store.approvedMap()[2]).toBeUndefined();
    expect(store.drawer()!.act.note).toBe(translate('actions.error.own_pull_request'));

    store.openPr(1);
    expect(store.drawer()!.showApprove).toBe(true);
    expect(store.drawer()!.ownNote).toBe('');
  });

  it('lets the user merge their own PR', async () => {
    const { store, gateway } = setup({});
    await store.mergePr(2);
    expect(gateway.mergePullRequest).toHaveBeenCalledTimes(1);
    expect(store.mergedMap()[2]).toBe(true);
  });

  it('tells the user when GitHub could not confirm an action, and records nothing', async () => {
    const { store, translate } = setup({
      approvePullRequest: vi.fn(async () => {
        throw new ActionError('outcome_unknown', 'could not confirm');
      }),
    });

    await store.approvePr(1);
    expect(store.approvedMap()[1]).toBeUndefined();
    expect(store.events().some((e) => e.type === 'pr.approved')).toBe(false);
    store.openPr(1);
    const note = store.drawer()!.act;
    expect(note.note).toBe(translate('actions.error.outcome_unknown'));
    expect(note.noteCls).toBe('pf-note pf-note-err');
  });

  it('shows GitHub\'s own explanation when it refuses a merge, and does not mark it merged', async () => {
    const { store, translate } = setup({
      mergePullRequest: vi.fn(async () => {
        throw new ActionError('conflict', 'Pull Request is not mergeable');
      }),
    });

    await store.mergePr(1);
    expect(store.mergedMap()[1]).toBeUndefined();
    store.openPr(1);
    expect(store.drawer()!.act.note).toBe(translate('actions.error.conflict', { detail: 'Pull Request is not mergeable' }));
  });

  it('keeps a refused merge on screen with the buttons back, so the user can read it and retry (ADR-0013)', async () => {
    vi.useFakeTimers();
    try {
      const { store, translate } = setup({
        mergePullRequest: vi.fn(async () => {
          throw new ActionError('conflict', 'Required status check "ci" is failing.');
        }),
      });
      store.openPr(1);
      await store.mergePr(1);
      vi.advanceTimersByTime(60_000);

      const drawer = store.drawer()!;
      expect(drawer.act.note).toBe(translate('actions.error.conflict', { detail: 'Required status check "ci" is failing.' }));
      expect(drawer.act.dismissible).toBe(true);
      expect(drawer.showIdle).toBe(true);
      expect(drawer.showSecondary).toBe(true);

      drawer.act.dismiss();
      expect(store.drawer()!.act.hasNote).toBe(false);
    } finally {
      vi.useRealTimers();
    }
  });

  it('looks at GitHub again when it says the PR is gone', async () => {
    vi.useFakeTimers();
    try {
      const fetchWorkspace = vi.fn(async () => null);
      const { store } = setup({
        fetchWorkspace,
        mergePullRequest: vi.fn(async () => {
          throw new ActionError('not_found', 'Not Found');
        }),
      });
      await vi.advanceTimersByTimeAsync(5_000);
      fetchWorkspace.mockClear();
      await store.mergePr(1);
      await vi.advanceTimersByTimeAsync(5_000);
      expect(fetchWorkspace).toHaveBeenCalled();
    } finally {
      vi.useRealTimers();
    }
  });

  it('says how far a batch got and which PR GitHub refused, so the rest can be retried', async () => {
    const dep = (id: number, number: number): PullRequestItem => ({ ...prOf(id, '@dependabot[bot]'), number, dep: true, verdict: 'baixo', ci: 'ok', pkg: 'vitest' });
    const mergePullRequest = vi.fn(async (prId: number) => {
      if (prId === 12) {
        throw new ActionError('conflict', 'Base branch was modified.');
      }
      return {};
    });
    const { store, translate } = setup({ mergePullRequest });
    store.prs.set([dep(11, 101), dep(12, 102), dep(13, 103)]);
    store.approvedMap.set({ 11: true, 12: true, 13: true });

    await store.runBatchMerge();

    expect(mergePullRequest).toHaveBeenCalledTimes(2);
    expect(store.mergedMap()[11]).toBe(true);
    expect(store.mergedMap()[12]).toBeUndefined();
    const reason = translate('actions.error.conflict', { detail: 'Base branch was modified.' });
    expect(store.batchAction().note).toBe(translate('actions.batch.mergeFailed', { done: 1, total: 3, pr: 102, reason }));
    expect(store.batchAction().dismissible).toBe(true);
  });

  it('a confirmed batch acts only on the PRs the user saw, even if the batch changed meanwhile', async () => {
    const dep = (id: number, number: number): PullRequestItem => ({ ...prOf(id, '@dependabot[bot]'), number, dep: true, verdict: 'baixo', ci: 'ok', pkg: 'vitest' });
    const approvePullRequest = vi.fn(async (_prId: number) => undefined);
    const mergePullRequest = vi.fn(async (_prId: number) => ({}));
    const { store } = setup({ approvePullRequest, mergePullRequest });
    store.prs.set([dep(11, 101), dep(12, 102), dep(13, 103)]);

    await store.runBatchApprove([11, 99]); // 99 left the batch after the dialog opened
    expect(approvePullRequest.mock.calls.map((c) => c[0])).toEqual([11]);

    store.approvedMap.set({ 11: true, 12: true, 13: true });
    await store.runBatchMerge([12, 13]);
    expect(mergePullRequest.mock.calls.map((c) => c[0])).toEqual([12, 13]);
  });

  it('says "merged" without a made-up commit when GitHub returned none', async () => {
    const { store, translate } = setup({});
    store.openPr(1);
    await store.mergePr(1);
    // The drawer closes with the merge; what is left to say is the plain notice, with no commit made up.
    expect(store.notice()).toBe(translate('notice.pr.mergedByYou', { pr: store.prs().find((p) => p.id === 1)!.number }));
  });

  it('does not wait on artificial delays: an action finishes as soon as the server answers', async () => {
    vi.useFakeTimers();
    try {
      const { store } = setup({});
      const done = store.approvePr(1);
      await vi.advanceTimersByTimeAsync(0);
      await done;
      expect(store.approvedMap()[1]).toBe(true);
    } finally {
      vi.useRealTimers();
    }
  });

  it('analyses a Dependabot PR on demand and reloads the workspace to show the result', async () => {
    const analyzePullRequest = vi.fn(async () => undefined);
    const fetchWorkspace = vi.fn(async () => null);
    const { store, translate } = setup({ analyzePullRequest, fetchWorkspace });
    store.prs.set([{ ...prOf(9, '@dependabot[bot]'), dep: true, verdict: null, pkg: 'vitest' }]);
    store.openPr(9);
    expect(store.drawer()!.showAnalyze).toBe(true);

    await store.analyzePr(9);
    expect(analyzePullRequest).toHaveBeenCalledWith(9, expect.anything());
    expect(fetchWorkspace).toHaveBeenCalled();
    expect(store.drawer()!.act.note).toBe(translate('actions.analyzed'));
  });

  it('offers the analysis only for Dependabot PRs that have none', () => {
    const { store } = setup({});
    store.prs.set([
      { ...prOf(9, '@dependabot[bot]'), dep: true, verdict: 'baixo', pkg: 'vitest' },
      { ...prOf(10, '@dependabot[bot]'), dep: true, verdict: null, pkg: 'vitest' },
      prOf(11, '@bia'),
      // "bump tinypool and vitest": no single package, so there is nothing the analysis could read.
      { ...prOf(12, '@dependabot[bot]'), dep: true, verdict: null, pkg: undefined },
    ]);
    const flags = [9, 10, 11, 12].map((id) => {
      store.openPr(id);
      return store.drawer()!.showAnalyze;
    });
    expect(flags).toEqual([false, true, false, false]);
  });

  it('tells the user when the analysis is unavailable or fails', async () => {
    const { store, translate } = setup({
      analyzePullRequest: vi.fn(async () => {
        throw new ActionError('unavailable');
      }),
    });
    store.prs.set([{ ...prOf(9, '@dependabot[bot]'), dep: true, verdict: null, pkg: 'vitest' }]);
    store.openPr(9);
    await store.analyzePr(9);
    expect(store.drawer()!.act.note).toBe(translate('actions.error.unavailable'));
  });

  it('explains why a PR cannot be analysed instead of calling the request invalid', async () => {
    const { store, translate } = setup({
      analyzePullRequest: vi.fn(async () => {
        throw new ActionError('not_analysable');
      }),
    });
    store.prs.set([{ ...prOf(9, '@dependabot[bot]'), dep: true, verdict: null, pkg: 'vitest' }]);
    store.openPr(9);
    await store.analyzePr(9);
    expect(store.drawer()!.act.note).toBe(translate('actions.error.not_analysable'));
    expect(translate('actions.error.not_analysable')).not.toBe(translate('actions.error.invalid_input'));
  });

  it('acts on the PR that was shown even when another repository has a PR with the same number', async () => {
    const fetchChangedFiles = vi.fn(async () => []);
    const { store, gateway } = setup({ fetchChangedFiles });
    store.prs.set([
      { ...prOf(70, '@bia'), number: 7, repo: 'acme/web' },
      { ...prOf(71, '@bia'), number: 7, repo: 'acme/api' },
    ]);

    await store.approvePr(71);
    expect(gateway.approvePullRequest).toHaveBeenCalledWith(71, expect.anything(), undefined);
    expect(store.approvedMap()[71]).toBe(true);
    expect(store.approvedMap()[70]).toBeUndefined();

    // GitHub's files are read by number, in the PR's own repository.
    await store.loadChangedFiles(71);
    expect(fetchChangedFiles).toHaveBeenCalledWith('acme/api', 7, expect.anything());
  });

  it('shows the GitHub number, not the id, to the user', async () => {
    const { store } = setup({});
    store.prs.set([{ ...prOf(71, '@bia'), number: 7, repo: 'acme/api' }]);

    store.openPr(71);
    expect(store.drawer()!.number).toBe(7);
    expect(store.drawer()!.id).toBe(71);

    await store.approvePr(71);
    const local = store.events().find((e) => e.type === 'pr.approved')!;
    expect(local.pr).toBe(71);
    expect(local.text).toMatchObject({ params: { pr: 7 } });
  });

  it('shows who reviewed the open PR, saying which reviews are of an older commit', () => {
    const { store, translate } = setup({});
    store.prs.set([
      {
        ...prOf(1, '@bia'),
        reviews: [
          { reviewer: 'bob', state: 'approved', current: true },
          { reviewer: 'carol', state: 'changes_requested', current: false },
          { reviewer: 'dave', state: 'commented', current: true },
          { reviewer: 'erin', state: 'dismissed', current: true },
        ],
      },
      prOf(2, '@bia'),
    ]);

    store.openPr(1);
    const d = store.drawer()!;
    expect(d.hasReviews).toBe(true);
    expect(d.reviews.map((r) => [r.reviewer, r.label, r.stale])).toEqual([
      ['@bob', translate('drawer.review.approved'), ''],
      ['@carol', translate('drawer.review.changes_requested'), translate('drawer.review.stale')],
      ['@dave', translate('drawer.review.commented'), ''],
      ['@erin', translate('drawer.review.dismissed'), ''],
    ]);
    expect(d.reviews[0].badgeCls).toBe('pf-badge-baixo');
    expect(d.reviews[1].badgeCls).toBe('pf-badge-alto');

    store.openPr(2);
    expect(store.drawer()!.hasReviews).toBe(false);
  });
});

describe('WorkspaceStore keeps the drawer true to its PR', () => {
  const base = createInitialPrDataset().find((p) => !p.dep)!;
  const prOf = (id: number, number: number, overrides: Partial<PullRequestItem> = {}): PullRequestItem => ({
    ...base, id, number, repo: 'acme/web', author: '@bia', approvedBy: undefined, ...overrides,
  });

  function setup(fetchWorkspace: PullRequestGateway['fetchWorkspace'] = async () => null) {
    const { prGateway } = createFakeGateways();
    let emit!: (e: Omit<TimelineEventItem, 'key' | 't'>) => void;
    const sse: LiveEventGateway = {
      connect: (onEvent, onState) => {
        emit = onEvent;
        onState('conectado');
        return () => undefined;
      },
    };
    const gateway = {
      ...prGateway,
      fetchWorkspace,
      snoozePullRequest: vi.fn(prGateway.snoozePullRequest),
      approvePullRequest: vi.fn(prGateway.approvePullRequest),
      mergePullRequest: vi.fn(prGateway.mergePullRequest),
    };
    TestBed.resetTestingModule();
    TestBed.configureTestingModule({
      providers: [
        ActionCancellationManager,
        WorkspaceStore,
        { provide: PULL_REQUEST_GATEWAY, useValue: gateway },
        { provide: LIVE_EVENT_GATEWAY, useValue: sse },
      ],
    });
    const store = TestBed.inject(WorkspaceStore);
    store.startLiveSession('octocat');
    store.repos.set([{ name: 'acme/web', branch: 'main', access: 'active' }]);
    store.prs.set([prOf(1, 11), prOf(2, 12)]);
    const t = (key: string, params?: Record<string, string | number>) => TestBed.inject(LocaleStore).translate(key, params);
    return { store, emit: (e: Partial<TimelineEventItem>) => emit({ kind: 'info', text: '', repo: 'acme/web', ...e } as never), gateway, t };
  }

  it('links "Abrir no GitHub" to the PR number, not the database id', () => {
    const { store } = setup();
    store.openPr(1);
    expect(store.drawer()!.ghUrl).toBe('https://github.com/acme/web/pull/11');
  });

  it('closes the drawer, and says why, when its PR is no longer open after a reload', async () => {
    const dataset = { repos: [{ name: 'acme/web', branch: 'main', access: 'active' as const }], prs: [prOf(2, 12)], events: [] };
    const { store, t } = setup(async () => dataset);
    store.openPr(1);
    expect(store.drawer()).not.toBeNull();

    await store.loadWorkspace(); // PR 1 was merged or closed meanwhile: it is not in the open list

    expect(store.selectedPrId()).toBeNull(); // the layout must stop reserving room for it too
    expect(store.drawer()).toBeNull();
    expect(store.notice()).toBe(t('notice.pr.gone', { pr: 11 }));
  });

  it('keeps the drawer open, updated, when its PR is still open after a reload', async () => {
    const updated = prOf(1, 11, { title: 'a new title after a push' });
    const { store } = setup(async () => ({ repos: [{ name: 'acme/web', branch: 'main', access: 'active' as const }], prs: [updated], events: [] }));
    store.openPr(1);

    await store.loadWorkspace();

    expect(store.selectedPrId()).toBe(1);
    expect(store.drawer()!.title).toBe('a new title after a push');
    expect(store.notice()).toBeNull();
  });

  it('closes the drawer the moment GitHub says its PR was merged or closed, without waiting for the reload', () => {
    const merged = setup();
    merged.store.openPr(1);
    merged.emit({ type: 'pr.merged', pr: 1 });
    expect(merged.store.selectedPrId()).toBeNull();
    expect(merged.store.notice()).toBe(merged.t('notice.pr.merged', { pr: 11 }));

    const closed = setup();
    closed.store.openPr(1);
    closed.emit({ type: 'pr.closed', pr: 1 });
    expect(closed.store.drawer()).toBeNull();
    expect(closed.store.notice()).toBe(closed.t('notice.pr.closed', { pr: 11 }));

    // Activity about another PR leaves the open drawer alone.
    const other = setup();
    other.store.openPr(1);
    other.emit({ type: 'pr.merged', pr: 2 });
    expect(other.store.selectedPrId()).toBe(1);
    expect(other.store.notice()).toBeNull();
  });

  it('closes the drawer after the user merges its PR, so nothing is left to approve or merge', async () => {
    const { store, t } = setup();
    store.openPr(1);
    await store.mergePr(1);

    expect(store.selectedPrId()).toBeNull();
    expect(store.notice()).toBe(t('notice.pr.mergedByYou', { pr: 11 }));
  });

  it('lets the user dismiss the notice', () => {
    const { store, emit } = setup();
    store.openPr(1);
    emit({ type: 'pr.merged', pr: 1 });
    expect(store.notice()).not.toBeNull();
    store.dismissNotice();
    expect(store.notice()).toBeNull();
  });

  it('does not offer "silence until CI passes" once CI has passed, and says why', async () => {
    const { store, gateway, t } = setup();
    store.prs.set([prOf(1, 11, { ci: 'ok' }), prOf(2, 12, { ci: 'run' }), prOf(3, 13, { ci: 'fail' }), prOf(4, 14, { ci: 'none' })]);

    const view = (id: number) => {
      store.openPr(id);
      const d = store.drawer()!;
      return [d.silenceCiDis, d.silenceCiTip];
    };
    expect(view(1)).toEqual(['true', t('drawer.silenceCi.passed')]);
    expect(view(4)).toEqual(['true', t('drawer.silenceCi.none')]); // nothing will ever report: it would never wake
    expect(view(2)).toEqual(['false', '']);
    expect(view(3)).toEqual(['false', '']);

    // A disabled button can still be reached by keyboard: the store refuses too.
    await store.silencePr(1, 'ci');
    expect(gateway.snoozePullRequest).not.toHaveBeenCalled();
    await store.silencePr(2, 'ci');
    expect(gateway.snoozePullRequest).toHaveBeenCalledTimes(1);
  });

  it('shows a PR\'s checks like GitHub\'s panel: a verdict, the counts, and the failing ones first', () => {
    const { store, t: translate } = setup();
    const check = (name: string, state: 'failure' | 'pending' | 'success' | 'skipped', detail = '', url?: string) => ({ name, state, detail, url });
    store.prs.set([
      {
        ...prOf(1, 11),
        checks: [
          check('api-iam', 'failure', 'Checks falharam', 'https://ci.example.com/iam'),
          check('api-learning', 'failure'),
          check('backoffice', 'success', 'Sem mudanças'),
          check('tenant', 'success'),
          check('web', 'success'),
          check('slow', 'pending'),
          check('docs', 'skipped'),
        ],
      },
      { ...prOf(2, 12), checks: [check('build', 'success'), check('test', 'success')] },
      { ...prOf(3, 13), checks: [check('build', 'success'), check('test', 'pending')] },
      prOf(4, 14),
    ]);

    const view = (id: number) => {
      store.openPr(id);
      return store.drawer()!.checks;
    };

    const mixed = view(1);
    expect(mixed.has).toBe(true);
    expect(mixed.tone).toBe('fail');
    expect(mixed.title).toBe(translate('drawer.checks.title.fail'));
    expect(mixed.subtitle).toBe(
      [translate('drawer.checks.count.failing', { count: 2 }), translate('drawer.checks.count.running', { count: 1 }),
       translate('drawer.checks.count.successful', { count: 3 }), translate('drawer.checks.count.skipped', { count: 1 })].join(', '),
    );
    expect(mixed.groups.map((g) => [g.key, g.items.length, g.open])).toEqual([
      ['failure', 2, true], ['pending', 1, true], ['success', 3, false], ['skipped', 1, false],
    ]);
    expect(mixed.groups[0].label).toBe(translate('drawer.checks.group.failure.other', { count: 2 }));
    expect(mixed.groups[1].label).toBe(translate('drawer.checks.group.pending.one', { count: 1 }));
    expect(mixed.groups[0].items[0]).toMatchObject({ name: 'api-iam', detail: 'Checks falharam', url: 'https://ci.example.com/iam' });

    const allGreen = view(2);
    expect(allGreen.tone).toBe('ok');
    expect(allGreen.title).toBe(translate('drawer.checks.title.ok'));
    expect(allGreen.groups.map((g) => g.key)).toEqual(['success']);

    const running = view(3);
    expect(running.tone).toBe('run');
    expect(running.title).toBe(translate('drawer.checks.title.run'));

    // Nothing reported: no panel, and nothing claimed.
    expect(view(4).has).toBe(false);
  });

  it('never lets the CI signal contradict the checks panel: with checks listed, the signal says what the panel says', () => {
    const { store, t } = setup();
    const failing = [{ name: 'api-iam', state: 'failure' as const, detail: '' }, { name: 'web', state: 'success' as const, detail: '' }];
    store.prs.set([prOf(1, 11, { ci: 'ok', checks: failing }), prOf(2, 12, { ci: 'ok' })]);

    store.openPr(1);
    const ci = store.drawer()!.signals.find((sig) => sig.k === 'CI')!;
    expect(ci.v).toBe(t('drawer.checks.title.fail'));
    expect(ci.dot).toContain('pf-dot-fail');

    // Without checks the signal is the PR's own CI state, as before.
    store.openPr(2);
    expect(store.drawer()!.signals.find((sig) => sig.k === 'CI')!.dot).toContain('pf-dot-ok');
  });

  it('blocks approving and merging while checks are still running, and says why', async () => {
    const { store, gateway, t } = setup();
    store.prs.set([
      prOf(1, 11, { ci: 'run' }),
      prOf(2, 12, { ci: 'ok' }),
      prOf(3, 13, { ci: 'fail' }), // a failure is a warning, not a blocker
      prOf(4, 14, { ci: 'none' }),
    ]);
    const view = (id: number) => {
      store.openPr(id);
      const d = store.drawer()!;
      return { approve: d.approveDis, approveTip: d.approveTip, merge: d.mergeDis, blocked: d.blocked, text: d.blockedText };
    };

    expect(view(1)).toEqual({ approve: 'true', approveTip: t('drawer.checksRunning'), merge: 'true', blocked: true, text: t('drawer.checksRunning') });
    for (const id of [2, 3, 4]) {
      expect(view(id)).toMatchObject({ approve: 'false', approveTip: '', merge: 'false' });
    }

    // A keyboard can still reach a disabled button: the store refuses, nothing is sent, the user is told.
    store.openPr(1);
    await store.approvePr(1);
    expect(gateway.approvePullRequest).not.toHaveBeenCalled();
    expect(store.drawer()!.act.note).toBe(t('actions.error.checks_running'));
    await store.mergePr(1);
    expect(gateway.mergePullRequest).not.toHaveBeenCalled();
    expect(store.mergedMap()[1]).toBeUndefined();

    await store.approvePr(2);
    expect(gateway.approvePullRequest).toHaveBeenCalledTimes(1);
  });

  it('waits for the CI of a repository known to run it, before any check of the PR reported, and says why', async () => {
    const { store, gateway, t } = setup();
    store.prs.set([
      prOf(1, 11, { ci: 'none', repoRunsCi: true }), // Jenkins has not queued it yet
      prOf(2, 12, { ci: 'none' }), // a repository without CI, or not learned yet
      prOf(3, 13, { ci: 'ok', repoRunsCi: true }), // its CI reported: judged by it
    ]);
    const view = (id: number) => {
      store.openPr(id);
      const d = store.drawer()!;
      return { approve: d.approveDis, merge: d.mergeDis, text: d.blockedText, skip: d.showSkipCiWait };
    };

    expect(view(1)).toEqual({ approve: 'true', merge: 'true', text: t('drawer.ciExpected'), skip: true });
    expect(store.drawer()!.signals.find((sig) => sig.k === 'CI')!.v).toBe(t('drawer.ci.expected'));
    for (const id of [2, 3]) {
      expect(view(id)).toMatchObject({ approve: 'false', merge: 'false', text: '', skip: false });
    }

    // A keyboard can still reach a disabled button: the store refuses and nothing is sent.
    store.openPr(1);
    await store.approvePr(1);
    expect(gateway.approvePullRequest).not.toHaveBeenCalled();
    expect(store.drawer()!.act.note).toBe(t('actions.error.checks_expected'));
  });

  it('lets the user act once without waiting for CI, for that PR while its drawer is open, never for the repository', async () => {
    const { store, gateway, t } = setup();
    store.prs.set([
      prOf(1, 11, { ci: 'none', repoRunsCi: true }),
      prOf(2, 12, { ci: 'none', repoRunsCi: true }),
      prOf(3, 13, { ci: 'none', repoRunsCi: true }),
    ]);

    store.openPr(1);
    store.skipCiWait(1);
    const d = store.drawer()!;
    expect(d).toMatchObject({ approveDis: 'false', mergeDis: 'false', blockedText: '', showSkipCiWait: false });
    expect(d.mergeNote).toBe(t('drawer.ciWaitSkipped'));

    await store.approvePr(1);
    expect(gateway.approvePullRequest).toHaveBeenCalledWith(1, expect.anything(), { withoutWaitingForCi: true });
    await store.mergePr(1);
    expect(gateway.mergePullRequest).toHaveBeenCalledWith(1, expect.anything(), { withoutWaitingForCi: true });

    // Another PR of the same repository still waits: the choice was for PR 1 only.
    store.openPr(2);
    expect(store.drawer()!.mergeDis).toBe('true');

    // Opening a PR again starts over: the choice lasted while its drawer was open.
    store.openPr(3);
    store.skipCiWait(3);
    store.openPr(2);
    store.openPr(3);
    expect(store.drawer()!).toMatchObject({ showSkipCiWait: true, mergeDis: 'true' });
    store.skipCiWait(3);
    store.closeDrawer();
    store.openPr(3);
    expect(store.drawer()!.mergeDis).toBe('true');
    store.skipCiWait(2); // only the PR on screen can be unlocked
    expect(store.drawer()!.mergeDis).toBe('true');
  });

  it('sends no choice for an ordinary approve or merge', async () => {
    const { store, gateway } = setup();
    store.prs.set([prOf(1, 11, { ci: 'ok' })]);
    store.openPr(1);
    await store.approvePr(1);
    expect(gateway.approvePullRequest).toHaveBeenCalledWith(1, expect.anything(), undefined);
  });

  it('explains a "checks running" answer from the server, for checks that started after the screen was drawn', async () => {
    const { store, t } = setup();
    store.prs.set([prOf(1, 11, { ci: 'ok' })]); // the screen still says green
    const gateway = TestBed.inject(PULL_REQUEST_GATEWAY) as PullRequestGateway;
    (gateway as { approvePullRequest: unknown }).approvePullRequest = vi.fn(async () => {
      throw new ActionError('checks_running');
    });

    store.openPr(1);
    await store.approvePr(1);

    expect(store.drawer()!.act.note).toBe(t('actions.error.checks_running'));
    expect(store.approvedMap()[1]).toBeUndefined();
  });
});

describe('WorkspaceStore "Sincronizar"', () => {
  const status = (over: Partial<SyncStatus> = {}): SyncStatus => ({ state: 'running', total: 2, done: 0, current: '', ...over });
  const result = (over: Partial<SyncResult> = {}): SyncResult => ({ repositories: 2, added: 0, updated: 0, closed: 0, merged: 0, skipped: 0, failed: [], ...over });

  function setup(statuses: SyncStatus[], fetchWorkspace: PullRequestGateway['fetchWorkspace'] = async () => null, hasSync = true) {
    const { prGateway, sseGateway } = createFakeGateways();
    const queue = [...statuses];
    const gateway = {
      ...prGateway,
      fetchWorkspace: vi.fn(fetchWorkspace),
      startSync: hasSync ? vi.fn(async () => ({ started: true, status: queue.shift()! })) : undefined,
      syncStatus: hasSync ? vi.fn(async () => queue.shift() ?? statuses[statuses.length - 1]) : undefined,
      cancelSync: hasSync ? vi.fn(async () => undefined) : undefined,
    };
    TestBed.configureTestingModule({
      providers: [
        ActionCancellationManager,
        WorkspaceStore,
        { provide: PULL_REQUEST_GATEWAY, useValue: gateway },
        { provide: LIVE_EVENT_GATEWAY, useValue: sseGateway },
      ],
    });
    const store = TestBed.inject(WorkspaceStore);
    store.repos.set([{ name: 'acme/web', branch: 'main', access: 'active' }]);
    return { store, gateway, t: (key: string, params?: Record<string, string | number>) => TestBed.inject(LocaleStore).translate(key, params) };
  }

  it('starts the sync, follows its progress, and reloads the workspace only when it is done', async () => {
    vi.useFakeTimers();
    try {
      const order: string[] = [];
      const { store, gateway, t } = setup(
        [status(), status({ done: 1, current: 'acme/web' }), status({ state: 'done', done: 2, result: result({ merged: 1 }) })],
        async () => { order.push('reload'); return null; },
      );

      const done = store.runSync();
      await vi.advanceTimersByTimeAsync(0);
      expect(store.syncAction().running).toBe(true);

      await vi.advanceTimersByTimeAsync(1000); // the first poll: 1 done, so it is reading the 2nd of 2: acme/web
      expect(store.syncAction().label).toBe(t('actions.syncing.progress', { done: 2, total: 2, current: 'acme/web' }));
      expect(order).toEqual([]); // nothing reloaded while it runs

      await vi.advanceTimersByTimeAsync(1000);
      await done;
      expect(order).toEqual(['reload']);
      expect(gateway.startSync).toHaveBeenCalledTimes(1);
      expect(store.syncAction().note).toBe(t('actions.synced.summary', { parts: t('actions.synced.ended.one', { count: 1 }) }));
    } finally {
      vi.useRealTimers();
    }
  });

  it('asks the server to stop when the user cancels, and says it was canceled', async () => {
    vi.useFakeTimers();
    try {
      const { store, gateway, t } = setup([status(), status({ done: 1, current: 'acme/web' })]);
      const done = store.runSync();
      await vi.advanceTimersByTimeAsync(0);

      store.cancelAction('sync');
      await vi.advanceTimersByTimeAsync(1000);
      await done;

      expect(gateway.cancelSync).toHaveBeenCalledTimes(1);
      expect(store.syncAction().note).toBe(t('actions.syncCanceled'));
    } finally {
      vi.useRealTimers();
    }
  });

  it('says what it found, when nothing differed, and names what it could not sync', async () => {
    const found = setup([status({ state: 'done', done: 2, result: result({ closed: 1, merged: 2, added: 1, updated: 3 }) })]);
    await found.store.runSync();
    expect(found.store.syncAction().note).toBe(
      found.t('actions.synced.summary', { parts: [found.t('actions.synced.ended.other', { count: 3 }), found.t('actions.synced.added.one', { count: 1 }), found.t('actions.synced.updated.other', { count: 3 })].join(', ') }),
    );
    TestBed.resetTestingModule();

    const same = setup([status({ state: 'done', result: result() })]);
    await same.store.runSync();
    expect(same.store.syncAction().note).toBe(same.t('actions.synced'));
    TestBed.resetTestingModule();

    const partial = setup([status({ state: 'done', result: result({ closed: 1, failed: [{ repository: 'acme/api', code: 'not_found' }] }) })]);
    await partial.store.runSync();
    expect(partial.store.syncAction().note).toContain(partial.t('actions.synced.failed', { repos: 'acme/api' }));
  });

  it('says when GitHub\'s rate limit stopped it, and when to try again', async () => {
    const until = '2026-11-11T12:30:00Z';
    const { store, t } = setup([status({ state: 'done', done: 2, result: result({ closed: 1, skipped: 4, rateLimitedUntil: until, failed: [{ repository: 'acme/web', code: 'rate_limited' }] }) })]);
    await store.runSync();

    const time = new Date(until).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
    const note = store.syncAction().note;
    expect(note).toContain(t('actions.synced.rateLimited', { time, count: 4 }));
    expect(note).not.toContain(t('actions.synced.failed', { repos: 'acme/web' })); // the limit explains it, once
  });

  it('shows a failed sync as the error it is, for example the user\'s GitHub access being gone', async () => {
    const { store, t, gateway } = setup([status({ state: 'failed', error: { code: 'github_token_expired' } })]);
    await store.runSync();
    expect(store.syncAction().note).toBe(t('actions.error.github_token_expired'));
    expect(gateway.fetchWorkspace).not.toHaveBeenCalled();
  });

  it('says a sync was interrupted when the server running it went away, so it can be run again', async () => {
    const { store, t } = setup([status({ state: 'failed', error: { code: 'sync_interrupted' } })]);
    await store.runSync();
    expect(store.syncAction().note).toBe(t('actions.error.sync_interrupted'));
    expect(t('actions.error.sync_interrupted')).not.toBe('actions.error.sync_interrupted');
  });

  it('still reloads when the gateway cannot sync (nothing to ask GitHub)', async () => {
    const { store, gateway } = setup([], async () => null, false);
    await store.runSync();
    expect(gateway.fetchWorkspace).toHaveBeenCalledTimes(1);
  });
});

describe('WorkspaceStore repository sync', () => {
  function setup(syncRepository: PullRequestGateway['syncRepository']) {
    const { prGateway, sseGateway } = createFakeGateways();
    const gateway = { ...prGateway, fetchWorkspace: vi.fn(async () => null), syncRepository: vi.fn(syncRepository!) };
    TestBed.configureTestingModule({
      providers: [
        ActionCancellationManager,
        WorkspaceStore,
        { provide: PULL_REQUEST_GATEWAY, useValue: gateway },
        { provide: LIVE_EVENT_GATEWAY, useValue: sseGateway },
      ],
    });
    const store = TestBed.inject(WorkspaceStore);
    store.repos.set([
      { id: 7, name: 'acme/web', branch: 'main', access: 'active' },
      { id: 8, name: 'acme/api', branch: 'main', access: 'active' },
    ]);
    const card = (name: string) => store.allSeats().find((s) => s.name === name)!.sync!;
    return { store, gateway, card, t: (key: string, params?: Record<string, string | number>) => TestBed.inject(LocaleStore).translate(key, params) };
  }
  const found = { repositories: 1, added: 0, updated: 0, closed: 1, merged: 0, skipped: 0, failed: [] };

  it('syncs one card alone, says on that card what it found, and reloads', async () => {
    let finish!: () => void;
    const { gateway, card, t } = setup(() => new Promise((resolve) => (finish = () => resolve(found))));
    card('acme/web').run();
    card('acme/web').run(); // a double click is one sync
    expect(card('acme/web').act.running).toBe(true);
    expect(card('acme/api').act.running).toBe(false);
    expect(gateway.fetchWorkspace).not.toHaveBeenCalled();

    finish();
    await vi.waitFor(() => expect(card('acme/web').act.running).toBe(false));
    expect(gateway.syncRepository).toHaveBeenCalledTimes(1);
    expect(gateway.syncRepository).toHaveBeenCalledWith(7, expect.objectContaining({ operationId: expect.any(String) }));
    expect(gateway.fetchWorkspace).toHaveBeenCalledTimes(1);
    expect(card('acme/web').act.note).toBe(t('actions.synced.summary', { parts: t('actions.synced.ended.one', { count: 1 }) }));
    expect(card('acme/api').act.note).toBe('');
  });

  it('can be canceled, and names a failure on the card', async () => {
    const canceled = setup((_id, opts) => new Promise((_, reject) => opts!.signal!.addEventListener('abort', () => reject(new DOMException('Aborted', 'AbortError')))));
    canceled.card('acme/web').run();
    canceled.card('acme/web').act.cancel();
    await vi.waitFor(() => expect(canceled.card('acme/web').act.note).toBe(canceled.t('actions.syncCanceled')));
    TestBed.resetTestingModule();

    const failed = setup(async () => { throw new ActionError('github_unavailable'); });
    failed.card('acme/web').run();
    await vi.waitFor(() => expect(failed.card('acme/web').act.note).toBe(failed.t('actions.error.github_unavailable')));
    expect(failed.card('acme/web').act.dismissible).toBe(true);
  });
});

describe('WorkspaceStore notifications', () => {
  function notifiedAbout(pr: PullRequestItem, patch: Partial<NotificationItem> = {}): NotificationItem {
    return {
      id: pr.id * 10,
      kind: pr.dep ? 'risk' : 'turn',
      reason: pr.dep ? 'high_risk' : 'review_requested',
      repositoryId: 1,
      repositoryName: pr.repo,
      pullRequestId: pr.id,
      prNumber: pr.number,
      prTitle: pr.title,
      actorLogin: 'carol',
      details: {},
      createdAt: Date.now(),
      read: false,
      popUp: false,
      ...patch,
    };
  }

  function setup() {
    const { prGateway } = createFakeGateways();
    let deliver: ((n: NotificationItem) => void) | undefined;
    const sseGateway: LiveEventGateway = {
      connect: (_onEvent, onStateChange, onNotification) => {
        deliver = onNotification;
        onStateChange('conectado');
        return () => undefined;
      },
    };
    TestBed.configureTestingModule({
      providers: [
        ActionCancellationManager,
        WorkspaceStore,
        { provide: PULL_REQUEST_GATEWAY, useValue: prGateway },
        { provide: LIVE_EVENT_GATEWAY, useValue: sseGateway },
      ],
    });
    const store = TestBed.inject(WorkspaceStore);
    const center = TestBed.inject(NotificationStore);
    store.startLiveSession('octocat');
    loadWorkspaceFixture(store);
    return { store, center, deliver: (n: NotificationItem) => deliver?.(n) };
  }

  it('shows one side panel at a time: the center closes the PR drawer and a PR closes the center', () => {
    const { store, center } = setup();
    const pr = store.prs()[0];
    store.openPr(pr.id);
    center.toggleOpen();
    expect(center.isOpen()).toBe(true);
    expect(store.selectedPrId()).toBeNull();

    store.openPr(pr.id);
    expect(store.selectedPrId()).toBe(pr.id);
    expect(center.isOpen()).toBe(false);
  });

  it('hands live notifications to the notification center', () => {
    const { store, center, deliver } = setup();
    const pr = store.prs().find((p) => !p.dep)!;
    deliver(notifiedAbout(pr));
    expect(center.items().map((n) => n.pullRequestId)).toEqual([pr.id]);
    expect(center.unread()).toBe(1);
  });

  it('opens the drawer of the PR one notification is about', () => {
    const { store, center, deliver } = setup();
    const dep = store.prs().find((p) => p.dep)!;
    deliver(notifiedAbout(dep));
    center.activate([dep.id * 10]);
    expect(store.selectedPrId()).toBe(dep.id);
    expect(store.view()).toBe('radar');
  });

  it('opens the perspective of a burst', () => {
    const { store, center, deliver } = setup();
    const [a, b] = store.prs().filter((p) => !p.dep);
    deliver(notifiedAbout(a));
    deliver(notifiedAbout(b));
    center.activate([a.id * 10, b.id * 10]);
    expect(store.view()).toBe('inbox');
    expect(store.selectedPrId()).toBeNull();
  });

  it('reloads the workspace before opening a PR it does not know yet', async () => {
    const { store, center, deliver } = setup();
    const known = store.prs().find((p) => !p.dep)!;
    const fresh = { ...known, id: 777_777, number: 9001, title: 'Brand new' };
    const fetchWorkspace = vi.spyOn(TestBed.inject(PULL_REQUEST_GATEWAY), 'fetchWorkspace').mockImplementation(async () => ({
      repos: store.repos(),
      prs: [...store.prs(), fresh],
      events: [],
    }));
    deliver(notifiedAbout(fresh));
    center.activate([fresh.id * 10]);
    await vi.waitFor(() => expect(store.selectedPrId()).toBe(fresh.id));
    expect(fetchWorkspace).toHaveBeenCalled();
    expect(store.notice()).toBeNull();
  });

  it('says why it cannot open a PR that is gone or a repository no longer followed', async () => {
    const { store, center, deliver } = setup();
    const pr = store.prs().find((p) => !p.dep)!;
    deliver(notifiedAbout(pr, { id: 1, pullRequestId: 999_999, prNumber: 4321 }));
    center.activate([1]);
    await vi.waitFor(() => expect(store.notice()).toBe(TestBed.inject(LocaleStore).translate('notifications.prGone', { pr: 4321 })));

    deliver(notifiedAbout(pr, { id: 2, repositoryName: 'acme/gone' }));
    center.activate([2]);
    expect(store.notice()).toBe(TestBed.inject(LocaleStore).translate('notifications.unfollowed', { repo: 'acme/gone' }));
    expect(store.selectedPrId()).toBeNull();
  });
});

describe('WorkspaceStore repository readiness', () => {
  function setup(repos: readonly RepoInfo[]): WorkspaceStore {
    TestBed.resetTestingModule(); // a test may ask for several rings
    const { prGateway, sseGateway } = createFakeGateways();
    TestBed.configureTestingModule({
      providers: [
        ActionCancellationManager,
        WorkspaceStore,
        { provide: PULL_REQUEST_GATEWAY, useValue: prGateway },
        { provide: LIVE_EVENT_GATEWAY, useValue: sseGateway },
      ],
    });
    const store = TestBed.inject(WorkspaceStore);
    store.repos.set(repos);
    return store;
  }
  const ring = (readiness: RepoInfo['readiness']) => setup([{ id: 7, name: 'acme/web', branch: 'main', readiness }]).allSeats()[0];

  it('hands the seat its repository id, and no ring before the first check was queued', () => {
    const seat = setup([{ id: 7, name: 'acme/web', branch: 'main' }, { name: 'acme/old', branch: 'main' }]).allSeats();

    expect(seat[0]).toMatchObject({ repoId: 7, readiness: null });
    expect(seat[1]).toMatchObject({ repoId: null, readiness: null });
  });

  it('counts what is still pending, pluralised, with an accessible description', () => {
    expect(ring({ done: 5, applicable: 7, unknown: 1, status: 'done' }).readiness).toEqual({
      state: 'progress',
      done: 5,
      applicable: 7,
      pending: 2,
      unknown: 1,
      label: '5/7 · 2 pendentes',
      ariaLabel: 'Prontidão do repositório: 5 de 7, 2 pendentes',
    });
    expect(ring({ done: 6, applicable: 7, unknown: 0, status: 'done' }).readiness).toMatchObject({
      label: '6/7 · 1 pendente',
      ariaLabel: 'Prontidão do repositório: 6 de 7, 1 pendente',
    });
  });

  it('reads as ready when every applicable item is done, or when none applies (all unknown or dismissed)', () => {
    expect(ring({ done: 7, applicable: 7, unknown: 0, status: 'done' }).readiness).toMatchObject({
      state: 'complete',
      pending: 0,
      label: 'pronto',
      ariaLabel: 'Prontidão do repositório: pronto',
    });
    expect(ring({ done: 0, applicable: 0, unknown: 3, status: 'done' }).readiness).toMatchObject({ state: 'complete', pending: 0, label: 'pronto' });
  });

  it('says "verificando…" while a check is queued or running, and "não verificado" when it failed', () => {
    for (const status of ['pending', 'checking'] as const) {
      expect(ring({ done: 5, applicable: 7, unknown: 0, status }).readiness).toMatchObject({
        state: 'checking',
        label: 'verificando…',
        ariaLabel: 'Prontidão do repositório: verificando',
      });
    }
    expect(ring({ done: 5, applicable: 7, unknown: 0, status: 'failed', errorCode: 'rate_limited' }).readiness).toMatchObject({
      state: 'failed',
      label: 'não verificado',
      ariaLabel: 'Prontidão do repositório: não verificado',
    });
  });

  it('refreshes the workspace for live-only events without adding them to the timeline', () => {
    vi.useFakeTimers();
    try {
      const { prGateway } = createFakeGateways();
      const fetchWorkspace = vi.spyOn(prGateway, 'fetchWorkspace');
      let emit: ((evt: Omit<TimelineEventItem, 'key' | 't'>) => void) | null = null;
      TestBed.configureTestingModule({
        providers: [
          ActionCancellationManager,
          WorkspaceStore,
          { provide: PULL_REQUEST_GATEWAY, useValue: prGateway },
          {
            provide: LIVE_EVENT_GATEWAY,
            useValue: {
              connect: (onEvent: (evt: Omit<TimelineEventItem, 'key' | 't'>) => void) => {
                emit = onEvent;
                return () => undefined;
              },
            },
          },
        ],
      });
      const store = TestBed.inject(WorkspaceStore);
      store.startLiveSession();
      expect(fetchWorkspace).toHaveBeenCalledTimes(1);

      emit!({ kind: 'info', type: 'repository.readiness_updated', text: 'x', repo: 'acme/web', refreshWorkspace: true, liveOnly: true, fresh: true });
      vi.advanceTimersByTime(300);

      expect(fetchWorkspace).toHaveBeenCalledTimes(2);
      expect(store.events()).toEqual([]);
      expect(store.unreadEvents()).toBe(0);

      emit!({ kind: 'ok', type: 'readiness.item_done', text: 'y', repo: 'acme/web', refreshWorkspace: true, fresh: true });
      expect(store.events().map((e) => e.type)).toEqual(['readiness.item_done']);
    } finally {
      vi.useRealTimers();
    }
  });
});
