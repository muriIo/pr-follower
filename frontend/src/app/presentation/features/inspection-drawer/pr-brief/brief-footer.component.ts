import { ChangeDetectionStrategy, Component, computed, input, output } from '@angular/core';
import { formatClock } from '../../../../application/stores/workspace.store';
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
  readonly brief = input.required<PrBrief>();
  /** False while briefs cannot be made (provider not ready, repository turned off). */
  readonly canGenerate = input(true);
  readonly regenerate = output<void>();

  protected readonly providerRequestUrl = PROVIDER_REQUEST_URL;
  protected readonly sha = computed(() => this.brief().headSha.slice(0, 7));
  protected readonly providerKey = computed(() => briefProviderKey(this.brief().provider, this.brief().host));
  /** The model and, when known, the host it ran on. */
  protected readonly model = computed(() => [this.brief().model, this.brief().host].filter((part) => part !== '').join(', '));
  protected readonly time = computed(() => (this.brief().createdAt ? formatClock(this.brief().createdAt) : ''));
}
