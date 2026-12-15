import { signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { describe, expect, it, vi } from 'vitest';
import { BriefDrawerState, BriefStore } from '../../../../application/stores/brief.store';
import { TRANSLATION_GATEWAY } from '../../../../domain/gateways/workspace.gateways';
import { toActionErrorCode } from '../../../../domain/models/action-error.models';
import { BriefProviderStatus, PrBrief, PrBriefView } from '../../../../domain/models/brief.models';
import { PrBriefComponent } from './pr-brief.component';

const READY: BriefProviderStatus = { state: 'ready', provider: 'anthropic', model: 'claude-sonnet-5-5', host: 'api.anthropic.com', checkedAt: '', problems: [] };

function brief(over: Partial<PrBrief> = {}): PrBrief {
  return {
    status: 'ready',
    body: { summary: ['Cart totals change.'], yourFiles: ['src/cart.ts rounds now.'], risks: [], openThreads: ['Ana asked about tax.'], ruleChecks: [], questions: ['Why round?'], plain: '' },
    headSha: 'abcdef1234',
    stale: false,
    provider: 'anthropic',
    model: 'claude-sonnet-5-5',
    host: 'api.anthropic.com',
    inputBytes: 10,
    trimmed: false,
    createdBy: 'octocat',
    createdAt: '2026-12-14T10:00:00Z',
    errorCode: '',
    ...over,
  };
}

function view(b: PrBrief | null, over: Partial<PrBriefView> = {}): PrBriefView {
  return { enabled: true, repositoryDisabled: false, disabledBy: '', brief: b, ...over };
}

function render(state: BriefDrawerState | null, provider: BriefProviderStatus | null = READY) {
  const store = { state: signal(state), provider: signal(provider), generate: vi.fn(), cancel: vi.fn(), retry: vi.fn() };
  TestBed.configureTestingModule({
    imports: [PrBriefComponent],
    providers: [
      { provide: BriefStore, useValue: store },
      { provide: TRANSLATION_GATEWAY, useValue: { loadDictionary: async () => ({}) } },
    ],
  });
  const fixture = TestBed.createComponent(PrBriefComponent);
  fixture.detectChanges();
  const el = fixture.nativeElement as HTMLElement;
  const button = (label: string) => [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === label);
  return { store, el, button };
}

describe('PrBriefComponent', () => {
  it('says what is sent and where before the first brief, and generates on click', () => {
    const { el, store, button } = render({ prId: 1, status: 'ready', view: view(null), failure: null });
    expect(el.textContent).toContain('Resumo');
    expect(el.textContent).toContain('para Anthropic (claude-sonnet-5-5, api.anthropic.com)');
    button('Gerar resumo')!.click();
    expect(store.generate).toHaveBeenCalledWith(false);
  });

  it('shows a skeleton with "Cancelar" while generating', () => {
    const { el, store, button } = render({ prId: 1, status: 'generating', view: view(null), failure: null });
    expect(el.querySelector('[aria-busy="true"]')).not.toBeNull();
    button('Cancelar')!.click();
    expect(store.cancel).toHaveBeenCalled();
  });

  it('shows the summary first, then the non-empty groups in order, labelled as AI', () => {
    const { el } = render({ prId: 1, status: 'ready', view: view(brief()), failure: null });
    expect(el.textContent).toContain('Gerado por IA — confira antes de decidir');
    expect(el.querySelector('[data-summary]')?.textContent).toContain('Cart totals change.');
    const titles = [...el.querySelectorAll('[data-group] h4')].map((h) => h.textContent?.trim());
    expect(titles).toEqual(['Seus arquivos', 'Pendências na conversa', 'Perguntas para o autor']);
  });

  it('marks a stale and trimmed brief and regenerates with replace', () => {
    const { el, store, button } = render({ prId: 1, status: 'ready', view: view(brief({ stale: true, trimmed: true })), failure: null });
    expect(el.textContent).toContain('desatualizado');
    expect(el.textContent).toContain('trecho cortado');
    expect(el.textContent).toContain('abcdef1');
    button('Gerar de novo')!.click();
    expect(store.generate).toHaveBeenCalledWith(true);
    const link = el.querySelector<HTMLAnchorElement>('a[data-provider-request]');
    expect(link?.href).toBe('https://github.com/muriIo/pr-follower/issues/new?template=provider-request.yml');
    expect(link?.rel).toContain('noopener');
  });

  it('shows a plain answer as text, never as markup', () => {
    const { el } = render({ prId: 1, status: 'ready', view: view(brief({ body: { summary: [], yourFiles: [], risks: [], openThreads: [], ruleChecks: [], questions: [], plain: '<b>hi</b>' } })), failure: null });
    expect(el.querySelector('[data-plain]')?.textContent).toBe('<b>hi</b>');
    expect(el.querySelector('b')).toBeNull();
  });

  it('shows a refusal with "Tentar de novo"', () => {
    const { el, store, button } = render({ prId: 1, status: 'error', view: view(null), failure: { code: 'brief_daily_limit', detail: '', time: '' } });
    expect(el.querySelector('[role="alert"]')?.textContent).toContain('limite de resumos por dia');
    button('Tentar de novo')!.click();
    expect(store.retry).toHaveBeenCalled();
  });

  it('says a brief of a cut prompt was discarded and what to change', () => {
    const { el } = render({ prId: 1, status: 'error', view: view(null), failure: { code: 'brief_prompt_cut', detail: '', time: '' } });
    expect(el.querySelector('[role="alert"]')?.textContent).toContain('BRIEF_MAX_INPUT_BYTES');
  });

  it('says the provider is busy, and when to come back only if it said so', () => {
    const alert = (time: string) => {
      TestBed.resetTestingModule();
      const { el } = render({ prId: 1, status: 'error', view: view(null), failure: { code: toActionErrorCode('brief_provider_busy'), detail: '', time } });
      return el.querySelector('[role="alert"]')?.textContent;
    };
    expect(alert('')).toContain('tente de novo em alguns minutos');
    expect(alert('18:26')).toContain('tente de novo às 18:26');
  });

  it('says the provider account has no credits and who can fix it', () => {
    const { el } = render({ prId: 1, status: 'error', view: view(null), failure: { code: toActionErrorCode('brief_no_credits'), detail: '', time: '' } });
    expect(el.querySelector('[role="alert"]')?.textContent).toContain('sem créditos');
  });

  it('says why briefs are unavailable when the provider is not ready', () => {
    const { el, button } = render({ prId: 1, status: 'ready', view: view(null), failure: null }, { ...READY, state: 'key_refused', problems: ['key_refused'] });
    expect(el.textContent).toContain('Resumo indisponível');
    expect(el.textContent).toContain('BRIEF_API_KEY');
    expect(button('Gerar resumo')).toBeUndefined();
  });

  it('names the missing setting of an OpenAI-compatible provider', () => {
    for (const [code, variable] of [['model_missing', 'BRIEF_MODEL'], ['base_url_missing', 'BRIEF_BASE_URL']]) {
      TestBed.resetTestingModule();
      const { el } = render({ prId: 1, status: 'ready', view: view(null), failure: null }, { ...READY, state: 'misconfigured', problems: [code] });
      expect(el.textContent).toContain(variable);
    }
  });

  it('says a provider with one address takes no BRIEF_BASE_URL', () => {
    const { el } = render({ prId: 1, status: 'ready', view: view(null), failure: null }, { ...READY, provider: 'opencode', state: 'misconfigured', problems: ['base_url_not_used'] });
    expect(el.textContent).toContain('remover BRIEF_BASE_URL');
  });

  it('says the team turned briefs off in this repository', () => {
    const { el, button } = render({ prId: 1, status: 'ready', view: view(null, { repositoryDisabled: true, disabledBy: 'ana' }), failure: null });
    expect(el.textContent).toContain('A equipe desligou os resumos por IA neste repositório (por @ana).');
    expect(button('Gerar resumo')).toBeUndefined();
  });

  it('renders nothing when briefs are off or the drawer is closed', () => {
    expect(render(null).el.querySelector('section')).toBeNull();
    TestBed.resetTestingModule();
    expect(render({ prId: 1, status: 'ready', view: view(null, { enabled: false }), failure: null }).el.querySelector('section')).toBeNull();
  });
});
