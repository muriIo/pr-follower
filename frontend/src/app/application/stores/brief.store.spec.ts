import { TestBed } from '@angular/core/testing';
import { describe, expect, it, vi } from 'vitest';
import { BRIEF_GATEWAY, BriefGateway } from '../../domain/gateways/brief.gateways';
import { TRANSLATION_GATEWAY } from '../../domain/gateways/workspace.gateways';
import { ActionError } from '../../domain/models/action-error.models';
import { BriefProviderStatus, PrBrief, PrBriefView } from '../../domain/models/brief.models';
import { PullRequestItem } from '../../domain/models/workspace.models';
import { BriefStore } from './brief.store';
import { LocaleStore } from './locale.store';
import { WorkspaceStore } from './workspace.store';

const READY: BriefProviderStatus = { state: 'ready', provider: 'anthropic', model: 'claude-sonnet-5-5', host: 'api.anthropic.com', checkedAt: '', problems: [] };

function brief(status: PrBrief['status'] = 'ready', summary = 'Cart totals change.'): PrBrief {
  return {
    status,
    body: { summary: [summary], yourFiles: [], risks: [], openThreads: [], ruleChecks: [], questions: [], plain: '' },
    headSha: 'abc',
    stale: false,
    provider: 'anthropic',
    model: 'claude-sonnet-5-5',
    host: 'api.anthropic.com',
    inputBytes: 10,
    trimmed: false,
    createdBy: 'octocat',
    createdAt: '2026-12-14T10:00:00Z',
    errorCode: status === 'failed' ? 'brief_provider_unavailable' : '',
  };
}

function view(b: PrBrief | null = null, extra: Partial<PrBriefView> = {}): PrBriefView {
  return { enabled: true, repositoryDisabled: false, disabledBy: '', brief: b, ...extra };
}

function pr(id: number): PullRequestItem {
  return { id, number: id * 10, repo: 'acme/web', reviews: [] } as unknown as PullRequestItem;
}

function setup(over: Partial<BriefGateway> = {}) {
  const gateway = {
    fetchStatus: vi.fn(async () => READY),
    fetchBrief: vi.fn(async () => view()),
    generateBrief: vi.fn(async () => view(brief())),
    fetchRepositorySetting: vi.fn(async () => ({ available: true, enabled: true, disabledBy: '' })),
    setRepositoryEnabled: vi.fn(async () => undefined),
    cancelOperation: vi.fn(async () => undefined),
    ...over,
  };
  TestBed.configureTestingModule({
    providers: [
      { provide: BRIEF_GATEWAY, useValue: gateway },
      { provide: TRANSLATION_GATEWAY, useValue: { loadDictionary: async () => ({}) } },
    ],
  });
  const store = TestBed.inject(BriefStore);
  const workspace = TestBed.inject(WorkspaceStore);
  const locale = TestBed.inject(LocaleStore);
  workspace.prs.set([pr(1), pr(2)]);
  return { gateway, store, workspace, locale };
}

function open(workspace: WorkspaceStore, prId: number | null): void {
  workspace.selectedPrId.set(prId);
  TestBed.tick();
}

function live(workspace: WorkspaceStore, type: string, pr?: number): void {
  workspace.liveEvent.set({ type, pr, seq: (workspace.liveEvent()?.seq ?? 0) + 1 });
  TestBed.tick();
}

describe('BriefStore', () => {
  it('reads the provider status once and the open PR’s brief in the reader’s locale', async () => {
    const { gateway, store, workspace } = setup({ fetchBrief: vi.fn(async () => view(brief())) });
    open(workspace, 1);
    await vi.waitFor(() => expect(store.state()?.status).toBe('ready'));
    expect(gateway.fetchBrief).toHaveBeenCalledWith('acme/web', 10, 'pt-BR', expect.objectContaining({ signal: expect.any(AbortSignal) }));
    expect(store.state()?.view?.brief?.body.summary).toEqual(['Cart totals change.']);
    expect(store.provider()).toEqual(READY);

    open(workspace, 2);
    await vi.waitFor(() => expect(store.state()?.prId).toBe(2));
    expect(gateway.fetchStatus).toHaveBeenCalledTimes(1);
  });

  it('reads the brief again in the new language when the reader switches it', async () => {
    const { gateway, workspace, locale } = setup();
    open(workspace, 1);
    await vi.waitFor(() => expect(gateway.fetchBrief).toHaveBeenCalledTimes(1));
    locale.locale.set('en-US');
    TestBed.tick();
    await vi.waitFor(() => expect(gateway.fetchBrief).toHaveBeenLastCalledWith('acme/web', 10, 'en-US', expect.anything()));
  });

  it('generates with an operation id, shows generating, then the brief', async () => {
    let finish!: (v: PrBriefView) => void;
    const { gateway, store, workspace } = setup({ generateBrief: vi.fn(() => new Promise<PrBriefView>((resolve) => (finish = resolve))) });
    open(workspace, 1);
    await vi.waitFor(() => expect(store.state()?.status).toBe('ready'));

    const done = store.generate();
    expect(store.state()?.status).toBe('generating');
    expect(gateway.generateBrief).toHaveBeenCalledWith('acme/web', 10, 'pt-BR', false, {
      signal: expect.any(AbortSignal),
      operationId: expect.stringMatching(/^op-brief-1-/),
    });
    finish(view(brief()));
    await done;
    expect(store.state()).toMatchObject({ status: 'ready', failure: null });
    expect(store.state()?.view?.brief?.status).toBe('ready');
  });

  it('cancels a generation on the server and returns to what was shown', async () => {
    const generateBrief = vi.fn<BriefGateway['generateBrief']>(
        (_r, _n, _l, _x, options) =>
          new Promise<PrBriefView>((_, reject) => options?.signal?.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')))),
    );
    const { gateway, store, workspace } = setup({ generateBrief });
    open(workspace, 1);
    await vi.waitFor(() => expect(store.state()?.status).toBe('ready'));
    const done = store.generate();
    const opId = generateBrief.mock.calls[0][4]?.operationId;
    store.cancel();
    await done;
    expect(gateway.cancelOperation).toHaveBeenCalledWith(opId);
    expect(store.state()).toMatchObject({ status: 'ready', failure: null, view: view() });
  });

  it('shows a refusal with its code and retry time, and "Tentar de novo" generates again', async () => {
    const generateBrief = vi
      .fn<BriefGateway['generateBrief']>()
      .mockRejectedValueOnce(new ActionError('brief_daily_limit', 'limit'))
      .mockResolvedValueOnce(view(brief()));
    const { store, workspace } = setup({ generateBrief });
    open(workspace, 1);
    await vi.waitFor(() => expect(store.state()?.status).toBe('ready'));
    await store.generate();
    expect(store.state()).toMatchObject({ status: 'error', failure: { code: 'brief_daily_limit', detail: 'limit', time: '' } });
    await store.retry();
    expect(store.state()?.status).toBe('ready');
    expect(generateBrief).toHaveBeenLastCalledWith('acme/web', 10, 'pt-BR', false, expect.anything());
  });

  it('regenerating a failed or stale brief replaces it', async () => {
    const { gateway, store, workspace } = setup({ fetchBrief: vi.fn(async () => view(brief('failed'))) });
    open(workspace, 1);
    await vi.waitFor(() => expect(store.state()?.view?.brief?.status).toBe('failed'));
    await store.retry();
    expect(gateway.generateBrief).toHaveBeenCalledWith('acme/web', 10, 'pt-BR', true, expect.anything());
  });

  it('a failed "Gerar de novo" keeps the brief and its error, and "Tentar de novo" still replaces it', async () => {
    const generateBrief = vi
      .fn<BriefGateway['generateBrief']>()
      .mockRejectedValueOnce(new ActionError('brief_prompt_cut'))
      .mockResolvedValueOnce(view({ ...brief('ready', 'New.'), createdAt: '2026-12-14T11:00:00Z' }));
    const { gateway, store, workspace } = setup({ fetchBrief: vi.fn(async () => view(brief())), generateBrief });
    open(workspace, 1);
    await vi.waitFor(() => expect(store.state()?.status).toBe('ready'));
    await store.generate(true);
    expect(store.state()).toMatchObject({ status: 'error', failure: { code: 'brief_prompt_cut' } });

    // The server announces the end of the run: the same brief is read again and the reason stays.
    live(workspace, 'pull_request.brief_ready', 1);
    await vi.waitFor(() => expect(gateway.fetchBrief).toHaveBeenCalledTimes(2));
    await new Promise((resolve) => setTimeout(resolve));
    expect(store.state()).toMatchObject({ status: 'error', failure: { code: 'brief_prompt_cut' } });
    expect(store.state()?.view?.brief?.body.summary).toEqual(['Cart totals change.']);

    await store.retry();
    expect(generateBrief).toHaveBeenLastCalledWith('acme/web', 10, 'pt-BR', true, expect.anything());
    expect(store.state()?.view?.brief?.body.summary).toEqual(['New.']);
  });

  it('keeps why a first generation failed when its end is announced, and shows a brief made since', async () => {
    const fetchBrief = vi.fn<BriefGateway['fetchBrief']>().mockResolvedValueOnce(view()).mockResolvedValueOnce(view()).mockResolvedValueOnce(view(brief()));
    const { store, workspace } = setup({ fetchBrief, generateBrief: vi.fn().mockRejectedValue(new ActionError('github_unavailable')) });
    open(workspace, 1);
    await vi.waitFor(() => expect(store.state()?.status).toBe('ready'));
    await store.generate();
    live(workspace, 'pull_request.brief_ready', 1);
    await vi.waitFor(() => expect(fetchBrief).toHaveBeenCalledTimes(2));
    await new Promise((resolve) => setTimeout(resolve));
    expect(store.state()).toMatchObject({ status: 'error', failure: { code: 'github_unavailable' } });

    live(workspace, 'pull_request.brief_ready', 1); // another reader made one
    await vi.waitFor(() => expect(store.state()).toMatchObject({ status: 'ready', failure: null }));
  });

  it('offers to generate again when someone else’s generation is cancelled', async () => {
    const fetchBrief = vi.fn<BriefGateway['fetchBrief']>().mockResolvedValueOnce(view(brief('generating'))).mockResolvedValueOnce(view());
    const { store, workspace } = setup({ fetchBrief });
    open(workspace, 1);
    await vi.waitFor(() => expect(store.state()?.status).toBe('generating'));
    live(workspace, 'pull_request.brief_ready', 1);
    await vi.waitFor(() => expect(store.state()).toMatchObject({ status: 'ready', view: view() }));
  });

  it('waits for someone else’s generation and reads the brief when it is ready', async () => {
    const fetchBrief = vi.fn<BriefGateway['fetchBrief']>().mockResolvedValueOnce(view(brief('generating'))).mockResolvedValueOnce(view(brief()));
    const { store, workspace } = setup({ fetchBrief });
    open(workspace, 1);
    await vi.waitFor(() => expect(store.state()?.status).toBe('generating'));
    live(workspace, 'pull_request.brief_ready', 2);
    expect(fetchBrief).toHaveBeenCalledTimes(1); // another PR's brief
    live(workspace, 'pull_request.brief_ready', 1);
    await vi.waitFor(() => expect(store.state()?.status).toBe('ready'));
    expect(fetchBrief).toHaveBeenCalledTimes(2);
  });

  it('reads the provider status again when it changes', async () => {
    const fetchStatus = vi.fn<BriefGateway['fetchStatus']>().mockResolvedValueOnce(READY).mockResolvedValueOnce({ ...READY, state: 'key_refused', problems: ['key_refused'] });
    const { store, workspace } = setup({ fetchStatus });
    open(workspace, 1);
    await vi.waitFor(() => expect(store.provider()?.state).toBe('ready'));
    live(workspace, 'brief.status_changed');
    await vi.waitFor(() => expect(store.provider()?.state).toBe('key_refused'));
  });

  it('does not ask for a brief when the operator configured no provider', async () => {
    const { gateway, store, workspace } = setup({ fetchStatus: vi.fn(async () => ({ ...READY, state: 'off' as const })) });
    open(workspace, 1);
    await vi.waitFor(() => expect(store.provider()?.state).toBe('off'));
    expect(gateway.fetchBrief).not.toHaveBeenCalled();
    expect(store.state()).toBeNull();
  });

  it('closes with the drawer', async () => {
    const { store, workspace } = setup();
    open(workspace, 1);
    await vi.waitFor(() => expect(store.state()?.status).toBe('ready'));
    open(workspace, null);
    expect(store.state()).toBeNull();
  });

  it('reads and flips a repository’s switch, keeping the last value on a refusal', async () => {
    const setRepositoryEnabled = vi.fn<BriefGateway['setRepositoryEnabled']>().mockResolvedValueOnce(undefined).mockRejectedValueOnce(new ActionError('not_found'));
    const fetchRepositorySetting = vi
      .fn<BriefGateway['fetchRepositorySetting']>()
      .mockResolvedValueOnce({ available: true, enabled: true, disabledBy: '' })
      .mockResolvedValueOnce({ available: true, enabled: false, disabledBy: 'octocat' });
    const { store } = setup({ setRepositoryEnabled, fetchRepositorySetting });
    await store.loadSetting(3);
    expect(store.settings()[3]).toEqual({ available: true, enabled: true, disabledBy: '' });
    await store.setEnabled(3, false);
    expect(setRepositoryEnabled).toHaveBeenCalledWith(3, false);
    expect(store.settings()[3]).toEqual({ available: true, enabled: false, disabledBy: 'octocat' });
    await expect(store.setEnabled(3, true)).rejects.toBeInstanceOf(ActionError);
    expect(store.settings()[3]?.enabled).toBe(false);
    expect(store.settingBusy()[3]).toBe(false);
  });
});
