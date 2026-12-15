import { ChangeDetectionStrategy, Component, OnInit, computed, inject, input, signal } from '@angular/core';
import { BriefStore } from '../../../../application/stores/brief.store';
import { LocaleStore } from '../../../../application/stores/locale.store';
import { briefProviderKey } from '../../../../domain/models/brief.models';
import { ActionError } from '../../../../domain/models/action-error.models';
import { TranslatePipe } from '../../../../infrastructure/i18n/json-translation.gateway';
import { NoticeBarComponent } from '../../../common/notice-bar/notice-bar.component';

/**
 * The readiness face's "Ajustes" group: the repository's "Resumos por IA" switch
 * (docs/implementation-plan.md §8). On by default; any follower can turn it off. Shown only when the
 * operator configured a provider.
 */
@Component({
  selector: 'app-brief-switch',
  standalone: true,
  imports: [TranslatePipe, NoticeBarComponent],
  templateUrl: './brief-switch.component.html',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class BriefSwitchComponent implements OnInit {
  private readonly store = inject(BriefStore);
  private readonly locale = inject(LocaleStore);

  readonly repoId = input.required<number>();

  protected readonly setting = computed(() => this.store.settings()[this.repoId()]);
  protected readonly busy = computed(() => this.store.settingBusy()[this.repoId()] === true);
  protected readonly provider = computed(() => {
    const status = this.store.provider();
    return status ? { key: briefProviderKey(status.provider, status.host), host: status.host } : null;
  });
  protected readonly error = signal('');

  ngOnInit(): void {
    void this.store.loadSetting(this.repoId());
  }

  async flip(enabled: boolean): Promise<void> {
    this.error.set('');
    try {
      await this.store.setEnabled(this.repoId(), enabled);
    } catch (err: unknown) {
      const code = err instanceof ActionError ? err.code : 'unknown';
      this.error.set(this.locale.translate(`actions.error.${code}`, { detail: '', time: '' }));
    }
  }
}
