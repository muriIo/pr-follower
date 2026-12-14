import { TestBed } from '@angular/core/testing';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { SessionExpiryMonitor } from '../../application/use-cases/session-expiry.monitor';
import { ActionError } from '../../domain/models/action-error.models';
import { HttpReadinessGateway } from './http-readiness.gateway';

const DTO = {
  repository_id: 7,
  status: 'done',
  done: 5,
  applicable: 7,
  unknown: 1,
  finished_at: '2026-12-13T12:00:00Z',
  protection_checked_at: '2026-12-13T11:00:00Z',
  items: [
    {
      key: 'agent_guidelines',
      state: 'missing',
      suggested_path: 'AGENTS.md',
      template: '# Agents\n',
      docs_url: 'https://docs.github.com/x',
      dismissal: null,
    },
    { key: 'codeowners', state: 'done', evidence_path: '.github/CODEOWNERS', dismissal: null },
    { key: 'pr_template', state: 'missing', dismissal: { by_login: 'ana', at: '2026-12-13T10:00:00Z' } },
  ],
};

function gateway(): HttpReadinessGateway {
  TestBed.configureTestingModule({ providers: [HttpReadinessGateway] });
  return TestBed.inject(HttpReadinessGateway);
}

describe('HttpReadinessGateway', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    TestBed.resetTestingModule();
  });

  it('fetches a checklist and maps every field to camelCase', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify(DTO), { status: 200 }));
    const readiness = await gateway().fetchReadiness(7);

    expect(String(fetchSpy.mock.calls[0][0])).toBe('/api/v1/repositories/7/readiness');
    expect((fetchSpy.mock.calls[0][1] as RequestInit).method).toBe('GET');
    expect(readiness).toEqual({
      repositoryId: 7,
      status: 'done',
      done: 5,
      applicable: 7,
      unknown: 1,
      finishedAt: '2026-12-13T12:00:00Z',
      protectionCheckedAt: '2026-12-13T11:00:00Z',
      items: [
        {
          key: 'agent_guidelines',
          state: 'missing',
          suggestedPath: 'AGENTS.md',
          template: '# Agents\n',
          docsUrl: 'https://docs.github.com/x',
          dismissal: null,
        },
        { key: 'codeowners', state: 'done', evidencePath: '.github/CODEOWNERS', dismissal: null },
        { key: 'pr_template', state: 'missing', dismissal: { byLogin: 'ana', at: '2026-12-13T10:00:00Z' } },
      ],
    });
  });

  it('carries the error code of a failed check and leaves absent times out', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response(JSON.stringify({ repository_id: 7, status: 'failed', error_code: 'rate_limited', done: 0, applicable: 0, unknown: 0, items: [] }), { status: 200 }),
    );
    const readiness = await gateway().fetchReadiness(7);

    expect(readiness).toEqual({ repositoryId: 7, status: 'failed', errorCode: 'rate_limited', done: 0, applicable: 0, unknown: 0, items: [] });
    expect(readiness).not.toHaveProperty('finishedAt');
  });

  it('dismisses and restores an item with PUT and DELETE, answering the fresh checklist', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(DTO), { status: 200 }));
    const gw = gateway();

    expect((await gw.dismissItem(7, 'pr_template')).repositoryId).toBe(7);
    await gw.restoreItem(7, 'pr_template');

    expect(fetchSpy.mock.calls.map((c) => [String(c[0]), (c[1] as RequestInit).method])).toEqual([
      ['/api/v1/repositories/7/readiness/pr_template/dismissal', 'PUT'],
      ['/api/v1/repositories/7/readiness/pr_template/dismissal', 'DELETE'],
    ]);
  });

  it('queues a check with POST and takes the 202 answer', async () => {
    const fetchSpy = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValue(new Response(JSON.stringify({ ...DTO, status: 'pending' }), { status: 202 }));
    const readiness = await gateway().requestCheck(7);

    expect(String(fetchSpy.mock.calls[0][0])).toBe('/api/v1/repositories/7/readiness/check');
    expect((fetchSpy.mock.calls[0][1] as RequestInit).method).toBe('POST');
    expect(readiness.status).toBe('pending');
  });

  it('passes the abort signal and the operation id along', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify(DTO), { status: 200 }));
    const controller = new AbortController();
    await gateway().fetchReadiness(7, { signal: controller.signal, operationId: 'op-1' });

    const init = fetchSpy.mock.calls[0][1] as RequestInit;
    expect(init.signal).toBe(controller.signal);
    expect(init.headers).toEqual({ 'X-Operation-ID': 'op-1' });
  });

  it('rejects with an ActionError carrying the server code, and reports an expired session', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({ error: 'no such repository', code: 'not_found' }), { status: 404 }));
    await expect(gateway().fetchReadiness(9)).rejects.toEqual(new ActionError('not_found', 'no such repository'));

    TestBed.resetTestingModule();
    vi.restoreAllMocks();
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({ code: 'unauthorized' }), { status: 401 }));
    const gw = gateway();
    const report = vi.spyOn(TestBed.inject(SessionExpiryMonitor), 'report').mockImplementation(() => undefined);
    await expect(gw.requestCheck(7)).rejects.toBeInstanceOf(ActionError);
    expect(report).toHaveBeenCalledWith('unauthorized');
  });

  it('turns a network failure into an ActionError, and lets an abort through', async () => {
    vi.spyOn(globalThis, 'fetch').mockRejectedValue(new TypeError('offline'));
    await expect(gateway().fetchReadiness(7)).rejects.toEqual(new ActionError('unknown'));

    TestBed.resetTestingModule();
    vi.restoreAllMocks();
    vi.spyOn(globalThis, 'fetch').mockRejectedValue(new DOMException('aborted', 'AbortError'));
    await expect(gateway().fetchReadiness(7)).rejects.toMatchObject({ name: 'AbortError' });
  });
});
