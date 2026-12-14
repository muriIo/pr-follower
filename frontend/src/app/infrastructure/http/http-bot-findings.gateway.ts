import { Injectable, inject } from '@angular/core';
import { SessionExpiryMonitor } from '../../application/use-cases/session-expiry.monitor';
import { BotFindingsGateway } from '../../domain/gateways/bot-findings.gateways';
import { ActionRequestOptions } from '../../domain/gateways/workspace.gateways';
import { ActionError, toActionErrorCode } from '../../domain/models/action-error.models';
import { BotFinding, BotFindingsView, FindingSeverity } from '../../domain/models/bot-findings.models';

/** One finding as the API sends it (entity.BotFinding). */
interface ApiBotFindingDto {
  readonly bot: string;
  readonly bot_avatar_url: string;
  readonly severity: string;
  readonly summary: string;
  readonly text: string;
  readonly path: string;
  readonly line: number;
  readonly owned: boolean;
  readonly resolved: boolean;
  readonly resolved_by: string;
  readonly outdated: boolean;
  readonly replies: number;
  readonly url: string;
}

/** The answer of adapter/http/bot_findings.go. */
interface ApiBotFindingsDto {
  readonly enabled: boolean;
  readonly findings?: readonly ApiBotFindingDto[];
  readonly threads_total?: number;
  readonly truncated?: boolean;
}

const SEVERITIES: readonly string[] = ['high', 'medium', 'low'];

/** Only an https address becomes an image source or a link: anything else is dropped. */
function httpsOnly(url: string): string {
  return /^https:\/\//i.test(url) ? url : '';
}

function mapFinding(dto: ApiBotFindingDto): BotFinding {
  return {
    bot: dto.bot,
    botAvatarUrl: httpsOnly(dto.bot_avatar_url ?? ''),
    severity: (SEVERITIES.includes(dto.severity) ? dto.severity : 'none') as FindingSeverity,
    summary: dto.summary,
    text: dto.text,
    path: dto.path,
    line: dto.line,
    owned: dto.owned,
    resolved: dto.resolved,
    resolvedBy: dto.resolved_by ?? '',
    outdated: dto.outdated,
    replies: dto.replies,
    url: httpsOnly(dto.url ?? ''),
  };
}

/** GET /api/v1/repositories/{owner}/{name}/pulls/{number}/bot-findings. */
@Injectable({ providedIn: 'root' })
export class HttpBotFindingsGateway implements BotFindingsGateway {
  private readonly session = inject(SessionExpiryMonitor);

  /** A refusal or no answer rejects with an ActionError (ADR-0013); an abort passes through. */
  async fetchBotFindings(repo: string, number: number, options?: ActionRequestOptions): Promise<BotFindingsView> {
    let response: Response;
    try {
      response = await fetch(`/api/v1/repositories/${repo}/pulls/${number}/bot-findings`, {
        method: 'GET',
        headers: options?.operationId ? { 'X-Operation-ID': options.operationId } : undefined,
        signal: options?.signal,
      });
    } catch (err: unknown) {
      if (err instanceof DOMException && err.name === 'AbortError') {
        throw err;
      }
      throw new ActionError('unknown'); // the API itself did not answer
    }
    const payload = (await response.json().catch(() => null)) as
      | (ApiBotFindingsDto & { error?: string; code?: string; retry_at?: string })
      | null;
    if (response.status === 401) {
      this.session.report(payload?.code === 'github_token_expired' ? 'github_token_expired' : 'unauthorized');
    }
    if (!response.ok || !payload) {
      throw new ActionError(toActionErrorCode(payload?.code), payload?.error ?? '', payload?.retry_at);
    }
    return {
      enabled: payload.enabled === true,
      findings: (payload.findings ?? []).map(mapFinding),
      threadsTotal: payload.threads_total ?? 0,
      truncated: payload.truncated === true,
    };
  }
}
