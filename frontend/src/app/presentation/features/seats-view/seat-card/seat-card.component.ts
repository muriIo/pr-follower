import {
  ChangeDetectionStrategy,
  Component,
  DestroyRef,
  ElementRef,
  Injector,
  afterNextRender,
  computed,
  inject,
  input,
  output,
  signal,
  viewChild,
} from '@angular/core';
import { SeatCardViewModel } from '../../../../application/stores/workspace.store';
import { TranslatePipe } from '../../../../infrastructure/i18n/json-translation.gateway';
import { CancellableActionComponent } from '../../../common/cancellable-action/cancellable-action.component';
import { HoldConfirmDirective } from '../../../common/hold-confirm/hold-confirm.directive';
import { InViewDirective } from '../../../common/in-view/in-view.directive';
import { ProgressRingComponent } from '../../../common/progress-ring/progress-ring.component';
import { RiskBadgeComponent } from '../../../common/risk-badge/risk-badge.component';
import { StatusDotComponent } from '../../../common/status-dot/status-dot.component';
import { SeatSyncButtonComponent } from '../seat-sync-button/seat-sync-button.component';

/** How long the flip lasts; keep in step with the `.6s` of the seat flip rules in styles.css. */
const FLIP_MS = 600;

/**
 * One repository seat. It has two faces: the PR face (default) and the readiness face, whose body
 * the parent projects into the `[readinessFace]` slot. The card owns only the flip: the state is per
 * card and per session (it resets on reload, on purpose), and the back face has the front's size so
 * the grid never moves.
 *
 * For the parent that wires the face body: `flipped()` says which face shows and `animate()` is true
 * only while the readiness face is showing, on screen, in a visible tab, so bind it to the body's
 * `animate` input: `<app-seat-card #card><app-readiness-face readinessFace [animate]="card.animate()" />`.
 */
@Component({
  selector: 'app-seat-card',
  standalone: true,
  imports: [
    StatusDotComponent,
    RiskBadgeComponent,
    CancellableActionComponent,
    HoldConfirmDirective,
    ProgressRingComponent,
    SeatSyncButtonComponent,
    TranslatePipe,
  ],
  hostDirectives: [InViewDirective],
  host: { '[class.is-lifted]': 'flipping()' },
  templateUrl: './seat-card.component.html',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class SeatCardComponent {
  readonly seat = input.required<SeatCardViewModel>();
  readonly openRadar = output<void>();
  /** The user wants to restore the GitHub App's access to this repository. */
  readonly fixAccess = output<void>();

  private readonly inView = inject(InViewDirective);
  private readonly injector = inject(Injector);
  private readonly frontHeading = viewChild<ElementRef<HTMLElement>>('frontHeading');
  private readonly backHeading = viewChild<ElementRef<HTMLElement>>('backHeading');
  private flipTimer: ReturnType<typeof setTimeout> | undefined;

  /** True while the readiness face shows. */
  readonly flipped = signal(false);
  /** True during the flip itself: the card lifts above its neighbours and its edge darkens. */
  protected readonly flipping = signal(false);
  /** The card is on screen in a visible tab: only then does a flip play, a ring fill or a pulse run. */
  protected readonly onScreen = this.inView.active;
  /** The readiness face is showing and seen: what the face body's `animate` input should follow. */
  readonly animate = computed(() => this.flipped() && this.inView.active());

  constructor() {
    inject(DestroyRef).onDestroy(() => clearTimeout(this.flipTimer));
  }

  protected flip(): void {
    const next = !this.flipped();
    this.flipped.set(next);
    if (this.inView.active()) {
      this.flipping.set(true);
      clearTimeout(this.flipTimer);
      this.flipTimer = setTimeout(() => this.flipping.set(false), FLIP_MS);
    }
    // The face that appears is still `inert` until this change is rendered, so focus after it.
    afterNextRender(
      () =>
        (next ? this.backHeading() : this.frontHeading())?.nativeElement.focus({
          preventScroll: true,
        }),
      { injector: this.injector },
    );
  }

  protected onEscape(): void {
    if (this.flipped()) this.flip();
  }
}
