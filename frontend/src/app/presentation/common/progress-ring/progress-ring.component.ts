import { ChangeDetectionStrategy, Component, computed, input } from '@angular/core';

export type ProgressRingState = 'checking' | 'progress' | 'complete' | 'failed';

/**
 * A small SVG ring that shows how much of a checklist is done. Colours are neutral on purpose:
 * a repository missing review aids is a nudge, never an alarm, so the ring is never red.
 * The fill animates (and the checking pulse runs) only while `animate` is true, so a ring that is
 * off-screen or on a hidden face jumps to its final state and burns no frames.
 */
@Component({
  selector: 'app-progress-ring',
  standalone: true,
  templateUrl: './progress-ring.component.html',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class ProgressRingComponent {
  readonly done = input(0);
  readonly total = input(0);
  readonly size = input(18);
  readonly state = input<ProgressRingState>('progress');
  readonly animate = input(false);

  /** Circumference of the r=10 circle drawn in the 24-unit viewBox. */
  protected readonly circumference = 2 * Math.PI * 10;

  /** Share of the ring filled; a complete ring is full whatever the counts say. */
  protected readonly fraction = computed(() => {
    if (this.state() === 'complete') return 1;
    const total = this.total();
    return total > 0 ? Math.min(1, Math.max(0, this.done() / total)) : 0;
  });

  protected readonly offset = computed(() => this.circumference * (1 - this.fraction()));
}
