/** How serious a bot says a finding is, on one scale across bots; `none` when the bot marks none. */
export type FindingSeverity = 'high' | 'medium' | 'low' | 'none';

/** A review bot's thread on a PR, condensed for the reviewer (docs/implementation-plan.md §7). */
export interface BotFinding {
  readonly bot: string;
  /** The bot's GitHub avatar; empty when GitHub gave none (a generic glyph is shown). */
  readonly botAvatarUrl: string;
  readonly severity: FindingSeverity;
  /** The finding's first sentence, plain text, for one line. */
  readonly summary: string;
  /** The whole finding, plain text, shown when the row is expanded. */
  readonly text: string;
  readonly path: string;
  /** 0 when GitHub no longer maps the thread to a line (outdated). */
  readonly line: number;
  /** The reader owns the file through CODEOWNERS. */
  readonly owned: boolean;
  readonly resolved: boolean;
  readonly resolvedBy: string;
  readonly outdated: boolean;
  readonly replies: number;
  readonly url: string;
}

/** A PR's bot findings for the reader. */
export interface BotFindingsView {
  /** False when the operator switched the module off: the drawer hides the section. */
  readonly enabled: boolean;
  /** Open ones on the reader's files first, then other open ones, then resolved or outdated. */
  readonly findings: readonly BotFinding[];
  /** Every review thread on the PR; `truncated` when GitHub's page did not hold them all. */
  readonly threadsTotal: number;
  readonly truncated: boolean;
}
