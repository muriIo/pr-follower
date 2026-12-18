import { TestBed } from '@angular/core/testing';
import { describe, expect, it } from 'vitest';
import { ConfirmDialogStore } from '../../../application/stores/confirm-dialog.store';
import { TRANSLATION_GATEWAY } from '../../../domain/gateways/workspace.gateways';
import { ConfirmDialogComponent } from './confirm-dialog.component';
import '../../../testing/dialog-polyfill';
// @ts-expect-error: the Angular builder reads the file as text; TypeScript has no type for it.
import globalStyles from '../../../../styles.css' with { loader: 'text' };

function render() {
  TestBed.configureTestingModule({
    imports: [ConfirmDialogComponent],
    providers: [{ provide: TRANSLATION_GATEWAY, useValue: { loadDictionary: async () => ({}) } }],
  });
  const store = TestBed.inject(ConfirmDialogStore);
  const fixture = TestBed.createComponent(ConfirmDialogComponent);
  document.body.append(fixture.nativeElement);
  fixture.detectChanges();
  const el = fixture.nativeElement as HTMLElement;
  const ask = () => {
    const answer = store.ask({
      tone: 'merge',
      title: 'Mesclar 2 PRs via squash?',
      body: 'Cada PR vira um commit na branch padrão.',
      items: ['acme/web#143 bump prettier', 'acme/web#144 bump eslint'],
      confirm: 'Mesclar 2',
    });
    fixture.detectChanges();
    return answer;
  };
  return { store, fixture, el, ask, dialog: () => el.querySelector('dialog') };
}

describe('ConfirmDialogComponent', () => {
  it('is closed until something asks', () => {
    const { dialog } = render();
    expect(dialog()?.open ?? false).toBe(false);
  });

  it('says what will happen, on what, and names the action on its button, in the action’s colour', async () => {
    const { el, dialog, ask } = render();
    void ask();
    expect(dialog()!.open).toBe(true);
    expect(dialog()!.getAttribute('data-confirm-tone')).toBe('merge');
    expect(el.querySelector('h2')!.textContent).toContain('Mesclar 2 PRs via squash?');
    expect(dialog()!.getAttribute('aria-labelledby')).toBe(el.querySelector('h2')!.id);
    expect(el.textContent).toContain('Cada PR vira um commit');
    expect([...el.querySelectorAll('li')].map((li) => li.textContent?.trim())).toEqual(['acme/web#143 bump prettier', 'acme/web#144 bump eslint']);
    expect(el.querySelector('[data-confirm]')!.textContent?.trim()).toBe('Mesclar 2');
  });

  it('shows every PR of a long batch in full: the list scrolls, nothing is cut with an ellipsis', () => {
    const { el, ask } = render();
    void ask();
    const style = document.createElement('style');
    style.textContent = globalStyles as string;
    document.head.append(style);
    try {
      const list = getComputedStyle(el.querySelector('.pf-confirm-items')!);
      expect(list.overflowX).toBe('auto');
      expect(list.overflowY).toBe('auto');
      const item = getComputedStyle(el.querySelector('.pf-confirm-items li')!);
      expect(item.textOverflow).not.toBe('ellipsis');
      expect(item.overflow).not.toBe('hidden');
    } finally {
      style.remove();
    }
  });

  it('starts on Cancelar, never on the action', () => {
    const { el, ask, fixture } = render();
    void ask();
    fixture.detectChanges();
    expect(document.activeElement).toBe(el.querySelector('[data-cancel]'));
  });

  it('confirms only with the action button', async () => {
    const { el, ask, dialog, fixture } = render();
    const answer = ask();
    el.querySelector<HTMLButtonElement>('[data-confirm]')!.click();
    fixture.detectChanges();
    await expect(answer).resolves.toBe(true);
    expect(dialog()!.open).toBe(false);
  });

  it('declines with Cancelar, with Escape and with a click outside it', async () => {
    const { el, ask, dialog, fixture } = render();
    let answer = ask();
    el.querySelector<HTMLButtonElement>('[data-cancel]')!.click();
    fixture.detectChanges();
    await expect(answer).resolves.toBe(false);

    answer = ask();
    dialog()!.dispatchEvent(new Event('cancel', { cancelable: true }));
    fixture.detectChanges();
    await expect(answer).resolves.toBe(false);
    expect(dialog()!.open).toBe(false);

    answer = ask();
    dialog()!.dispatchEvent(new MouseEvent('click', { bubbles: true })); // the backdrop is the dialog itself
    fixture.detectChanges();
    await expect(answer).resolves.toBe(false);
  });

  it('a click inside the box is not a click outside it', async () => {
    const { el, ask, store } = render();
    void ask();
    el.querySelector<HTMLElement>('h2')!.click();
    expect(store.request()).not.toBeNull();
  });
});
