import { DestroyRef, Directive, ElementRef, computed, effect, inject, input, output, signal, untracked } from '@angular/core';
import { LocaleStore } from '../../../application/stores/locale.store';

/** What the action means; each tone has its colour in styles.css (`[data-hold-tone]`). */
export type HoldTone = 'approve' | 'merge';

/** How long "hold" stays on the button after a press that was too short. */
const HINT_MS = 1400;
/** How long a first activation by assistive technology waits for the second one. */
const ARMED_MS = 5000;

/**
 * Press and hold to confirm, for the frequent one-PR actions that GitHub cannot undo (approve, merge);
 * rarer or bulk actions ask in `ConfirmDialogStore` instead. The button fills with the colour of its
 * action for `holdMs`, then says "Solte": the action runs when it is let go (WCAG 2.5.2, never on the
 * down-event). Letting go early, leaving the button, losing focus or Escape cancels, and nothing was
 * sent. Enter and Space hold too. Screen readers and switch devices click without holding, so for
 * them two activations in a row confirm.
 *
 * Listen to `holdConfirmed` instead of `click`.
 */
@Directive({
  selector: 'button[appHoldConfirm]',
  standalone: true,
  exportAs: 'appHoldConfirm',
  host: {
    class: 'pf-hold',
    '[class.is-holding]': 'holding()',
    '[class.is-ready]': 'ready()',
    '[style.--hold-ms]': 'holdMs() + "ms"',
    '[attr.data-hold-tone]': 'appHoldConfirm()',
    '[attr.data-hold-hint]': 'hintText()',
    '[attr.aria-description]': 'description()',
    '(pointerdown)': 'onPointerDown($event)',
    '(pointerup)': 'release()',
    '(pointerleave)': 'cancel()',
    '(pointercancel)': 'cancel()',
    '(blur)': 'cancel()',
    '(contextmenu)': 'onContextMenu($event)',
    '(keydown)': 'onKeyDown($event)',
    '(keyup)': 'onKeyUp($event)',
    '(click)': 'onClick($event)',
  },
})
export class HoldConfirmDirective {
  private readonly host = inject<ElementRef<HTMLButtonElement>>(ElementRef).nativeElement;
  private readonly locale = inject(LocaleStore);

  readonly appHoldConfirm = input.required<HoldTone>();
  readonly holdMs = input(900);
  /** What the action applies to. If it changes during a hold, the hold is cancelled. */
  readonly holdTarget = input<unknown>();
  readonly holdConfirmed = output<void>();

  private readonly _holding = signal(false);
  /** True while the button is being held. */
  readonly holding = this._holding.asReadonly();

  private readonly _ready = signal(false);
  /** True once held long enough: letting go now confirms. */
  readonly ready = this._ready.asReadonly();

  private readonly hint = signal<'hold' | 'again' | null>(null);
  protected readonly hintText = computed(() => {
    const hint = this.ready() ? 'release' : this.hint();
    return hint ? this.locale.translate(`hold.${hint}`) : null;
  });
  protected readonly description = computed(() => this.locale.translate('hold.description'));

  private holdTimer?: ReturnType<typeof setTimeout>;
  private hintTimer?: ReturnType<typeof setTimeout>;

  constructor() {
    effect(() => {
      this.holdTarget();
      untracked(() => this.reset());
    });
    inject(DestroyRef).onDestroy(() => {
      clearTimeout(this.holdTimer);
      clearTimeout(this.hintTimer);
    });
  }

  protected onPointerDown(event: PointerEvent): void {
    if (event.button === 0) this.start();
  }

  /** A long press on a touch screen opens the context menu, which would end the hold. */
  protected onContextMenu(event: Event): void {
    if (this.holding()) event.preventDefault();
  }

  protected onKeyDown(event: KeyboardEvent): void {
    if (event.key === 'Escape' && this.holding()) {
      event.stopPropagation(); // Escape also closes the drawer: here it only gives up the hold.
      this.cancel();
    } else if (isActivationKey(event)) {
      event.preventDefault(); // no click from the key
      if (!event.repeat) this.start();
    }
  }

  protected onKeyUp(event: KeyboardEvent): void {
    if (!isActivationKey(event)) return;
    event.preventDefault();
    this.release();
  }

  /** Only a click no pointer made (`detail` 0) counts: it comes from assistive technology. */
  protected onClick(event: MouseEvent): void {
    if (event.detail !== 0 || this.disabled()) return;
    if (this.hint() === 'again') {
      this.reset();
      this.holdConfirmed.emit();
    } else {
      this.showHint('again', ARMED_MS);
    }
  }

  protected release(): void {
    if (!this.holding()) return;
    const ready = this.ready();
    this.cancel();
    if (this.disabled()) return;
    if (ready) this.holdConfirmed.emit();
    else this.showHint('hold', HINT_MS);
  }

  protected cancel(): void {
    clearTimeout(this.holdTimer);
    this._holding.set(false);
    this._ready.set(false);
  }

  private start(): void {
    if (this.disabled()) return;
    this.reset();
    this._holding.set(true);
    this.holdTimer = setTimeout(() => this._ready.set(true), this.holdMs());
  }

  private reset(): void {
    this.cancel();
    clearTimeout(this.hintTimer);
    this.hint.set(null);
  }

  private showHint(hint: 'hold' | 'again', ms: number): void {
    clearTimeout(this.hintTimer);
    this.hint.set(hint);
    this.hintTimer = setTimeout(() => this.hint.set(null), ms);
  }

  private disabled(): boolean {
    return this.host.disabled || this.host.getAttribute('aria-disabled') === 'true';
  }
}

function isActivationKey(event: KeyboardEvent): boolean {
  return event.key === 'Enter' || event.key === ' ';
}
