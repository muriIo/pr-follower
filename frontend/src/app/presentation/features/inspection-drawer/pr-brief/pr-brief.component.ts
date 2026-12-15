import { ChangeDetectionStrategy, Component, computed, inject } from '@angular/core';
import { BriefStore } from '../../../../application/stores/brief.store';
import { LocaleStore } from '../../../../application/stores/locale.store';
import { briefProviderKey } from '../../../../domain/models/brief.models';
import { TranslatePipe } from '../../../../infrastructure/i18n/json-translation.gateway';
import { BriefFooterComponent, PROVIDER_REQUEST_URL } from './brief-footer.component';
import { BriefGroupsComponent } from './brief-groups.component';

/** Problem codes with a sentence of their own; any other reads as `brief.problem.other`. */
const PROBLEMS: ReadonlySet<string> = new Set([
  'key_refused',
  'model_not_found',
  'unreachable',
  'provider_unknown',
  'key_missing',
  'model_missing',
  'base_url_missing',
  'base_url_not_used',
  'base_url_invalid',
  'base_url_insecure',
  'daily_limit_invalid',
  'max_input_invalid',
]);

/**
 * The drawer's "Resumo" (docs/implementation-plan.md §8): an AI briefing of the PR from the reader's
 * side, made on request with the operator's provider. Says what is sent and where before the first
 * click; absent when the operator configured no provider.
 */
@Component({
  selector: 'app-pr-brief',
  standalone: true,
  imports: [TranslatePipe, BriefGroupsComponent, BriefFooterComponent],
  templateUrl: './pr-brief.component.html',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class PrBriefComponent {
  protected readonly store = inject(BriefStore);
  private readonly locale = inject(LocaleStore);

  protected readonly state = this.store.state;
  protected readonly provider = this.store.provider;
  protected readonly providerKey = briefProviderKey;
  protected readonly skeleton = [0, 1, 2];
  protected readonly providerRequestUrl = PROVIDER_REQUEST_URL;

  protected readonly visible = computed(() => {
    const s = this.state();
    return s !== null && this.provider()?.state !== 'off' && (s.view === null || s.view.enabled);
  });
  protected readonly brief = computed(() => this.state()?.view?.brief ?? null);
  /** Why no brief can be made now (provider not ready), in the reader's language; '' when it can. */
  protected readonly unavailable = computed(() => {
    const p = this.provider();
    if (!p || p.state === 'ready' || p.state === 'unchecked') {
      return '';
    }
    const code = p.problems.find((c) => PROBLEMS.has(c)) ?? (PROBLEMS.has(p.state) ? p.state : 'other');
    return this.locale.translate(`brief.problem.${code}`);
  });
  protected readonly repositoryDisabled = computed(() => {
    const v = this.state()?.view;
    if (!v?.repositoryDisabled) {
      return '';
    }
    return v.disabledBy
      ? this.locale.translate('brief.repositoryDisabled', { login: v.disabledBy })
      : this.locale.translate('brief.repositoryDisabled.noactor');
  });
  protected readonly canGenerate = computed(() => this.unavailable() === '' && this.repositoryDisabled() === '');
  protected readonly errorReason = computed(() => {
    const s = this.state();
    const code = s?.failure?.code ?? (s?.view?.brief?.status === 'failed' ? s.view.brief.errorCode || 'unknown' : '');
    const time = s?.failure?.time ?? '';
    const key = code === 'brief_provider_busy' && time ? `${code}.at` : code;
    return key ? this.locale.translate(`actions.error.${key}`, { detail: s?.failure?.detail ?? '', time }) : '';
  });
}
