import { InjectionToken } from '@angular/core';
import { ActionRequestOptions } from './workspace.gateways';
import { ReadinessItemKey, RepositoryReadiness } from '../models/readiness.models';

/**
 * The API's readiness checklist (GET/PUT/DELETE/POST under /api/v1/repositories/{id}/readiness).
 * Every call answers the repository's fresh checklist, so the card never needs a second request;
 * every call rejects with an ActionError (`not_found` for a repository the user does not follow,
 * `invalid_input`, `unavailable` when the server has no readiness).
 */
export interface ReadinessGateway {
  fetchReadiness(repositoryId: number, options?: ActionRequestOptions): Promise<RepositoryReadiness>;
  /** Marks the item "não se aplica" for everyone following the repository (idempotent). */
  dismissItem(repositoryId: number, key: ReadinessItemKey, options?: ActionRequestOptions): Promise<RepositoryReadiness>;
  /** Undoes a dismissal (idempotent). */
  restoreItem(repositoryId: number, key: ReadinessItemKey, options?: ActionRequestOptions): Promise<RepositoryReadiness>;
  /** Queues the check again ("Verificar de novo"); answers at once, the check runs in the background. */
  requestCheck(repositoryId: number, options?: ActionRequestOptions): Promise<RepositoryReadiness>;
}

export const READINESS_GATEWAY = new InjectionToken<ReadinessGateway>('READINESS_GATEWAY');
