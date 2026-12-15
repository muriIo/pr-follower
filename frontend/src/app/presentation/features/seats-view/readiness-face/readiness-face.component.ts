import { NgTemplateOutlet } from '@angular/common';
import { ChangeDetectionStrategy, Component, DestroyRef, OnInit, computed, effect, inject, input, signal, untracked } from '@angular/core';
import { ReadinessStore } from '../../../../application/stores/readiness.store';
import { toActionErrorCode } from '../../../../domain/models/action-error.models';
import { LocaleStore } from '../../../../application/stores/locale.store';
import { ReadinessItemKey, ReadinessItemView, ReadinessState } from '../../../../domain/models/readiness.models';
import { NoticeBarComponent } from '../../../common/notice-bar/notice-bar.component';
import { BriefSwitchComponent } from './brief-switch.component';
import { TranslatePipe } from '../../../../infrastructure/i18n/json-translation.gateway';

/**
 * The body of a seat card's readiness face (docs/implementation-plan.md §6): what is missing in
 * the repository first, what is done collapsed, and what the team dismissed last. The face's top
 * line (ring, title, turn-back control) belongs to the card.
 */
/** Check failures with a sentence of their own; any other code reads as `readiness.face.failed.other`. */
const CHECK_FAILURES: ReadonlySet<string> = new Set(['rate_limited', 'forbidden', 'not_found', 'github_unavailable']);

@Component({
  selector: 'app-readiness-face',
  standalone: true,
  imports: [TranslatePipe, NgTemplateOutlet, NoticeBarComponent, BriefSwitchComponent],
  templateUrl: './readiness-face.component.html',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class ReadinessFaceComponent implements OnInit {
  private readonly store = inject(ReadinessStore);
  private readonly locale = inject(LocaleStore);
  private readonly timers = new Set<ReturnType<typeof setTimeout>>();

  /** How long "Template copiado" stays on the row. */
  private static readonly COPIED_MS = 2000;
  /** How long a freshly done row stays in place, ticked, before it joins "concluídos". */
  private static readonly TICK_MS = 1100;
  private lastStates = new Map<ReadinessItemKey, ReadinessState>();

  readonly repoId = input.required<number>();
  /** The repository's full name (owner/repo), for the "Criar no GitHub" link. */
  readonly repoName = input.required<string>();
  /** The default branch the new file is proposed on. */
  readonly branch = input.required<string>();
  /** True while the card is on screen: only then does an item that became done tick itself off. */
  readonly animate = input(false);

  protected readonly view = computed(() => this.store.views()[this.repoId()]);
  protected readonly doneOpen = signal(false);
  /** True until the first answer (or failure) for this repository. */
  protected readonly loading = computed(() => !this.view() && this.busy());

  /** Missing items, then the ones that could not be checked, both in the catalog's (impact) order. */
  protected readonly attention = computed<readonly ReadinessItemView[]>(() => {
    const items = this.view()?.items ?? [];
    const open = items.filter((item) => !item.dismissal);
    const ticking = this.ticking();
    return [
      ...open.filter((item) => item.state === 'missing' || (item.state === 'done' && ticking.has(item.key))),
      ...open.filter((item) => item.state === 'unknown'),
    ];
  });
  protected readonly done = computed(() =>
    (this.view()?.items ?? []).filter((item) => !item.dismissal && item.state === 'done' && !this.ticking().has(item.key)),
  );
  /** Not applicable by the catalog's rule, then dismissed by the team. */
  protected readonly skipped = computed<readonly ReadinessItemView[]>(() => {
    const items = this.view()?.items ?? [];
    return [...items.filter((item) => !item.dismissal && item.state === 'not_applicable'), ...items.filter((item) => item.dismissal)];
  });

  /** Items whose reason is open. */
  protected readonly openWhy = signal<ReadonlySet<ReadinessItemKey>>(new Set());
  protected readonly doneLabel = computed(() => this.locale.plural('readiness.face.done', this.done().length));
  protected readonly copied = signal<ReadinessItemKey | null>(null);
  /** The toast that offers to undo the last dismissal, only on the face of the repository it belongs to. */
  protected readonly undoOffered = computed(() => this.store.undo()?.repoId === this.repoId());
  protected readonly busy = computed(() => this.store.busy()[this.repoId()] === true);

  /** Rows that just became done and are still being ticked off. */
  protected readonly ticking = signal<ReadonlySet<ReadinessItemKey>>(new Set());
  protected readonly checking = computed(() => {
    const status = this.view()?.status;
    return status === 'pending' || status === 'checking';
  });
  protected readonly failed = computed(() => this.view()?.status === 'failed');
  /**
   * A failed check has only its code (the summary carries no GitHub detail or retry time), and the
   * shared `actions.error.*` sentences need both and speak of PRs, so the check has its own.
   */
  protected readonly failedMessage = computed(() => {
    const code = this.view()?.errorCode ?? '';
    return this.locale.translate(`readiness.face.failed.${CHECK_FAILURES.has(code) ? code : 'other'}`);
  });
  /** The failure of the last call the user made here (dismiss, restore, re-check, load). */
  protected readonly actionError = computed(() => {
    const failure = this.store.errors()[this.repoId()];
    return failure ? this.message(failure.code, failure.detail, failure.time) : null;
  });

  constructor() {
    inject(DestroyRef).onDestroy(() => this.timers.forEach((timer) => clearTimeout(timer)));
    effect(() => this.noteChanges(this.view()?.items ?? []));
  }

  ngOnInit(): void {
    void this.store.open(this.repoId());
  }

  protected toggleWhy(key: ReadinessItemKey): void {
    this.openWhy.update((open) => {
      const next = new Set(open);
      if (!next.delete(key)) {
        next.add(key);
      }
      return next;
    });
  }

  /**
   * GitHub's new-file page for the item, prefilled with the starter template. Both the branch path
   * and the query are encoded: a template carries newlines, `&` and `#`.
   */
  protected createUrl(item: ReadinessItemView): string | null {
    if (!item.suggestedPath) {
      return null;
    }
    const branch = this.branch().split('/').map(encodeURIComponent).join('/');
    const value = item.template ? `&value=${encodeURIComponent(item.template)}` : '';
    return `https://github.com/${this.repoName()}/new/${branch}?filename=${encodeURIComponent(item.suggestedPath)}${value}`;
  }

  /** The fallback when GitHub does not prefill `value=`: the template goes to the clipboard. */
  protected async copyTemplate(item: ReadinessItemView): Promise<void> {
    if (!item.template) {
      return;
    }
    if (!(await writeToClipboard(item.template))) {
      return;
    }
    this.copied.set(item.key);
    const timer = setTimeout(() => {
      this.timers.delete(timer);
      this.copied.update((key) => (key === item.key ? null : key));
    }, ReadinessFaceComponent.COPIED_MS);
    this.timers.add(timer);
  }

  protected dismiss(key: ReadinessItemKey): void {
    void this.store.dismiss(this.repoId(), key);
  }

  protected restore(key: ReadinessItemKey): void {
    void this.store.restore(this.repoId(), key);
  }

  protected undo(): void {
    void this.store.undoDismissal();
  }

  protected recheck(): void {
    void this.store.recheck(this.repoId());
  }

  protected clearActionError(): void {
    this.store.clearError(this.repoId());
  }

  /** `{detail}` is GitHub's explanation and `{time}` when a limit lifts, as the other stores fill them. */
  private message(code: string | undefined, detail = '', time = ''): string {
    return this.locale.translate(`actions.error.${toActionErrorCode(code)}`, { detail, time });
  }

  /** Compares the items with the last ones seen: one that went from not-done to done gets ticked off. */
  private noteChanges(items: readonly ReadinessItemView[]): void {
    untracked(() => {
      const before = this.lastStates;
      this.lastStates = new Map(items.map((item) => [item.key, item.state]));
      for (const item of items) {
        const was = before.get(item.key);
        if (this.animate() && was !== undefined && was !== 'done' && item.state === 'done') {
          this.tick(item.key);
        }
      }
    });
  }

  private tick(key: ReadinessItemKey): void {
    this.ticking.update((set) => new Set(set).add(key));
    const timer = setTimeout(() => {
      this.timers.delete(timer);
      this.ticking.update((set) => {
        const next = new Set(set);
        next.delete(key);
        return next;
      });
    }, ReadinessFaceComponent.TICK_MS);
    this.timers.add(timer);
  }
}

/**
 * Copies text: the Clipboard API where the browser offers it (https or localhost), else a hidden
 * textarea and `execCommand('copy')`, which still works on a panel served over plain http.
 */
async function writeToClipboard(text: string): Promise<boolean> {
  if (navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // Refused (no focus, no permission): try the older path below.
    }
  }
  const buffer = document.createElement('textarea');
  buffer.className = 'pf-copy-buffer';
  buffer.value = text;
  buffer.setAttribute('readonly', '');
  buffer.style.position = 'fixed';
  buffer.style.opacity = '0';
  document.body.appendChild(buffer);
  buffer.focus();
  buffer.select();
  try {
    return document.execCommand('copy');
  } catch {
    return false;
  } finally {
    buffer.remove();
  }
}
