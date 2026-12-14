import { TestBed } from '@angular/core/testing';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { SessionExpiryMonitor } from '../../application/use-cases/session-expiry.monitor';
import { ActionError } from '../../domain/models/action-error.models';
import { HttpBotFindingsGateway } from './http-bot-findings.gateway';

const DTO = {
  enabled: true,
  threads_total: 130,
  truncated: true,
  findings: [
    {
      bot: 'coderabbitai',
      bot_avatar_url: 'https://avatars.githubusercontent.com/in/347564?v=4',
      severity: 'high',
      summary: 'Guard the map.',
      text: 'Guard the map.\n\nIt panics when cold.',
      path: 'api/a.go',
      line: 12,
      owned: true,
      resolved: true,
      resolved_by: 'ana',
      outdated: false,
      replies: 2,
      url: 'https://github.com/acme/web/pull/7#discussion_r1',
    },
    { bot: 'copilot-pull-request-reviewer', bot_avatar_url: '', severity: '', summary: 'Use lower case.', text: 'Use lower case.', path: 'b.ts', line: 0, owned: false, resolved: false, resolved_by: '', outdated: true, replies: 0, url: 'https://github.com/acme/web/pull/7#discussion_r2' },
  ],
};

function gateway(): HttpBotFindingsGateway {
  TestBed.configureTestingModule({ providers: [HttpBotFindingsGateway] });
  return TestBed.inject(HttpBotFindingsGateway);
}

describe('HttpBotFindingsGateway', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    TestBed.resetTestingModule();
  });

  it('fetches a PR’s findings and maps every field to camelCase', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify(DTO), { status: 200 }));
    const view = await gateway().fetchBotFindings('acme/web', 7);

    expect(String(fetchSpy.mock.calls[0][0])).toBe('/api/v1/repositories/acme/web/pulls/7/bot-findings');
    expect(view).toEqual({
      enabled: true,
      threadsTotal: 130,
      truncated: true,
      findings: [
        {
          bot: 'coderabbitai',
          botAvatarUrl: 'https://avatars.githubusercontent.com/in/347564?v=4',
          severity: 'high',
          summary: 'Guard the map.',
          text: 'Guard the map.\n\nIt panics when cold.',
          path: 'api/a.go',
          line: 12,
          owned: true,
          resolved: true,
          resolvedBy: 'ana',
          outdated: false,
          replies: 2,
          url: 'https://github.com/acme/web/pull/7#discussion_r1',
        },
        {
          bot: 'copilot-pull-request-reviewer',
          botAvatarUrl: '',
          severity: 'none',
          summary: 'Use lower case.',
          text: 'Use lower case.',
          path: 'b.ts',
          line: 0,
          owned: false,
          resolved: false,
          resolvedBy: '',
          outdated: true,
          replies: 0,
          url: 'https://github.com/acme/web/pull/7#discussion_r2',
        },
      ],
    });
  });

  it('reads a switched-off module as disabled with nothing to show', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({ enabled: false, findings: [] }), { status: 200 }));
    expect(await gateway().fetchBotFindings('acme/web', 7)).toEqual({ enabled: false, findings: [], threadsTotal: 0, truncated: false });
  });

  it('only lets https addresses through as avatars and links', async () => {
    const odd = { ...DTO, findings: [{ ...DTO.findings[0], bot_avatar_url: 'javascript:alert(1)', url: 'javascript:alert(1)' }] };
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify(odd), { status: 200 }));
    const [finding] = (await gateway().fetchBotFindings('acme/web', 7)).findings;
    expect(finding.botAvatarUrl).toBe('');
    expect(finding.url).toBe('');
  });

  it('passes the abort signal and the operation id along', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify(DTO), { status: 200 }));
    const controller = new AbortController();
    await gateway().fetchBotFindings('acme/web', 7, { signal: controller.signal, operationId: 'op-1' });

    const init = fetchSpy.mock.calls[0][1] as RequestInit;
    expect(init.signal).toBe(controller.signal);
    expect(init.headers).toEqual({ 'X-Operation-ID': 'op-1' });
  });

  it('rejects with an ActionError carrying the server code and when a limit lifts, and reports an expired session', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response(JSON.stringify({ error: 'slow down', code: 'rate_limited', retry_at: '2026-12-14T15:00:00Z' }), { status: 429 }),
    );
    await expect(gateway().fetchBotFindings('acme/web', 7)).rejects.toEqual(new ActionError('rate_limited', 'slow down', '2026-12-14T15:00:00Z'));

    TestBed.resetTestingModule();
    vi.restoreAllMocks();
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({ code: 'github_token_expired' }), { status: 401 }));
    const gw = gateway();
    const report = vi.spyOn(TestBed.inject(SessionExpiryMonitor), 'report').mockImplementation(() => undefined);
    await expect(gw.fetchBotFindings('acme/web', 7)).rejects.toBeInstanceOf(ActionError);
    expect(report).toHaveBeenCalledWith('github_token_expired');
  });

  it('turns a network failure into an ActionError, and lets an abort through', async () => {
    vi.spyOn(globalThis, 'fetch').mockRejectedValue(new TypeError('offline'));
    await expect(gateway().fetchBotFindings('acme/web', 7)).rejects.toEqual(new ActionError('unknown'));

    TestBed.resetTestingModule();
    vi.restoreAllMocks();
    vi.spyOn(globalThis, 'fetch').mockRejectedValue(new DOMException('aborted', 'AbortError'));
    await expect(gateway().fetchBotFindings('acme/web', 7)).rejects.toMatchObject({ name: 'AbortError' });
  });
});
