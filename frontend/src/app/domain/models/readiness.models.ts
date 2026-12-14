/**
 * Repository readiness (docs/implementation-plan.md §6): what makes review work in a repository,
 * shown as a ring on the seat card and listed on the card's other face.
 */

/** The checklist's items, in the server's catalog order (impact order). */
export type ReadinessItemKey =
  | 'codeowners'
  | 'branch_protection'
  | 'ci_workflows'
  | 'agent_guidelines'
  | 'review_bot'
  | 'pr_template'
  | 'dependabot_config'
  | 'linter_config';

/** What the last check found for one item. `unknown` is never shown as missing. */
export type ReadinessState = 'done' | 'missing' | 'unknown' | 'not_applicable';

/** Where the repository's check stands. pending and checking read alike: "verificando…". */
export type ReadinessCheckStatus = 'pending' | 'checking' | 'done' | 'failed';

/** The ring's numbers, from the workspace snapshot. */
export interface ReadinessSummary {
  readonly done: number;
  /** Done plus missing, without dismissed, unknown or not-applicable items. */
  readonly applicable: number;
  readonly unknown: number;
  readonly status: ReadinessCheckStatus;
  /** An ADR-0013 code (actions.error.<code>), only while the check is failed. */
  readonly errorCode?: string;
}

/** Who marked an item "não se aplica", and when (ISO). Shared by everyone following the repository. */
export interface ReadinessDismissal {
  readonly byLogin: string;
  readonly at: string;
}

/** One row of the card's readiness face. */
export interface ReadinessItemView {
  readonly key: ReadinessItemKey;
  readonly state: ReadinessState;
  /** The file that made the item done. */
  readonly evidencePath?: string;
  /** The file "Criar no GitHub" creates; absent when the item is not one file. */
  readonly suggestedPath?: string;
  /** Starter content for suggestedPath. */
  readonly template?: string;
  /** GitHub's documentation for the item. */
  readonly docsUrl?: string;
  readonly dismissal: ReadinessDismissal | null;
}

/** A repository's full checklist, fetched when its card flips and after every change made there. */
export interface RepositoryReadiness extends ReadinessSummary {
  readonly repositoryId: number;
  /** ISO; absent until a check finished. */
  readonly finishedAt?: string;
  /** ISO; absent until protection was read. */
  readonly protectionCheckedAt?: string;
  /** Every catalog item, in catalog order. */
  readonly items: readonly ReadinessItemView[];
}
