/** Where the deployment's AI provider stands (docs/implementation-plan.md §8). */
export type BriefProviderState = 'off' | 'unchecked' | 'ready' | 'misconfigured' | 'key_refused' | 'model_not_found' | 'unreachable';

/** Which provider and model briefs use and whether they can be made now. Never the key. */
export interface BriefProviderStatus {
  readonly state: BriefProviderState;
  readonly provider: string;
  readonly model: string;
  /** Where briefs go: the provider's API host, or the gateway's. */
  readonly host: string;
  /** ISO time of the last live probe; empty before the first. */
  readonly checkedAt: string;
  /** Problem codes (configuration or probe), each phrased by `brief.problem.<code>`. */
  readonly problems: readonly string[];
}

/** The model's answer, every group a list of plain-text lines. */
export interface BriefBody {
  readonly summary: readonly string[];
  readonly yourFiles: readonly string[];
  readonly risks: readonly string[];
  readonly openThreads: readonly string[];
  readonly ruleChecks: readonly string[];
  readonly questions: readonly string[];
  /** Set instead of the groups when the answer was not the asked-for JSON. */
  readonly plain: string;
}

export type BriefRunStatus = 'generating' | 'ready' | 'failed';

/** A brief of a PR for the reader's owned files and locale. */
export interface PrBrief {
  readonly status: BriefRunStatus;
  readonly body: BriefBody;
  readonly headSha: string;
  /** The head moved or a review arrived after it was made. */
  readonly stale: boolean;
  readonly provider: string;
  readonly model: string;
  /** Where it was made; empty for a brief older than this field. */
  readonly host: string;
  readonly inputBytes: number;
  /** Some patches were cut to fit the size limit. */
  readonly trimmed: boolean;
  readonly createdBy: string;
  readonly createdAt: string;
  /** An ActionErrorCode when status is `failed`. */
  readonly errorCode: string;
}

/** The drawer's brief answer: whether briefs may be made here, and the cached one. */
export interface PrBriefView {
  /** False when the operator configured no provider: the drawer has no "Resumo" section. */
  readonly enabled: boolean;
  /** The team turned briefs off for this repository. */
  readonly repositoryDisabled: boolean;
  readonly disabledBy: string;
  readonly brief: PrBrief | null;
}

/** A repository's "Resumos por IA" switch. */
export interface BriefRepositorySetting {
  /** False when the operator configured no provider: the switch is not shown. */
  readonly available: boolean;
  readonly enabled: boolean;
  readonly disabledBy: string;
}

const NAMED_PROVIDERS: readonly string[] = ['anthropic', 'opencode', 'gemini'];

/**
 * The i18n key of a provider's name. `openai` is any server that speaks OpenAI's API, so only its own
 * host is called OpenAI: a reader must not think the code went there when it did not.
 */
export function briefProviderKey(provider: string, host: string): string {
  if (provider === 'openai') {
    return host === 'api.openai.com' ? 'brief.provider.openai' : 'brief.provider.openai_compatible';
  }
  return NAMED_PROVIDERS.includes(provider) ? `brief.provider.${provider}` : 'brief.provider.other';
}
