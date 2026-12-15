import { TestBed } from '@angular/core/testing';
import { describe, expect, it } from 'vitest';
import { TRANSLATION_GATEWAY } from '../../../../domain/gateways/workspace.gateways';
import { BriefBody } from '../../../../domain/models/brief.models';
import { BriefGroupsComponent } from './brief-groups.component';

const EMPTY: BriefBody = { summary: [], yourFiles: [], risks: [], openThreads: [], ruleChecks: [], questions: [], plain: '' };

function render(body: BriefBody): HTMLElement {
  TestBed.configureTestingModule({ imports: [BriefGroupsComponent], providers: [{ provide: TRANSLATION_GATEWAY, useValue: { loadDictionary: async () => ({}) } }] });
  const fixture = TestBed.createComponent(BriefGroupsComponent);
  fixture.componentRef.setInput('body', body);
  fixture.detectChanges();
  return fixture.nativeElement as HTMLElement;
}

describe('BriefGroupsComponent', () => {
  it('lists every non-empty group in the reading order', () => {
    const el = render({ ...EMPTY, summary: ['S.'], questions: ['Q?'], risks: ['R.'], ruleChecks: ['C.'] });
    expect([...el.querySelectorAll('[data-group] h4')].map((h) => h.textContent?.trim())).toEqual(['Riscos', 'Regras do repositório', 'Perguntas para o autor']);
    expect(el.querySelector('[data-summary]')?.textContent?.trim()).toBe('S.');
  });

  it('says so when the model gave nothing', () => {
    expect(render(EMPTY).textContent).toContain('O modelo não trouxe nada para mostrar.');
  });
});
