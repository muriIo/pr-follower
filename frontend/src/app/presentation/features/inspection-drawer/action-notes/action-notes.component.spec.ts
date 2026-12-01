import { TestBed } from '@angular/core/testing';
import { describe, expect, it } from 'vitest';
import { TRANSLATION_GATEWAY } from '../../../../domain/gateways/workspace.gateways';
import { ActionNotesComponent, ActionNotesViewModel } from './action-notes.component';

const notes = (over: Partial<ActionNotesViewModel> = {}): ActionNotesViewModel => ({
  blocked: false,
  blockedCls: 'pf-blocked',
  blockedText: '',
  mergeNote: '',
  ownNote: '',
  showSkipCiWait: false,
  skipCiWaitLabel: 'Liberar ações sem esperar o CI',
  skipCiWaitTip: 'Use se o CI estiver fora do ar.',
  ...over,
});

function render(vm: ActionNotesViewModel) {
  TestBed.configureTestingModule({
    imports: [ActionNotesComponent],
    providers: [{ provide: TRANSLATION_GATEWAY, useValue: { loadDictionary: async () => ({}) } }],
  });
  const fixture = TestBed.createComponent(ActionNotesComponent);
  fixture.componentRef.setInput('notes', vm);
  let skipped = 0;
  fixture.componentInstance.skipCiWait.subscribe(() => skipped++);
  fixture.detectChanges();
  return { el: fixture.nativeElement as HTMLElement, skipped: () => skipped };
}

describe('ActionNotesComponent', () => {
  it('says why the actions are blocked and what else the user should know', () => {
    const { el } = render(notes({ blocked: true, blockedText: 'Há checks em andamento', ownNote: 'O PR é seu' }));
    expect(el.querySelector('.pf-blocked')!.textContent).toContain('Há checks em andamento');
    expect(el.textContent).toContain('O PR é seu');
    expect(el.querySelector('button')).toBeNull();
  });

  it('offers to act without waiting for a CI that has not started, and tells when it is chosen', () => {
    const { el, skipped } = render(notes({ blocked: true, blockedText: 'O CI ainda não começou', showSkipCiWait: true }));
    const button = el.querySelector('button')!;
    expect(button.textContent).toContain('Liberar ações sem esperar o CI');
    expect(button.getAttribute('title')).toBe('Use se o CI estiver fora do ar.');

    button.click();
    expect(skipped()).toBe(1);
  });

  it('shows the merge note when nothing blocks', () => {
    const { el } = render(notes({ mergeNote: 'Ações liberadas sem esperar o CI' }));
    expect(el.querySelector('.pf-note')!.textContent).toContain('Ações liberadas sem esperar o CI');
  });
});
