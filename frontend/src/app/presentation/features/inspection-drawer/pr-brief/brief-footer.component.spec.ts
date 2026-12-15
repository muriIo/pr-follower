import { TestBed } from '@angular/core/testing';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { LocaleStore } from '../../../../application/stores/locale.store';
import { TRANSLATION_GATEWAY } from '../../../../domain/gateways/workspace.gateways';
import { PrBrief } from '../../../../domain/models/brief.models';
import { BriefFooterComponent } from './brief-footer.component';

const BRIEF: PrBrief = {
  status: 'ready',
  body: { summary: [], yourFiles: [], risks: [], openThreads: [], ruleChecks: [], questions: [], plain: '' },
  headSha: 'abcdef1234',
  stale: false,
  provider: 'anthropic',
  model: 'claude-sonnet-5-5',
  host: 'api.anthropic.com',
  inputBytes: 1,
  trimmed: false,
  createdBy: 'octocat',
  createdAt: '2026-12-14T10:00:00Z',
  errorCode: '',
};

function render(brief: PrBrief, canGenerate = true) {
  TestBed.configureTestingModule({ imports: [BriefFooterComponent], providers: [{ provide: TRANSLATION_GATEWAY, useValue: { loadDictionary: async () => ({}) } }] });
  const fixture = TestBed.createComponent(BriefFooterComponent);
  fixture.componentRef.setInput('brief', brief);
  fixture.componentRef.setInput('canGenerate', canGenerate);
  const regenerate = vi.fn();
  fixture.componentInstance.regenerate.subscribe(regenerate);
  fixture.detectChanges();
  return { el: fixture.nativeElement as HTMLElement, regenerate, locale: TestBed.inject(LocaleStore), detectChanges: () => fixture.detectChanges() };
}

describe('BriefFooterComponent', () => {
  afterEach(() => vi.useRealTimers());

  // Local times, so the day is the reader's whatever the machine's time zone.
  it.each([
    ['today', new Date(2026, 11, 15, 13, 51), 'Feito para abcdef1 às 13:51 por @octocat'],
    ['yesterday, hours ago', new Date(2026, 11, 14, 23, 50), 'Feito para abcdef1 em 14 de dez. às 23:50 por @octocat'],
    ['a previous year', new Date(2025, 11, 15, 13, 51), 'Feito para abcdef1 em 15 de dez. de 2025 às 13:51 por @octocat'],
  ])('says when it was made: %s', (_name, made, text) => {
    vi.useFakeTimers({ toFake: ['Date'], now: new Date(2026, 11, 15, 18, 0) });
    const { el } = render({ ...BRIEF, createdAt: made.toISOString() });
    expect(el.textContent).toContain(text);
    const title = el.querySelector('.pf-brief-meta')?.getAttribute('title') ?? '';
    expect(title).toContain(String(made.getFullYear()));
    expect(title).toContain(made.getHours() + ':');
  });

  it('writes the date in the panel’s language', () => {
    vi.useFakeTimers({ toFake: ['Date'], now: new Date(2026, 11, 15, 18, 0) });
    const { el, locale, detectChanges } = render({ ...BRIEF, createdAt: new Date(2026, 11, 12, 13, 51).toISOString() });
    locale.locale.set('en-US');
    detectChanges();
    expect(el.textContent).toContain('Dec 12');
    expect(el.textContent).not.toContain('de dez');
  });

  it('names the commit, author, provider and model, and regenerates', () => {
    const { el, regenerate } = render(BRIEF);
    expect(el.textContent).toContain('abcdef1');
    expect(el.textContent).toContain('@octocat');
    expect(el.textContent).toContain('Por Anthropic (claude-sonnet-5-5, api.anthropic.com)');
    expect(el.textContent).not.toContain('desatualizado');
    el.querySelector('button')!.click();
    expect(regenerate).toHaveBeenCalled();
  });

  it('does not say a self-hosted brief went to OpenAI', () => {
    const { el } = render({ ...BRIEF, provider: 'openai', model: 'qwen3.5:9b', host: 'ollama' });
    expect(el.textContent).toContain('Por uma API compatível com OpenAI (qwen3.5:9b, ollama)');
  });

  it('leaves the host out of a brief made before it was recorded', () => {
    const { el } = render({ ...BRIEF, host: '' });
    expect(el.textContent).toContain('Por Anthropic (claude-sonnet-5-5)');
  });

  it('marks stale and trimmed briefs, and hides "Gerar de novo" when briefs cannot be made', () => {
    const { el } = render({ ...BRIEF, stale: true, trimmed: true }, false);
    expect(el.textContent).toContain('desatualizado');
    expect(el.textContent).toContain('trecho cortado');
    expect(el.querySelector('button')).toBeNull();
    expect(el.querySelector('a[data-provider-request]')).not.toBeNull();
  });
});
