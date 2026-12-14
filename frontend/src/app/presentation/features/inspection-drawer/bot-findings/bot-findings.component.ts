import { NgTemplateOutlet } from '@angular/common';
import { ChangeDetectionStrategy, Component, computed, inject, signal } from '@angular/core';
import { BotFindingsStore } from '../../../../application/stores/bot-findings.store';
import { LocaleStore } from '../../../../application/stores/locale.store';
import { BotFinding, FindingSeverity } from '../../../../domain/models/bot-findings.models';
import { TranslatePipe } from '../../../../infrastructure/i18n/json-translation.gateway';

/** The API reads a PR's first 100 review threads (GitHub's page size). */
const THREADS_READ = 100;

const SEVERITY_BADGE: Readonly<Record<FindingSeverity, string>> = {
  high: 'pf-badge pf-bot-sev pf-badge-alto',
  medium: 'pf-badge pf-bot-sev pf-badge-medio',
  low: 'pf-badge pf-bot-sev pf-tag',
  none: '',
};

/** One finding row, ready for the template. */
interface FindingRow {
  readonly key: string;
  readonly finding: BotFinding;
  readonly where: string;
  readonly severityClass: string;
  readonly severityKey: string;
  readonly repliesLabel: string;
  /** The text shown when expanded: it goes on after the summary the row already shows. */
  readonly detail: string;
}

/**
 * The drawer's "Revisões de bots" (docs/implementation-plan.md §7): what review bots flagged on the
 * PR, open findings on the reader's own files first, the rest collapsed. Hidden when the operator
 * switched the module off.
 */
@Component({
  selector: 'app-bot-findings',
  standalone: true,
  imports: [NgTemplateOutlet, TranslatePipe],
  templateUrl: './bot-findings.component.html',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class BotFindingsComponent {
  protected readonly store = inject(BotFindingsStore);
  private readonly locale = inject(LocaleStore);

  protected readonly state = this.store.state;
  protected readonly skeleton = [0, 1, 2];
  protected readonly threadsRead = THREADS_READ;

  /** Shown unless the drawer is closed or the module is off. */
  protected readonly visible = computed(() => {
    const s = this.state();
    return s !== null && (s.status !== 'ready' || s.view?.enabled === true);
  });

  protected readonly groups = computed(() => {
    const s = this.state();
    const rows = (s?.view?.findings ?? []).map((f) => this.row(s!.prId, f));
    const closed = (r: FindingRow) => r.finding.resolved || r.finding.outdated;
    return {
      all: rows.length,
      mine: rows.filter((r) => !closed(r) && r.finding.owned),
      others: rows.filter((r) => !closed(r) && !r.finding.owned),
      closed: rows.filter(closed),
    };
  });

  protected readonly othersLabel = computed(() => this.locale.plural('drawer.bots.others', this.groups().others.length));
  protected readonly closedLabel = computed(() => this.locale.plural('drawer.bots.closed', this.groups().closed.length));

  protected readonly errorReason = computed(() => {
    const failure = this.state()?.failure;
    return failure ? this.locale.translate(`actions.error.${failure.code}`, { detail: failure.detail, time: failure.time }) : '';
  });

  /** Rows whose full text is shown. */
  private readonly expanded = signal<ReadonlySet<string>>(new Set());
  /** Avatars that failed to load (blocked or offline): the generic glyph stands in. */
  private readonly brokenAvatars = signal<ReadonlySet<string>>(new Set());

  isExpanded(key: string): boolean {
    return this.expanded().has(key);
  }

  toggle(key: string): void {
    this.expanded.update((set) => toggled(set, key));
  }

  showsAvatar(f: BotFinding): boolean {
    return f.botAvatarUrl !== '' && !this.brokenAvatars().has(f.botAvatarUrl);
  }

  avatarFailed(url: string): void {
    this.brokenAvatars.update((set) => new Set(set).add(url));
  }

  avatarAlt(f: BotFinding): string {
    return this.locale.translate('drawer.bots.botIcon', { bot: f.bot });
  }

  private row(prId: number, f: BotFinding): FindingRow {
    return {
      key: `${prId}|${f.url}|${f.path}|${f.line}|${f.summary}`,
      finding: f,
      where: f.line > 0 ? `${f.path}:${f.line}` : f.path,
      severityClass: SEVERITY_BADGE[f.severity],
      severityKey: `drawer.bots.severity.${f.severity}`,
      repliesLabel: f.replies > 0 ? this.locale.plural('drawer.bots.replies', f.replies) : '',
      detail: afterSummary(f.text, f.summary),
    };
  }
}

/** The text without its first sentence when that is the summary; the whole text otherwise. */
function afterSummary(text: string, summary: string): string {
  if (summary === '' || !text.startsWith(summary)) {
    return text;
  }
  const rest = text.slice(summary.length).trim();
  return rest === '' ? text : rest;
}

function toggled(set: ReadonlySet<string>, key: string): ReadonlySet<string> {
  const next = new Set(set);
  if (!next.delete(key)) {
    next.add(key);
  }
  return next;
}
