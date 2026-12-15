import { Injectable, inject } from '@angular/core';
import { SessionExpiryMonitor } from '../../application/use-cases/session-expiry.monitor';
import { ReadinessGateway } from '../../domain/gateways/readiness.gateways';
import { ActionRequestOptions } from '../../domain/gateways/workspace.gateways';
import { ActionError, toActionErrorCode } from '../../domain/models/action-error.models';
import {
  ReadinessCheckStatus,
  ReadinessItemKey,
  ReadinessItemView,
  ReadinessState,
  RepositoryReadiness,
} from '../../domain/models/readiness.models';

/** One checklist row as the API sends it (adapter/http/readiness.go, readinessItemJSON). */
interface ApiReadinessItemDto {
  readonly key: ReadinessItemKey;
  readonly state: ReadinessState;
  readonly evidence_path?: string;
  readonly suggested_path?: string;
  readonly template?: string;
  readonly docs_url?: string;
  readonly dismissal: { readonly by_login: string; readonly at: string } | null;
}

/** A repository's checklist as the API sends it (readinessJSON). */
interface ApiReadinessDto {
  readonly repository_id: number;
  readonly status: ReadinessCheckStatus;
  readonly error_code?: string;
  readonly done: number;
  readonly applicable: number;
  readonly unknown: number;
  readonly finished_at?: string;
  readonly protection_checked_at?: string;
  readonly items?: readonly ApiReadinessItemDto[];
}

function mapItem(dto: ApiReadinessItemDto): ReadinessItemView {
  return {
    key: dto.key,
    state: dto.state,
    ...(dto.evidence_path ? { evidencePath: dto.evidence_path } : {}),
    ...(dto.suggested_path ? { suggestedPath: dto.suggested_path } : {}),
    ...(dto.template ? { template: dto.template } : {}),
    ...(dto.docs_url ? { docsUrl: dto.docs_url } : {}),
    dismissal: dto.dismissal ? { byLogin: dto.dismissal.by_login, at: dto.dismissal.at } : null,
  };
}

function mapReadiness(dto: ApiReadinessDto): RepositoryReadiness {
  return {
    repositoryId: dto.repository_id,
    status: dto.status,
    ...(dto.error_code ? { errorCode: dto.error_code } : {}),
    done: dto.done,
    applicable: dto.applicable,
    unknown: dto.unknown,
    ...(dto.finished_at ? { finishedAt: dto.finished_at } : {}),
    ...(dto.protection_checked_at ? { protectionCheckedAt: dto.protection_checked_at } : {}),
    items: (dto.items ?? []).map(mapItem),
  };
}

/**
 * The readiness routes under /api/v1/repositories/{id}/readiness. Every call answers the fresh
 * checklist, so the card never makes a second request after a change.
 */
@Injectable({ providedIn: 'root' })
export class HttpReadinessGateway implements ReadinessGateway {
  private readonly session = inject(SessionExpiryMonitor);

  fetchReadiness(repositoryId: number, options?: ActionRequestOptions): Promise<RepositoryReadiness> {
    return this.request(this.url(repositoryId), 'GET', options);
  }

  dismissItem(repositoryId: number, key: ReadinessItemKey, options?: ActionRequestOptions): Promise<RepositoryReadiness> {
    return this.request(this.url(repositoryId, `/${encodeURIComponent(key)}/dismissal`), 'PUT', options);
  }

  restoreItem(repositoryId: number, key: ReadinessItemKey, options?: ActionRequestOptions): Promise<RepositoryReadiness> {
    return this.request(this.url(repositoryId, `/${encodeURIComponent(key)}/dismissal`), 'DELETE', options);
  }

  /** The server answers 202 at once; the check itself runs in the background, so no polling here. */
  requestCheck(repositoryId: number, options?: ActionRequestOptions): Promise<RepositoryReadiness> {
    return this.request(this.url(repositoryId, '/check'), 'POST', options);
  }

  private url(repositoryId: number, suffix = ''): string {
    return `/api/v1/repositories/${repositoryId}/readiness${suffix}`;
  }

  /** One request; a refusal or no answer rejects with an ActionError (ADR-0013), an abort passes through. */
  private async request(url: string, method: 'GET' | 'PUT' | 'DELETE' | 'POST', options?: ActionRequestOptions): Promise<RepositoryReadiness> {
    let response: Response;
    try {
      response = await fetch(url, {
        method,
        headers: options?.operationId ? { 'X-Operation-ID': options.operationId } : undefined,
        signal: options?.signal,
      });
    } catch (err: unknown) {
      if (err instanceof DOMException && err.name === 'AbortError') {
        throw err;
      }
      throw new ActionError('unknown'); // the API itself did not answer
    }
    const payload = (await response.json().catch(() => null)) as (ApiReadinessDto & { error?: string; code?: string }) | null;
    if (response.status === 401) {
      this.session.report(payload?.code === 'github_token_expired' ? 'github_token_expired' : 'unauthorized');
    }
    if (!response.ok || !payload) {
      throw new ActionError(toActionErrorCode(payload?.code), payload?.error ?? '');
    }
    return mapReadiness(payload);
  }
}
