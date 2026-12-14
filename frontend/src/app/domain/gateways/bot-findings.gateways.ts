import { InjectionToken } from '@angular/core';
import { ActionRequestOptions } from './workspace.gateways';
import { BotFindingsView } from '../models/bot-findings.models';

/**
 * The API's review-bot findings (GET /api/v1/repositories/{owner}/{name}/pulls/{number}/bot-findings),
 * read from GitHub when the drawer opens. Rejects with an ActionError (`not_found` for a repository
 * the user does not follow or an unknown PR, `rate_limited`, `github_unavailable`, ...).
 */
export interface BotFindingsGateway {
  fetchBotFindings(repo: string, number: number, options?: ActionRequestOptions): Promise<BotFindingsView>;
}

export const BOT_FINDINGS_GATEWAY = new InjectionToken<BotFindingsGateway>('BOT_FINDINGS_GATEWAY');
