import { ChangeDetectionStrategy, Component, computed, inject, input, output } from '@angular/core';
import { LocaleStore } from '../../../../application/stores/locale.store';
import { PrBrief, briefProviderKey } from '../../../../domain/models/brief.models';
import { TranslatePipe } from '../../../../infrastructure/i18n/json-translation.gateway';

/** Where "Pedir outro provedor" goes: this project's issue form for provider requests. */
export const PROVIDER_REQUEST_URL = 'https://github.com/muriIo/pr-follower/issues/new?template=provider-request.yml';

/** A brief's footer: what it was made for and by, its marks, and what can be done next. */
@Component({
  selector: 'app-brief-footer',
  standalone: true,
  imports: [TranslatePipe],
  templateUrl: './brief-footer.component.html',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class BriefFooterComponent {
  private readonly locale = inject(LocaleStore);

  readonly brief = input.required<PrBrief>();
  /** False while briefs cannot be made (provider not ready, repository turned off). */
  readonly canGenerate = input(true);
  readonly regenerate = output<void>();

  protected readonly providerRequestUrl = PROVIDER_REQUEST_URL;
  protected readonly sha = computed(() => this.brief().headSha.slice(0, 7));
  protected readonly providerKey = computed(() => briefProviderKey(this.brief().provider, this.brief().host));
  /** The model and, when known, the host it ran on. */
  protected readonly model = computed(() => [this.brief().model, this.brief().host].filter((part) => part !== '').join(', '));
  /** "Feito para … às 13:51", with the day when it is not today: a brief is kept and read days later. */
  protected readonly madeFor = computed(() => {
    const made = this.madeAt();
    const params = { sha: this.sha(), login: this.brief().createdBy, time: made ? this.format(made, { hour: '2-digit', minute: '2-digit' }) : '' };
    const now = new Date();
    if (!made || made.toDateString() === now.toDateString()) {
      return this.locale.translate('brief.madeFor', params);
    }
    const year = made.getFullYear() === now.getFullYear() ? undefined : 'numeric';
    return this.locale.translate('brief.madeFor.dated', { ...params, date: this.format(made, { day: 'numeric', month: 'short', year }) });
  });
  /** The full date and time, on hover. */
  protected readonly madeAtFull = computed(() => {
    const made = this.madeAt();
    return made ? this.format(made, { dateStyle: 'long', timeStyle: 'short' }) : '';
  });
  private readonly madeAt = computed(() => (this.brief().createdAt ? new Date(this.brief().createdAt) : null));

  private format(date: Date, options: Intl.DateTimeFormatOptions): string {
    return new Intl.DateTimeFormat(this.locale.locale(), options).format(date);
  }
}
