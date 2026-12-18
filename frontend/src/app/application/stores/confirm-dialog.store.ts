import { Injectable, signal } from '@angular/core';

/** What the action means, which is also the colour of its button (styles.css `[data-confirm-tone]`). */
export type ConfirmTone = 'approve' | 'merge' | 'sync' | 'danger';

/** One question, already in the user's language. */
export interface ConfirmRequest {
  readonly tone: ConfirmTone;
  /** The question, naming the action and what it acts on. */
  readonly title: string;
  /** What will happen, specifically. */
  readonly body: string;
  /** What exactly it acts on (PRs of a batch), when more than the title can name. */
  readonly items?: readonly string[];
  /** The confirm button: the action itself ("Mesclar 3"), never "Sim" or "OK". */
  readonly confirm: string;
}

/**
 * The confirmation dialog for the rare, bulk or far-reaching actions (docs/roadmap.md §6): one
 * question at a time, shown by `app-confirm-dialog` in the shell. Frequent one-PR actions use the
 * press and hold of `appHoldConfirm` instead, so the dialog stays rare enough to be read.
 */
@Injectable({ providedIn: 'root' })
export class ConfirmDialogStore {
  private readonly current = signal<ConfirmRequest | null>(null);
  /** The question on screen, or null. */
  readonly request = this.current.asReadonly();
  private resolve: ((confirmed: boolean) => void) | null = null;

  /** Shows the question; true only if the user chose the action. A newer question declines this one. */
  ask(request: ConfirmRequest): Promise<boolean> {
    this.answer(false);
    this.current.set(request);
    return new Promise<boolean>((resolve) => (this.resolve = resolve));
  }

  answer(confirmed: boolean): void {
    const resolve = this.resolve;
    this.resolve = null;
    this.current.set(null);
    resolve?.(confirmed);
  }
}
