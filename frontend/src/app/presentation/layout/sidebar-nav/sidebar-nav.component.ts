import { ChangeDetectionStrategy, Component, computed, inject } from '@angular/core';
import { AuthStore } from '../../../application/stores/auth.store';
import { ConfirmDialogStore } from '../../../application/stores/confirm-dialog.store';
import { LocaleStore } from '../../../application/stores/locale.store';
import { WorkspaceStore } from '../../../application/stores/workspace.store';
import { APP_VERSION, versionLabel } from '../../../infrastructure/build/app-version';
import { TranslatePipe } from '../../../infrastructure/i18n/json-translation.gateway';
import { StatusDotComponent } from '../../common/status-dot/status-dot.component';
import { NotificationBellComponent } from '../notification-bell/notification-bell.component';

@Component({
  selector: 'app-sidebar-nav',
  standalone: true,
  imports: [StatusDotComponent, NotificationBellComponent, TranslatePipe],
  templateUrl: './sidebar-nav.component.html',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class SidebarNavComponent {
  readonly store = inject(WorkspaceStore);
  readonly authStore = inject(AuthStore);
  readonly localeStore = inject(LocaleStore);
  private readonly confirm = inject(ConfirmDialogStore);

  readonly currentUser = this.authStore.user;
  /** The release this panel was built from, shown quietly beside the name. */
  readonly version = versionLabel(APP_VERSION);

  readonly connectionDotClass = computed(() => {
    const st = this.store.connectionState();
    if (st === 'conectado') return 'pf-dot pf-dot-ok pf-dot-pulse';
    if (st === 'reconectando') return 'pf-dot pf-dot-warn pf-dot-pulse';
    return 'pf-dot pf-dot-fail';
  });

  readonly connectionLabelKey = computed(() => {
    const st = this.store.connectionState();
    if (st === 'conectado') return 'sse.connected';
    if (st === 'reconectando') return 'sse.reconnecting';
    return 'sse.disconnected';
  });

  async confirmLogout(): Promise<void> {
    const yes = await this.confirm.ask({
      tone: 'danger',
      title: this.localeStore.translate('confirm.logout.title'),
      body: this.localeStore.translate('confirm.logout.body'),
      confirm: this.localeStore.translate('confirm.logout.action'),
    });
    if (yes) await this.authStore.logout();
  }

  toggleLocale(): void {
    const next = this.localeStore.locale() === 'pt-BR' ? 'en-US' : 'pt-BR';
    void this.localeStore.switchLocale(next);
  }
}
