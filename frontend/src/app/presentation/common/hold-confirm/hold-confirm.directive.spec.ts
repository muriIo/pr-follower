import { ChangeDetectionStrategy, Component, signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { TRANSLATION_GATEWAY } from '../../../domain/gateways/workspace.gateways';
import { HoldConfirmDirective } from './hold-confirm.directive';

@Component({
  imports: [HoldConfirmDirective],
  template: `
    <div (keydown.escape)="escaped()">
      @if (shown()) {
        <button type="button" appHoldConfirm="merge" [holdMs]="1000" [holdTarget]="target()" [attr.aria-disabled]="off()" (holdConfirmed)="confirmed()">
          Merge
        </button>
      }
    </div>
  `,
  changeDetection: ChangeDetectionStrategy.OnPush,
})
class HostComponent {
  readonly shown = signal(true);
  readonly target = signal(1);
  readonly off = signal<string | null>(null);
  readonly confirmed = vi.fn();
  readonly escaped = vi.fn();
}

describe('HoldConfirmDirective', () => {
  let fixture: ComponentFixture<HostComponent>;
  let host: HostComponent;
  let button: HTMLButtonElement;

  const pointer = (type: string, init: PointerEventInit = {}) => button.dispatchEvent(new PointerEvent(type, { button: 0, bubbles: true, ...init }));
  const key = (type: string, init: KeyboardEventInit) => {
    const event = new KeyboardEvent(type, { bubbles: true, cancelable: true, ...init });
    button.dispatchEvent(event);
    return event;
  };
  const wait = (ms: number) => {
    vi.advanceTimersByTime(ms);
    fixture.detectChanges();
  };

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    TestBed.configureTestingModule({
      imports: [HostComponent],
      providers: [{ provide: TRANSLATION_GATEWAY, useValue: { loadDictionary: async () => ({}) } }],
    });
    fixture = TestBed.createComponent(HostComponent);
    host = fixture.componentInstance;
    fixture.detectChanges();
    button = fixture.nativeElement.querySelector('button');
  });

  afterEach(() => vi.useRealTimers());

  it('confirms once, when let go after the whole hold (WCAG 2.5.2: never on the down-event)', () => {
    pointer('pointerdown');
    wait(999);
    expect(button.classList).toContain('is-holding');
    expect(button.classList).not.toContain('is-ready');
    wait(1);
    expect(button.classList).toContain('is-ready');
    expect(button.getAttribute('data-hold-hint')).toBe('hold.release');
    wait(5000);
    expect(host.confirmed).not.toHaveBeenCalled();

    pointer('pointerup');
    fixture.detectChanges();
    expect(host.confirmed).toHaveBeenCalledTimes(1);
    expect(button.classList).not.toContain('is-holding');
    expect(button.classList).not.toContain('is-ready');
    button.dispatchEvent(new MouseEvent('click', { detail: 1, bubbles: true }));
    wait(5000);
    expect(host.confirmed).toHaveBeenCalledTimes(1);
  });

  it('wears the colour of its action and says how to confirm', () => {
    expect(button.classList).toContain('pf-hold');
    expect(button.getAttribute('data-hold-tone')).toBe('merge');
    expect(button.style.getPropertyValue('--hold-ms')).toBe('1000ms');
    expect(button.getAttribute('aria-description')).toBeTruthy();
  });

  it('a short press does nothing but show the hint for a moment', () => {
    pointer('pointerdown');
    wait(200);
    pointer('pointerup');
    button.dispatchEvent(new MouseEvent('click', { detail: 1, bubbles: true }));
    fixture.detectChanges();
    expect(button.getAttribute('data-hold-hint')).toBeTruthy();
    wait(5000);
    expect(button.getAttribute('data-hold-hint')).toBeNull();
    expect(host.confirmed).not.toHaveBeenCalled();
  });

  it.each(['pointerleave', 'pointercancel', 'blur'])('cancels on %s, even once full', (type) => {
    pointer('pointerdown');
    wait(1500);
    if (type === 'blur') button.dispatchEvent(new FocusEvent('blur'));
    else pointer(type);
    wait(5000);
    pointer('pointerup');
    expect(host.confirmed).not.toHaveBeenCalled();
    expect(button.classList).not.toContain('is-holding');
  });

  it('ignores the other mouse buttons', () => {
    pointer('pointerdown', { button: 2 });
    wait(5000);
    expect(host.confirmed).not.toHaveBeenCalled();
  });

  it.each(['Enter', ' '])('holds with the keyboard (%j), where key repeat neither restarts nor repeats it', (k) => {
    expect(key('keydown', { key: k }).defaultPrevented).toBe(true);
    wait(600);
    key('keydown', { key: k, repeat: true });
    wait(400);
    key('keydown', { key: k, repeat: true });
    wait(5000);
    expect(host.confirmed).not.toHaveBeenCalled();
    expect(key('keyup', { key: k }).defaultPrevented).toBe(true);
    expect(host.confirmed).toHaveBeenCalledTimes(1);
    key('keyup', { key: k });
    expect(host.confirmed).toHaveBeenCalledTimes(1);
  });

  it('letting go of the key cancels', () => {
    key('keydown', { key: 'Enter' });
    wait(500);
    key('keyup', { key: 'Enter' });
    wait(5000);
    expect(host.confirmed).not.toHaveBeenCalled();
  });

  it('Escape cancels the hold and nothing else', () => {
    pointer('pointerdown');
    wait(1500);
    key('keydown', { key: 'Escape' });
    pointer('pointerup');
    expect(host.confirmed).not.toHaveBeenCalled();
    expect(host.escaped).not.toHaveBeenCalled();

    key('keydown', { key: 'Escape' });
    expect(host.escaped).toHaveBeenCalledTimes(1);
  });

  it('assistive technology, which clicks without holding, confirms by activating twice', () => {
    button.click();
    fixture.detectChanges();
    expect(host.confirmed).not.toHaveBeenCalled();
    expect(button.getAttribute('data-hold-hint')).toBeTruthy();
    wait(1000);
    button.click();
    expect(host.confirmed).toHaveBeenCalledTimes(1);

    button.click();
    wait(10000);
    button.click();
    expect(host.confirmed).toHaveBeenCalledTimes(1);
  });

  it('never confirms something else than what was pressed', () => {
    pointer('pointerdown');
    wait(500);
    host.target.set(2);
    fixture.detectChanges();
    wait(5000);
    pointer('pointerup');
    expect(host.confirmed).not.toHaveBeenCalled();
  });

  it('does not confirm while disabled, nor when disabled during the hold', () => {
    pointer('pointerdown');
    wait(500);
    host.off.set('true');
    fixture.detectChanges();
    wait(5000);
    pointer('pointerup');
    pointer('pointerdown');
    wait(5000);
    pointer('pointerup');
    button.click();
    button.click();
    expect(host.confirmed).not.toHaveBeenCalled();
  });

  it('a button that goes away takes its hold with it', () => {
    pointer('pointerdown');
    wait(1500);
    host.shown.set(false);
    fixture.detectChanges();
    pointer('pointerup');
    wait(5000);
    expect(host.confirmed).not.toHaveBeenCalled();
  });
});
