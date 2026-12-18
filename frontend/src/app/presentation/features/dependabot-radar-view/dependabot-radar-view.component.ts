import { ChangeDetectionStrategy, Component, computed, inject } from '@angular/core';
import { ConfirmDialogStore } from '../../../application/stores/confirm-dialog.store';
import { LocaleStore } from '../../../application/stores/locale.store';
import { WorkspaceStore } from '../../../application/stores/workspace.store';
import { TranslatePipe } from '../../../infrastructure/i18n/json-translation.gateway';
import { PageHeaderComponent } from '../../common/page-header/page-header.component';
import { BatchMergeBarComponent } from './batch-merge-bar/batch-merge-bar.component';
import { RadarPrCardComponent } from './radar-pr-card/radar-pr-card.component';

@Component({
  selector: 'app-dependabot-radar-view',
  standalone: true,
  imports: [PageHeaderComponent, BatchMergeBarComponent, RadarPrCardComponent, TranslatePipe],
  templateUrl: './dependabot-radar-view.component.html',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class DependabotRadarViewComponent {
  readonly store = inject(WorkspaceStore);
  private readonly locale = inject(LocaleStore);
  private readonly confirm = inject(ConfirmDialogStore);

  readonly subtitle = computed(() => {
    const deps = this.store.openDependabotPrs();
    const repoCount = new Set(deps.map((p) => p.repo)).size;
    return this.locale.translate('radar.subtitle', { prs: deps.length, repos: repoCount });
  });

  /** A batch acts on several PRs at once on GitHub: it asks first, listing them, and runs on exactly those. */
  async confirmBatch(kind: 'approve' | 'merge'): Promise<void> {
    const summary = this.store.safeBatchSummary();
    const list = kind === 'approve' ? summary.safePending : summary.safeApproved;
    if (list.length === 0) return;
    const yes = await this.confirm.ask({
      tone: kind,
      title: this.locale.plural(`confirm.batch.${kind}.title`, list.length),
      body: this.locale.translate(`confirm.batch.${kind}.body`),
      items: list.map((p) => `${p.repo}#${p.number} ${p.title}`),
      confirm: this.locale.plural(`confirm.batch.${kind}.action`, list.length),
    });
    if (!yes) return;
    const ids = list.map((p) => p.id);
    await (kind === 'approve' ? this.store.runBatchApprove(ids) : this.store.runBatchMerge(ids));
  }
}
