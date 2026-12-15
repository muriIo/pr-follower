import { InjectionToken } from '@angular/core';
import { ActionRequestOptions } from './workspace.gateways';
import { BriefProviderStatus, BriefRepositorySetting, PrBriefView } from '../models/brief.models';

/**
 * "Brief me" (docs/implementation-plan.md §8). Every method rejects with an ActionError (`brief_*`,
 * `not_found` for a repository the user does not follow, `rate_limited`, ...); an abort passes through.
 */
export interface BriefGateway {
  /** GET /api/v1/brief/status. */
  fetchStatus(options?: ActionRequestOptions): Promise<BriefProviderStatus>;
  /** GET /api/v1/repositories/{owner}/{name}/pulls/{number}/brief?locale=. */
  fetchBrief(repo: string, number: number, locale: string, options?: ActionRequestOptions): Promise<PrBriefView>;
  /** POST the same path: makes the reader's brief, or joins one being made. */
  generateBrief(repo: string, number: number, locale: string, replace: boolean, options?: ActionRequestOptions): Promise<PrBriefView>;
  /** GET /api/v1/repositories/{id}/brief-optout. */
  fetchRepositorySetting(repoId: number, options?: ActionRequestOptions): Promise<BriefRepositorySetting>;
  /** PUT (off) or DELETE (on) /api/v1/repositories/{id}/brief-optout. */
  setRepositoryEnabled(repoId: number, enabled: boolean): Promise<void>;
  /** Asks the API to stop an operation started with this X-Operation-ID, on whichever replica runs it. */
  cancelOperation(operationId: string): Promise<void>;
}

export const BRIEF_GATEWAY = new InjectionToken<BriefGateway>('BRIEF_GATEWAY');
