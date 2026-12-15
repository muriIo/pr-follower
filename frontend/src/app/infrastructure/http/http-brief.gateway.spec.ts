import { TestBed } from '@angular/core/testing';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { SessionExpiryMonitor } from '../../application/use-cases/session-expiry.monitor';
import { ActionError } from '../../domain/models/action-error.models';
import { HttpBriefGateway } from './http-brief.gateway';

function gateway(): HttpBriefGateway {
  TestBed.configureTestingModule({ providers: [HttpBriefGateway] });
  return TestBed.inject(HttpBriefGateway);
}

function answer(body: unknown, status = 200): Response {
  return new Response(body === null ? null : JSON.stringify(body), { status });
}

describe('HttpBriefGateway', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    TestBed.resetTestingModule();
  });

  it('reads the provider status and maps it', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      answer({ state: 'key_refused', provider: 'anthropic', model: 'claude-sonnet-5-5', host: 'api.anthropic.com', checked_at: '2026-12-14T10:00:00Z', problems: ['key_refused'] }),
    );
    const status = await gateway().fetchStatus();
    expect(String(fetchSpy.mock.calls[0][0])).toBe('/api/v1/brief/status');
    expect(status).toEqual({
      state: 'key_refused',
      provider: 'anthropic',
      model: 'claude-sonnet-5-5',
      host: 'api.anthropic.com',
      checkedAt: '2026-12-14T10:00:00Z',
      problems: ['key_refused'],
    });
  });

  it('reads a cached brief in the reader’s locale and fills missing groups', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      answer({
        enabled: true,
        repository_disabled: false,
        brief: {
          status: 'ready',
          body: { summary: ['Cart totals change.'], your_files: null, risks: ['Rounding.'], open_threads: null, rule_checks: null, questions: ['Why?'] },
          head_sha: 'abc',
          stale: true,
          provider: 'anthropic',
          model: 'claude-sonnet-5-5',
          host: 'api.anthropic.com',
          input_bytes: 1200,
          trimmed: true,
          created_by: 'octocat',
          created_at: '2026-12-14T10:00:00Z',
        },
      }),
    );
    const view = await gateway().fetchBrief('acme/web', 42, 'en-US');
    expect(String(fetchSpy.mock.calls[0][0])).toBe('/api/v1/repositories/acme/web/pulls/42/brief?locale=en-US');
    expect(view).toEqual({
      enabled: true,
      repositoryDisabled: false,
      disabledBy: '',
      brief: {
        status: 'ready',
        body: { summary: ['Cart totals change.'], yourFiles: [], risks: ['Rounding.'], openThreads: [], ruleChecks: [], questions: ['Why?'], plain: '' },
        headSha: 'abc',
        stale: true,
        provider: 'anthropic',
        model: 'claude-sonnet-5-5',
        host: 'api.anthropic.com',
        inputBytes: 1200,
        trimmed: true,
        createdBy: 'octocat',
        createdAt: '2026-12-14T10:00:00Z',
        errorCode: '',
      },
    });
  });

  it('generates with a POST that carries the locale, the replace flag and the operation id', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(answer({ enabled: true, repository_disabled: false, brief: null }));
    const signal = new AbortController().signal;
    await gateway().generateBrief('acme/web', 42, 'pt-BR', true, { signal, operationId: 'op-1' });
    const [url, init] = fetchSpy.mock.calls[0];
    expect(String(url)).toBe('/api/v1/repositories/acme/web/pulls/42/brief');
    expect(init?.method).toBe('POST');
    expect(JSON.parse(String(init?.body))).toEqual({ locale: 'pt-BR', replace: true });
    expect(init?.headers).toEqual({ 'Content-Type': 'application/json', 'X-Operation-ID': 'op-1' });
    expect(init?.signal).toBe(signal);
  });

  it('rejects a refusal with its code and retry time', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      answer({ error: 'the ai provider is unavailable', code: 'brief_provider_unavailable', retry_at: '2026-12-14T10:05:00Z' }, 502),
    );
    const error = await gateway().generateBrief('acme/web', 42, 'pt-BR', false).catch((e: unknown) => e);
    expect(error).toBeInstanceOf(ActionError);
    expect((error as ActionError).code).toBe('brief_provider_unavailable');
    expect((error as ActionError).retryAt).toBe('2026-12-14T10:05:00Z');
  });

  it('reports an expired session and lets an abort pass through', async () => {
    const report = vi.fn();
    TestBed.configureTestingModule({ providers: [HttpBriefGateway, { provide: SessionExpiryMonitor, useValue: { report } }] });
    const gw = TestBed.inject(HttpBriefGateway);
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(answer({ error: 'x', code: 'unauthorized' }, 401));
    await expect(gw.fetchStatus()).rejects.toBeInstanceOf(ActionError);
    expect(report).toHaveBeenCalledWith('unauthorized');

    vi.spyOn(globalThis, 'fetch').mockRejectedValueOnce(new DOMException('aborted', 'AbortError'));
    await expect(gw.fetchStatus()).rejects.toMatchObject({ name: 'AbortError' });
    vi.spyOn(globalThis, 'fetch').mockRejectedValueOnce(new TypeError('offline'));
    await expect(gw.fetchStatus()).rejects.toMatchObject({ code: 'unknown' });
  });

  it('reads and sets a repository’s switch', async () => {
    const fetchSpy = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(answer({ available: true, enabled: false, disabled_by: 'ana', disabled_at: '2026-12-14T10:00:00Z' }))
      .mockResolvedValueOnce(answer(null, 204))
      .mockResolvedValueOnce(answer(null, 204))
      .mockResolvedValueOnce(answer(null, 204));
    const gw = gateway();
    expect(await gw.fetchRepositorySetting(3)).toEqual({ available: true, enabled: false, disabledBy: 'ana' });
    await gw.setRepositoryEnabled(3, false);
    await gw.setRepositoryEnabled(3, true);
    await gw.cancelOperation('op 1');
    expect(fetchSpy.mock.calls.map(([url, init]) => `${init?.method ?? 'GET'} ${String(url)}`)).toEqual([
      'GET /api/v1/repositories/3/brief-optout',
      'PUT /api/v1/repositories/3/brief-optout',
      'DELETE /api/v1/repositories/3/brief-optout',
      'DELETE /api/v1/operations/op%201',
    ]);
  });
});
