import { ChangeDetectionStrategy, Component, computed, input } from '@angular/core';
import { BriefBody } from '../../../../domain/models/brief.models';
import { TranslatePipe } from '../../../../infrastructure/i18n/json-translation.gateway';

/** The groups after the summary, in the order a reviewer reads them (docs/implementation-plan.md §8). */
const GROUPS: readonly { readonly key: string; readonly field: keyof Omit<BriefBody, 'summary' | 'plain'> }[] = [
  { key: 'brief.group.yourFiles', field: 'yourFiles' },
  { key: 'brief.group.risks', field: 'risks' },
  { key: 'brief.group.openThreads', field: 'openThreads' },
  { key: 'brief.group.ruleChecks', field: 'ruleChecks' },
  { key: 'brief.group.questions', field: 'questions' },
];

/** A brief's text: the summary, then every non-empty group. Plain text only, never markup. */
@Component({
  selector: 'app-brief-groups',
  standalone: true,
  imports: [TranslatePipe],
  templateUrl: './brief-groups.component.html',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class BriefGroupsComponent {
  readonly body = input.required<BriefBody>();

  protected readonly groups = computed(() => {
    const body = this.body();
    return GROUPS.map((g) => ({ key: g.key, lines: body[g.field] })).filter((g) => g.lines.length > 0);
  });
  protected readonly empty = computed(() => {
    const body = this.body();
    return body.plain === '' && body.summary.length === 0 && this.groups().length === 0;
  });
}
