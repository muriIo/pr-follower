import { vi } from 'vitest';

/** Presses a hold-to-confirm button for `ms` and lets go. The default outlasts every hold in the app. */
export function pressAndHold(button: HTMLElement, ms = 3000): void {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
  try {
    button.dispatchEvent(new PointerEvent('pointerdown', { button: 0, bubbles: true }));
    vi.advanceTimersByTime(ms);
    button.dispatchEvent(new PointerEvent('pointerup', { button: 0, bubbles: true }));
    vi.advanceTimersByTime(3000);
  } finally {
    vi.useRealTimers();
  }
}

/** A quick press, as the browser reports it: the pointer events, then the click. */
export function quickPress(button: HTMLElement): void {
  pressAndHold(button, 80);
  button.dispatchEvent(new MouseEvent('click', { detail: 1, bubbles: true }));
}
