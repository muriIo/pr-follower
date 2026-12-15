import { Injectable, inject } from '@angular/core';
import { SessionExpiryMonitor } from '../../application/use-cases/session-expiry.monitor';
import { BriefGateway } from '../../domain/gateways/brief.gateways';
import { ActionRequestOptions } from '../../domain/gateways/workspace.gateways';
import { ActionError, toActionErrorCode } from '../../domain/models/action-error.models';
import {
  BriefBody,
  BriefProviderState,
  BriefProviderStatus,
  BriefRepositorySetting,
  BriefRunStatus,
  PrBrief,
  PrBriefView,
} from '../../domain/models/brief.models';

/** entity.BriefProviderStatus as the API sends it. */
interface ApiBriefStatusDto {
  readonly state: string;
  readonly provider: string;
  readonly model: string;
  readonly host: string;
  readonly checked_at: string | null;
  readonly problems: readonly string[] | null;
}

/** entity.BriefBody: Go sends an empty group as null. */
interface ApiBriefBodyDto {
  readonly summary?: readonly string[] | null;
  readonly your_files?: readonly string[] | null;
  readonly risks?: readonly string[] | null;
  readonly open_threads?: readonly string[] | null;
  readonly rule_checks?: readonly string[] | null;
  readonly questions?: readonly string[] | null;
  readonly plain?: string;
}

/** brief.BriefView. */
interface ApiBriefDto {
  readonly status: string;
  readonly body: ApiBriefBodyDto | null;
  readonly head_sha: string;
  readonly stale: boolean;
  readonly provider: string;
  readonly model: string;
  readonly host?: string;
  readonly input_bytes: number;
  readonly trimmed: boolean;
  readonly created_by: string;
  readonly created_at: string;
  readonly error_code?: string;
}

/** brief.View. */
interface ApiBriefViewDto {
  readonly enabled: boolean;
  readonly repository_disabled: boolean;
  readonly disabled_by?: string;
  readonly brief: ApiBriefDto | null;
}

/** brief.RepositorySetting. */
interface ApiBriefSettingDto {
  readonly available: boolean;
  readonly enabled: boolean;
  readonly disabled_by?: string;
}

const STATES: readonly string[] = ['off', 'unchecked', 'ready', 'misconfigured', 'key_refused', 'model_not_found', 'unreachable'];
const RUN_STATUSES: readonly string[] = ['generating', 'ready', 'failed'];

function lines(list: readonly string[] | null | undefined): readonly string[] {
  return (list ?? []).filter((line) => typeof line === 'string' && line !== '');
}

function mapBody(dto: ApiBriefBodyDto | null): BriefBody {
  return {
    summary: lines(dto?.summary),
    yourFiles: lines(dto?.your_files),
    risks: lines(dto?.risks),
    openThreads: lines(dto?.open_threads),
    ruleChecks: lines(dto?.rule_checks),
    questions: lines(dto?.questions),
    plain: dto?.plain ?? '',
  };
}

function mapBrief(dto: ApiBriefDto): PrBrief {
  return {
    status: (RUN_STATUSES.includes(dto.status) ? dto.status : 'failed') as BriefRunStatus,
    body: mapBody(dto.body),
    headSha: dto.head_sha ?? '',
    stale: dto.stale === true,
    provider: dto.provider ?? '',
    model: dto.model ?? '',
    host: dto.host ?? '',
    inputBytes: dto.input_bytes ?? 0,
    trimmed: dto.trimmed === true,
    createdBy: dto.created_by ?? '',
    createdAt: dto.created_at ?? '',
    errorCode: dto.error_code ?? '',
  };
}

function mapView(dto: ApiBriefViewDto): PrBriefView {
  return {
    enabled: dto.enabled === true,
    repositoryDisabled: dto.repository_disabled === true,
    disabledBy: dto.disabled_by ?? '',
    brief: dto.brief ? mapBrief(dto.brief) : null,
  };
}

/** The "Brief me" routes of adapter/http/brief.go. */
@Injectable({ providedIn: 'root' })
export class HttpBriefGateway implements BriefGateway {
  private readonly session = inject(SessionExpiryMonitor);

  async fetchStatus(options?: ActionRequestOptions): Promise<BriefProviderStatus> {
    const dto = await this.call<ApiBriefStatusDto>('GET', '/api/v1/brief/status', undefined, options);
    return {
      state: (STATES.includes(dto.state) ? dto.state : 'unchecked') as BriefProviderState,
      provider: dto.provider ?? '',
      model: dto.model ?? '',
      host: dto.host ?? '',
      checkedAt: dto.checked_at ?? '',
      problems: lines(dto.problems),
    };
  }

  async fetchBrief(repo: string, number: number, locale: string, options?: ActionRequestOptions): Promise<PrBriefView> {
    const path = `/api/v1/repositories/${repo}/pulls/${number}/brief?locale=${encodeURIComponent(locale)}`;
    return mapView(await this.call<ApiBriefViewDto>('GET', path, undefined, options));
  }

  async generateBrief(repo: string, number: number, locale: string, replace: boolean, options?: ActionRequestOptions): Promise<PrBriefView> {
    const path = `/api/v1/repositories/${repo}/pulls/${number}/brief`;
    return mapView(await this.call<ApiBriefViewDto>('POST', path, { locale, replace }, options));
  }

  async fetchRepositorySetting(repoId: number, options?: ActionRequestOptions): Promise<BriefRepositorySetting> {
    const dto = await this.call<ApiBriefSettingDto>('GET', `/api/v1/repositories/${repoId}/brief-optout`, undefined, options);
    return { available: dto.available === true, enabled: dto.enabled === true, disabledBy: dto.disabled_by ?? '' };
  }

  async setRepositoryEnabled(repoId: number, enabled: boolean): Promise<void> {
    await this.call<null>(enabled ? 'DELETE' : 'PUT', `/api/v1/repositories/${repoId}/brief-optout`);
  }

  async cancelOperation(operationId: string): Promise<void> {
    try {
      await fetch(`/api/v1/operations/${encodeURIComponent(operationId)}`, { method: 'DELETE' });
    } catch {
      // Best effort: the request may already be gone.
    }
  }

  /** A refusal or no answer rejects with an ActionError (ADR-0013); an abort passes through. */
  private async call<T>(method: string, path: string, body?: unknown, options?: ActionRequestOptions): Promise<T> {
    const headers: Record<string, string> = {};
    if (body !== undefined) {
      headers['Content-Type'] = 'application/json';
    }
    if (options?.operationId) {
      headers['X-Operation-ID'] = options.operationId;
    }
    let response: Response;
    try {
      response = await fetch(path, {
        method,
        headers: Object.keys(headers).length > 0 ? headers : undefined,
        body: body === undefined ? undefined : JSON.stringify(body),
        signal: options?.signal,
      });
    } catch (err: unknown) {
      if (err instanceof DOMException && err.name === 'AbortError') {
        throw err;
      }
      throw new ActionError('unknown'); // the API itself did not answer
    }
    if (response.status === 204) {
      return null as T;
    }
    const payload = (await response.json().catch(() => null)) as (T & { error?: string; code?: string; retry_at?: string }) | null;
    if (response.status === 401) {
      this.session.report(payload?.code === 'github_token_expired' ? 'github_token_expired' : 'unauthorized');
    }
    if (!response.ok || !payload) {
      throw new ActionError(toActionErrorCode(payload?.code), payload?.error ?? '', payload?.retry_at);
    }
    return payload;
  }
}
