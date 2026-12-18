import { ChangeDetectionStrategy, Component, OnInit, inject } from '@angular/core';
import { ConfirmDialogStore } from '../../../application/stores/confirm-dialog.store';
import { LocaleStore } from '../../../application/stores/locale.store';
import { RepositoryImportStore } from '../../../application/stores/repository-import.store';
import { WorkspaceStore } from '../../../application/stores/workspace.store';
import { ImportableRepository } from '../../../domain/models/repository-import.models';
import { TranslatePipe } from '../../../infrastructure/i18n/json-translation.gateway';
import { PageHeaderComponent } from '../../common/page-header/page-header.component';

/** Vercel-style "Import repository": pick an account where the app is installed, follow repositories. */
@Component({
  selector: 'app-repository-import-view',
  standalone: true,
  imports: [PageHeaderComponent, TranslatePipe],
  templateUrl: './repository-import-view.component.html',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class RepositoryImportViewComponent implements OnInit {
  readonly importStore = inject(RepositoryImportStore);
  private readonly workspace = inject(WorkspaceStore);
  private readonly confirm = inject(ConfirmDialogStore);
  private readonly locale = inject(LocaleStore);

  ngOnInit(): void {
    void this.importStore.open();
  }

  onAccountChange(event: Event): void {
    void this.importStore.selectAccount(Number((event.target as HTMLSelectElement).value));
  }

  onSearch(event: Event): void {
    this.importStore.setQuery((event.target as HTMLInputElement).value);
  }

  /** Following is one click (unfollow undoes it); unfollowing takes the repository out of every view, so it asks. */
  async toggle(repo: ImportableRepository): Promise<void> {
    if (repo.followed) {
      const yes = await this.confirm.ask({
        tone: 'danger',
        title: this.locale.translate('confirm.unfollow.title', { repo: repo.fullName }),
        body: this.locale.translate('confirm.unfollow.body'),
        confirm: this.locale.translate('confirm.unfollow.action'),
      });
      if (!yes) return;
    }
    await this.importStore.toggleFollow(repo);
  }

  back(): void {
    this.workspace.setPerspective('seats');
  }
}
