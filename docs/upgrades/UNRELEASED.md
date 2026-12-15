# Upgrading to vX.Y.Z

From **v0.3.0**. `/bump-version` replaces `vX.Y.Z` and `X.Y.Z` in this file with the release's version when it cuts the release. Each pull request that changes something an operator must act on or will notice adds its steps below ([`README.md`](README.md)).

## Before you start

## Required steps

## Optional steps

- **Turn on AI briefs ("Brief me").** Off by default: nothing changes until you set `BRIEF_PROVIDER` (`anthropic`, or `openai` for any OpenAI-compatible API with `BRIEF_BASE_URL` and `BRIEF_MODEL`, which also serves a self-hosted vLLM or Ollama without a key, `opencode` with `BRIEF_MODEL`, or `gemini` with a key from a project with billing on, since Google may train on what an unpaid one sends) and the secret `BRIEF_API_KEY` (optionally `BRIEF_MODEL`, `BRIEF_BASE_URL`, `BRIEF_DAILY_LIMIT_PER_USER`, `BRIEF_MAX_INPUT_BYTES`). Turning it on sends the reader's owned diffs, the PR conversation and the repository's rule files to that provider ([ADR-0018](../adr/0018-company-code-leaves-only-to-the-operators-ai-provider.md)), so agree it with whoever owns that decision first. Run `server -check-config` with the new environment as a one-off before restarting the replicas, and allow outbound HTTPS to the provider's host (`api.anthropic.com`, `opencode.ai`, `generativelanguage.googleapis.com`, or the host of `BRIEF_BASE_URL`) ([`production-setup.md`](../production-setup.md) §6.1, §13.13).

- **Turn off review bots' findings.** The PR drawer's new "Revisões de bots" section is on by default. To hide it, set `BOT_REVIEWS_ENABLED=false` in the API environment and restart every replica ([`production-setup.md`](../production-setup.md) §6.1, §13.12).

## Behaviour changes

- **AI briefs schema (no action needed).** Migration `00018` creates `pr_briefs`, `brief_usage`, `brief_provider_status` and `repository_brief_optouts`, and `00019` adds the host to `pr_briefs`; they run on their own when the server starts. With `BRIEF_PROVIDER` unset they stay empty, the drawer has no "Resumo" section and the readiness face has no "Ajustes" group.

- **New flag `-check-config`.** `server -check-config` prints every AI brief setting problem with its fix, probes the provider and exits non-zero on any error. The server itself never refuses to start over a brief setting.

- **Review bots no longer move the turn.** A review by a bot (CodeRabbit, Copilot, Claude...) no longer hands a PR back to its author in "Sua vez como autor", and a bot's approval no longer counts as "teammate approved" or makes a PR ready to merge. Only people decide turns. Nothing to configure.

- **Review bots' findings in the PR drawer.** A "Revisões de bots" section lists what review bots flagged, one line each, open findings on your CODEOWNERS files first, the rest collapsed, with whether the author resolved each and a link to the thread. Each drawer open makes one GitHub GraphQL call with the reader's token; nothing is stored and no permission or webhook changes. Bot avatars load from `avatars.githubusercontent.com`.

- **Reviewer type stored (no action needed).** Migrations `00016` and `00017` add a column with a default to `pr_reviews`, create the tables of the repository readiness checklist and add `trigger_login` to its check queue; they run on their own when the server starts. Bot reviewers are now recognised by the account type GitHub reports, for reviews read from now on. Older reviews fall back to the `[bot]` login suffix until the next "Sincronizar".

- **Repository readiness checklist.** Each seat card gets a progress ring and a gear above the repository name; the card flips to a checklist of eight items (CODEOWNERS, protected default branch, CI workflows, agent guidelines, an AI review bot, PR template, `dependabot.yml`, linter config), each with "Criar no GitHub" or "Não se aplica". The "Sem CODEOWNERS" tag moved into it. Nothing to configure and no new GitHub permission: after the upgrade the checklists fill in over the first few panel loads (a few GitHub calls per repository, 10 repositories at a time), then refresh on pushes and "Sincronizar".

- A PR is never "waiting on your review" for the person who wrote it, even when CODEOWNERS gives them its files: it shows dimmed in Minha Vez as "✍️ Seu PR" and no longer sends them "review requested".
- Minha Vez has a new section, **Sua vez como autor**, listing your own PRs that came back to you (changes requested, a reviewer's comment, CI failing, conflicts, or approved and ready to merge); they count in the Minha Vez badge. A new notification kind with the same name tells you once per reason and has its own switch in the notification settings. The server adds a column to `notification_watches` on start (migration 00015); nothing to configure.

- The API image is built with Go 1.27.5, which fixes standard-library advisories in `net/http`, `mime/multipart` and `encoding/json` (`GO-2026-7037`, `-7038`, `-7039`, `-7049`, `-7051`, `-7052`; details in [`docs/security.md`](../security.md)). Deploying the new images is enough; nothing to configure.

## Check that it worked

- With briefs on: the API log has one `brief: provider=... state=ready` line; open a PR whose files you own, click "Gerar resumo" and a "Resumo" appears at the top of the drawer. `GET /api/v1/brief/status` answers `"state":"ready"`.

- Open a PR that a review bot commented on: the drawer shows "Revisões de bots" with its findings (or "Nenhum bot revisou este PR.").

- The seat cards show a ring with "verificando…" at first, then a count such as "5/7 · 2 pendentes". A card stuck on "não verificado" shows why on its back; see the readiness entry in the troubleshooting of [`production-setup.md`](../production-setup.md).

## Roll back

- The previous release runs on this database as is: it ignores the four tables migration `00018` adds and the `BRIEF_*` variables.

- Bot findings store nothing, so rolling back leaves nothing behind; the previous release ignores `BOT_REVIEWS_ENABLED`.

- The previous release runs on this database as is: it ignores the `notification_watches.author_turn` column that migration 00015 adds.
- The previous release runs on this database as is: it ignores the readiness tables and the `pr_reviews.reviewer_type` and `trigger_login` columns that migrations 00016 and 00017 add.
