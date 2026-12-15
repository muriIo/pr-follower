import { ChangeDetectionStrategy, Component, input, output } from '@angular/core';
import { TranslatePipe } from '../../../../infrastructure/i18n/json-translation.gateway';

/** The seat card's own sync: its arrows turn while the sync runs, and a second click does nothing. */
@Component({
  selector: 'app-seat-sync-button',
  standalone: true,
  imports: [TranslatePipe],
  templateUrl: './seat-sync-button.component.html',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class SeatSyncButtonComponent {
  readonly running = input(false);
  readonly sync = output<void>();

  protected onClick(): void {
    if (!this.running()) {
      this.sync.emit();
    }
  }
}
