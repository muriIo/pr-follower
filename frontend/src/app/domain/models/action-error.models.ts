/** Why an action on GitHub did not happen, as the server reports it (stable codes). */
export type ActionErrorCode =
  | 'own_pull_request'
  | 'outcome_unknown'
  | 'forbidden'
  | 'conflict'
  | 'not_found'
  | 'unauthorized'
  | 'github_token_expired'
  | 'checks_running'
  | 'checks_expected'
  | 'rate_limited'
  | 'sync_interrupted'
  | 'invalid_input'
  | 'unavailable'
  | 'not_analysable'
  | 'github_unavailable'
  | 'canceled'
  | 'internal'
  | 'brief_off'
  | 'brief_misconfigured'
  | 'brief_key_refused'
  | 'brief_model_not_found'
  | 'brief_provider_unavailable'
  | 'brief_provider_busy'
  | 'brief_prompt_cut'
  | 'brief_no_credits'
  | 'brief_daily_limit'
  | 'brief_repository_disabled'
  | 'unknown';

const KNOWN_CODES: readonly string[] = [
  'own_pull_request',
  'outcome_unknown',
  'forbidden',
  'conflict',
  'not_found',
  'unauthorized',
  'github_token_expired',
  'checks_running',
  'checks_expected',
  'rate_limited',
  'sync_interrupted',
  'invalid_input',
  'unavailable',
  'not_analysable',
  'github_unavailable',
  'canceled',
  'internal',
  'brief_off',
  'brief_misconfigured',
  'brief_key_refused',
  'brief_model_not_found',
  'brief_provider_unavailable',
  'brief_provider_busy',
  'brief_prompt_cut',
  'brief_no_credits',
  'brief_daily_limit',
  'brief_repository_disabled',
];

export function toActionErrorCode(code: unknown): ActionErrorCode {
  return typeof code === 'string' && KNOWN_CODES.includes(code) ? (code as ActionErrorCode) : 'unknown';
}

/**
 * An action the user asked for failed. `detail` is the server's (or GitHub's) explanation;
 * `outcome_unknown` means the request may have been applied: the user must check GitHub.
 */
export class ActionError extends Error {
  constructor(
    readonly code: ActionErrorCode,
    readonly detail: string = '',
    /** For `rate_limited`: when GitHub's limit lifts (ISO). */
    readonly retryAt?: string,
  ) {
    super(detail || code);
    this.name = 'ActionError';
  }
}
