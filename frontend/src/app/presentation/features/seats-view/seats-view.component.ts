import { ChangeDetectionStrategy, Component, inject } from '@angular/core';
import { ConfirmDialogStore } from '../../../application/stores/confirm-dialog.store';
import { LocaleStore } from '../../../application/stores/locale.store';
import { WorkspaceStore } from '../../../application/stores/workspace.store';
import { TranslatePipe } from '../../../infrastructure/i18n/json-translation.gateway';
import { CancellableActionComponent } from '../../common/cancellable-action/cancellable-action.component';
import { PageHeaderComponent } from '../../common/page-header/page-header.component';
import { LoadErrorComponent } from '../../common/load-error/load-error.component';
import { ReadinessFaceComponent } from './readiness-face/readiness-face.component';
import { SeatCardComponent } from './seat-card/seat-card.component';

@Component({
  selector: 'app-seats-view',
  standalone: true,
  imports: [PageHeaderComponent, CancellableActionComponent, SeatCardComponent, ReadinessFaceComponent, LoadErrorComponent, TranslatePipe],
  templateUrl: './seats-view.component.html',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class SeatsViewComponent {
  readonly store = inject(WorkspaceStore);
  private readonly confirm = inject(ConfirmDialogStore);
  private readonly locale = inject(LocaleStore);

  /** Syncing every repository is long and spends GitHub's rate limit: it asks first. */
  async confirmSync(): Promise<void> {
    const count = this.store.repos().length;
    const yes = await this.confirm.ask({
      tone: 'sync',
      title: this.locale.translate('confirm.sync.title'),
      body: this.locale.plural('confirm.sync.body', count),
      confirm: this.locale.plural('confirm.sync.action', count),
    });
    if (yes) await this.store.runSync();
  }
}
