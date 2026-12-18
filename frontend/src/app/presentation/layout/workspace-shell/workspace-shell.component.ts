import { ChangeDetectionStrategy, Component, inject } from '@angular/core';
import { AuthStore } from '../../../application/stores/auth.store';
import { NotificationStore } from '../../../application/stores/notification.store';
import { RepositoryImportStore } from '../../../application/stores/repository-import.store';
import { WorkspaceStore } from '../../../application/stores/workspace.store';
import { CodeownersInboxViewComponent } from '../../features/codeowners-inbox-view/codeowners-inbox-view.component';
import { DependabotRadarViewComponent } from '../../features/dependabot-radar-view/dependabot-radar-view.component';
import { LoadErrorComponent } from '../../common/load-error/load-error.component';
import { ConfirmDialogComponent } from '../../common/confirm-dialog/confirm-dialog.component';
import { NoticeBarComponent } from '../../common/notice-bar/notice-bar.component';
import { InspectionDrawerComponent } from '../../features/inspection-drawer/inspection-drawer.component';
import { TranslatePipe } from '../../../infrastructure/i18n/json-translation.gateway';
import { LoginViewComponent } from '../../features/login-view/login-view.component';
import { NotificationCenterComponent } from '../../features/notification-center/notification-center.component';
import { RepositoryImportViewComponent } from '../../features/repository-import-view/repository-import-view.component';
import { SeatsViewComponent } from '../../features/seats-view/seats-view.component';
import { TimelineViewComponent } from '../../features/timeline-view/timeline-view.component';
import { SidebarNavComponent } from '../sidebar-nav/sidebar-nav.component';

@Component({
  selector: 'app-workspace-shell',
  standalone: true,
  imports: [
    ConfirmDialogComponent,
    LoginViewComponent,
    SidebarNavComponent,
    SeatsViewComponent,
    CodeownersInboxViewComponent,
    DependabotRadarViewComponent,
    TimelineViewComponent,
    RepositoryImportViewComponent,
    InspectionDrawerComponent,
    LoadErrorComponent,
    NoticeBarComponent,
    TranslatePipe,
    NotificationCenterComponent,
  ],
  templateUrl: './workspace-shell.component.html',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class WorkspaceShellComponent {
  readonly store = inject(WorkspaceStore);
  readonly authStore = inject(AuthStore);
  readonly notifications = inject(NotificationStore);
  private readonly importStore = inject(RepositoryImportStore);

  constructor() {
    void this.authStore.restore().then(() => {
      // Back from installing / adjusting the GitHub App (Setup URL): reopen the import screen.
      if (this.authStore.isAuthenticated()) {
        this.importStore.resumeAfterInstall();
      }
    });
  }
}
