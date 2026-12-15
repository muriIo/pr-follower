import { TestBed } from '@angular/core/testing';
import { describe, expect, it, vi } from 'vitest';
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
  return { el: fixture.nativeElement as HTMLElement, regenerate };
}

describe('BriefFooterComponent', () => {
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
