import { ChangeDetectionStrategy, Component, ElementRef, effect, inject, viewChild } from '@angular/core';
import { ConfirmDialogStore } from '../../../application/stores/confirm-dialog.store';
import { TranslatePipe } from '../../../infrastructure/i18n/json-translation.gateway';

/**
 * Asks the question of `ConfirmDialogStore` in a modal `<dialog>`: the page behind is inert, Escape or
 * a click outside declines, and focus starts on "Cancelar" so no key press confirms by default.
 * Rendered once, by the shell.
 */
@Component({
  selector: 'app-confirm-dialog',
  standalone: true,
  imports: [TranslatePipe],
  templateUrl: './confirm-dialog.component.html',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class ConfirmDialogComponent {
  protected readonly store = inject(ConfirmDialogStore);
  protected readonly request = this.store.request;
  private readonly dialog = viewChild.required<ElementRef<HTMLDialogElement>>('dialog');
  private readonly cancel = viewChild<ElementRef<HTMLButtonElement>>('cancel');

  constructor() {
    effect(() => {
      const open = this.request() !== null;
      const dialog = this.dialog().nativeElement;
      if (open && !dialog.open) {
        dialog.showModal();
      } else if (!open && dialog.open) {
        dialog.close();
      }
      if (open) this.cancel()?.nativeElement.focus();
    });
  }

  /** The backdrop belongs to the dialog element; the box inside it does not. */
  protected onDialogClick(event: MouseEvent): void {
    if (event.target === this.dialog().nativeElement) this.store.answer(false);
  }
}
