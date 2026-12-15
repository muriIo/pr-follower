import { TestBed } from '@angular/core/testing';
import { describe, expect, it, vi } from 'vitest';
import { WorkspaceStore } from '../../../../application/stores/workspace.store';
import { BOT_FINDINGS_GATEWAY } from '../../../../domain/gateways/bot-findings.gateways';
import { TRANSLATION_GATEWAY } from '../../../../domain/gateways/workspace.gateways';
import { ActionError } from '../../../../domain/models/action-error.models';
import { BotFinding, BotFindingsView } from '../../../../domain/models/bot-findings.models';
import { PullRequestItem } from '../../../../domain/models/workspace.models';
import { BotFindingsComponent } from './bot-findings.component';

function finding(overrides: Partial<BotFinding> = {}): BotFinding {
  return {
    bot: 'coderabbitai',
    botAvatarUrl: 'https://avatars.githubusercontent.com/in/347564?v=4',
    severity: 'high',
    summary: 'Guard the map.',
    text: 'Guard the map.\n\nThe lookup panics when the cache is cold.',
    path: 'api/a.go',
    line: 12,
    owned: true,
    resolved: false,
    resolvedBy: '',
    outdated: false,
    replies: 0,
    url: 'https://github.com/acme/web/pull/7#discussion_r1',
    ...overrides,
  };
}

function view(findings: readonly BotFinding[], overrides: Partial<BotFindingsView> = {}): BotFindingsView {
  return { enabled: true, findings, threadsTotal: findings.length, truncated: false, ...overrides };
}

async function setup(answer: () => Promise<BotFindingsView>) {
  const gateway = { fetchBotFindings: vi.fn(answer) };
  TestBed.configureTestingModule({
    imports: [BotFindingsComponent],
    providers: [
      { provide: BOT_FINDINGS_GATEWAY, useValue: gateway },
      { provide: TRANSLATION_GATEWAY, useValue: { loadDictionary: async () => ({}) } },
    ],
  });
  const workspace = TestBed.inject(WorkspaceStore);
  workspace.prs.set([{ id: 1, number: 7, repo: 'acme/web', reviews: [] } as unknown as PullRequestItem]);
  workspace.selectedPrId.set(1);
  const fixture = TestBed.createComponent(BotFindingsComponent);
  fixture.detectChanges();
  await fixture.whenStable();
  fixture.detectChanges();
  const el = fixture.nativeElement as HTMLElement;
  return { fixture, el, gateway };
}

const text = (el: Element | null) => (el?.textContent ?? '').replace(/\s+/g, ' ').trim();

describe('BotFindingsComponent', () => {
  it('shows a skeleton while nothing is cached', async () => {
    const { el } = await setup(() => new Promise(() => undefined));
    expect(el.querySelector('[aria-busy="true"]')).not.toBeNull();
    expect(el.querySelectorAll('.pf-bot-skel').length).toBe(3);
    expect(text(el.querySelector('h3'))).toBe('Revisões de bots');
  });

  it('is hidden when the operator switched the module off', async () => {
    const { el } = await setup(async () => ({ enabled: false, findings: [], threadsTotal: 0, truncated: false }));
    expect(el.querySelector('section')).toBeNull();
  });

  it('says so when no bot reviewed the PR', async () => {
    const { el } = await setup(async () => view([]));
    expect(text(el.querySelector('.pf-empty-note'))).toBe('Nenhum bot revisou este PR.');
  });

  it('explains a failure with its code and retries on demand', async () => {
    let calls = 0;
    const { fixture, el, gateway } = await setup(async () => {
      calls++;
      if (calls === 1) throw new ActionError('github_unavailable');
      return view([finding()]);
    });
    const alert = el.querySelector('[role="alert"]');
    expect(text(alert)).toContain('Não foi possível carregar as revisões dos bots.');

    (el.querySelector('.pf-bot-retry') as HTMLButtonElement).click();
    await fixture.whenStable();
    fixture.detectChanges();
    expect(gateway.fetchBotFindings).toHaveBeenCalledTimes(2);
    expect(el.querySelector('[role="alert"]')).toBeNull();
    expect(text(el.querySelector('.pf-bot-summary'))).toBe('Guard the map.');
  });

  it('lists open findings on the reader’s files first and collapses the rest', async () => {
    const { el } = await setup(async () =>
      view([
        finding(),
        finding({ path: 'web/b.ts', owned: false, summary: 'Elsewhere.', url: 'https://github.com/x/2' }),
        finding({ resolved: true, resolvedBy: 'ana', url: 'https://github.com/x/3', summary: 'Done.' }),
        finding({ outdated: true, line: 0, url: 'https://github.com/x/4', summary: 'Old.' }),
      ]),
    );
    const mine = el.querySelector('.pf-bot-mine');
    expect(mine?.querySelectorAll('.pf-bot').length).toBe(1);

    const groups = Array.from(el.querySelectorAll<HTMLDetailsElement>('details.pf-bot-group'));
    expect(groups.map((g) => text(g.querySelector('summary')))).toEqual(['1 em outros arquivos', '2 resolvidos ou desatualizados']);
    expect(groups.every((g) => !g.open)).toBe(true);
    // A <details> does not lay its content out as flex: its rows sit in their own spaced list.
    expect(groups.map((g) => g.querySelectorAll('.pf-bot-list > .pf-bot').length)).toEqual([1, 2]);
    const closed = groups[1];
    expect(text(closed)).toContain('resolvido por @ana');
    expect(text(closed)).toContain('desatualizado');
    expect(text(closed)).toContain('api/a.go'); // an outdated thread has no line
    expect(text(closed)).not.toContain('api/a.go:0');
  });

  it('says nothing is open on the reader’s files when only others are', async () => {
    const { el } = await setup(async () => view([finding({ owned: false })]));
    expect(text(el.querySelector('.pf-bot-mine'))).toBe('Nada aberto nos seus arquivos.');
  });

  it('shows each row’s bot icon, severity, summary, place and replies; expands to the full text and a GitHub link', async () => {
    const { fixture, el } = await setup(async () => view([finding({ replies: 2 })]));
    const row = el.querySelector('.pf-bot') as HTMLElement;
    const avatar = row.querySelector('img.pf-bot-avatar') as HTMLImageElement;
    expect(avatar.getAttribute('src')).toBe('https://avatars.githubusercontent.com/in/347564?v=4');
    expect(avatar.getAttribute('alt')).toBe('Ícone do bot coderabbitai');
    expect(text(row.querySelector('.pf-bot-sev'))).toBe('Alta');
    expect(row.querySelector('.pf-bot-sev')?.classList).toContain('pf-badge-alto');
    expect(text(row.querySelector('.pf-bot-where'))).toBe('api/a.go:12');
    expect(text(row)).toContain('2 respostas');
    expect(row.querySelector('.pf-bot-text')).toBeNull();

    const toggle = row.querySelector('button.pf-bot-head') as HTMLButtonElement;
    expect(toggle.getAttribute('aria-expanded')).toBe('false');
    const chevron = toggle.querySelector('svg.pf-bot-chevron') as SVGElement;
    expect(chevron.getAttribute('aria-hidden')).toBe('true');
    expect(chevron.classList).not.toContain('is-open');
    toggle.click();
    fixture.detectChanges();
    expect(toggle.getAttribute('aria-expanded')).toBe('true');
    expect(chevron.classList).toContain('is-open');
    // The summary is already on the row: the expanded text goes on from there.
    expect(row.querySelector('.pf-bot-text')?.textContent).toBe('The lookup panics when the cache is cold.');
    const link = row.querySelector('a.pf-bot-link') as HTMLAnchorElement;
    expect(link.getAttribute('href')).toBe('https://github.com/acme/web/pull/7#discussion_r1');
    expect(link.getAttribute('target')).toBe('_blank');
    expect(link.getAttribute('rel')).toBe('noopener noreferrer');
  });

  it('expands to the whole text when it is no longer than the summary, or does not start with it', async () => {
    const { fixture, el } = await setup(async () =>
      view([
        finding({ text: 'Guard the map.' }),
        finding({ url: 'https://github.com/x/2', summary: 'A long title cut…', text: 'A long title cut short by the cap.' }),
      ]),
    );
    for (const head of Array.from(el.querySelectorAll<HTMLButtonElement>('button.pf-bot-head'))) head.click();
    fixture.detectChanges();
    expect(Array.from(el.querySelectorAll('.pf-bot-text')).map((t) => t.textContent)).toEqual(['Guard the map.', 'A long title cut short by the cap.']);
  });

  it('falls back to a generic bot glyph without an avatar or when it fails to load', async () => {
    const { fixture, el } = await setup(async () =>
      view([finding({ botAvatarUrl: '' }), finding({ url: 'https://github.com/x/2', severity: 'none' })]),
    );
    const rows = el.querySelectorAll('.pf-bot');
    expect(rows[0].querySelector('img')).toBeNull();
    expect(rows[0].querySelector('svg.pf-bot-glyph')).not.toBeNull();
    expect(rows[1].querySelector('.pf-bot-sev')).toBeNull(); // no severity marked, none shown

    rows[1].querySelector('img')!.dispatchEvent(new Event('error'));
    fixture.detectChanges();
    expect(rows[1].querySelector('img')).toBeNull();
    expect(rows[1].querySelector('svg.pf-bot-glyph')).not.toBeNull();
  });

  it('says when GitHub held back some threads', async () => {
    const { el } = await setup(async () => view([finding()], { threadsTotal: 130, truncated: true }));
    expect(text(el.querySelector('.pf-bot-truncated'))).toBe('Mostrando as primeiras 100 de 130 conversas de revisão.');
  });
});
