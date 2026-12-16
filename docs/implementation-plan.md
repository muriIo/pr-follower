# PR Follower — Implementation Plan

Product design and roadmap behind `manifest.md`. Ported on 2026-11-10 from the plan written in the first build session (Antigravity CLI, 2026-11-09) and reconciled against the code at that date.

- **Rules** (layers, TDD, migrations, resilience, cancellation, i18n, Angular shape) live in [`docs/adr/`](adr/README.md) and are enforced by `make adr-check`. This document does not restate them.
- **Status** of every module, done and open, is in [`roadmap.md`](roadmap.md).

## 1. System overview

Team-shared web app. GitHub App webhooks flow into the Go backend, which persists state, runs analyses and pushes live updates to the Angular app over SSE.

```mermaid
flowchart LR
    GH["GitHub App<br/>(webhooks, REST, tarballs)"] -->|"pull_request, pull_request_review,<br/>check_suite, check_run, issue_comment"| API
    subgraph API["Go backend"]
        WH["webhook ingest"] --> UC["use cases<br/>(triage, dependabot, action)"]
        UC --> DB[("PostgreSQL<br/>goose + sqlc")]
        UC --> HUB["SSE hub"]
    end
    UC -->|"approve, merge, comment,<br/>tarball + lockfile fetch"| GH
    HUB -->|"/api/v1/events/stream"| WEB["Angular app<br/>(Signals stores)"]
    WEB -->|"REST /api/v1 + X-Operation-ID"| API
```

**Zero clone:** repository contents (CODEOWNERS, `package.json`, lockfiles, source imports) come from the GitHub API and in-memory tarball streaming, cached by `(repository_id, head_sha)` (ADR-0005).

## 2. Data model

Schema source of truth: `backend/internal/infrastructure/database/migrations/`. Shape:

```mermaid
erDiagram
    USER ||--o{ USER_REPO_FOLLOW : follows
    REPOSITORY ||--o{ USER_REPO_FOLLOW : "followed by"
    REPOSITORY ||--o{ PULL_REQUEST : contains
    PULL_REQUEST ||--o| DEPENDABOT_ANALYSIS : "cached analysis"
    PULL_REQUEST ||--o{ PR_USER_STATE : "turn & snooze"
    USER ||--o{ PR_USER_STATE : "has state on"
    USER ||--o{ PULL_REQUEST : claims

    USER { int64 github_id string login string encrypted_token }
    REPOSITORY { int64 github_repo_id int64 installation_id string full_name jsonb cached_codeowners_rules string ci_presence }
    PULL_REQUEST { int number bool is_dependabot string ci_status string head_sha uint64 claimed_by_user_id }
    DEPENDABOT_ANALYSIS { string head_sha string package_name string semver_bump_type string dep_scope string risk_verdict jsonb dependency_path_graph jsonb blast_radius_usages }
    PR_USER_STATE { string turn_state bool team_already_approved string snoozed_at_sha jsonb owned_files_changed }
```

## 3. Dependabot analysis

A pluggable `port.DependencyAnalyzer` per ecosystem (npm today, in `adapter/analyzer/nodejs`):

1. **Scope:** `dependencies` → `prod`, `devDependencies` → `dev`, lockfile only → `transitive`.
2. **Dependency path:** shortest chain root `package.json` → intermediates → target, stored as `dependency_path_graph`.
3. **Blast radius** (`adapter/analyzer/blastradius`): stream the tarball at `head_sha`, scan `.ts/.tsx/.js/.mjs` for static and dynamic imports of the package, keep path, line and a 5-line snippet.
4. **Risk verdict** (pure domain policy, `domain/service`):
   - 🟢 **Low:** dev dependency, or transitive with zero direct imports; patch/minor bump; CI passing.
   - 🟡 **Medium:** direct prod dependency with patch/minor bump, or transitive prod dependency with a major bump.
   - 🔴 **High:** direct prod dependency with a major bump and imports in production code, or CI failing.

## 4. CODEOWNERS turn-state machine

Implemented in `domain/service` (`codeowners.go`, `turnstate.go`). Only PRs touching files the user owns enter the machine.

The turn is **derived when the workspace is read**, not stored. The stored facts are: the PR row (kept current by webhooks), the files it changes at its head commit (`pr_changed_files`, one row per PR, read from GitHub by `usecase/changedfiles`), the repository's cached CODEOWNERS rules, the reviews GitHub recorded (`pr_reviews`, one row per GitHub review id, from `pull_request_review` webhooks and the import backfill), and what the user did (snooze, claim, approval in the app). `service.DeriveReviewFacts` reads each reviewer's latest decision against the head commit, so a new push makes older reviews stale without any bookkeeping. `triage.GetWorkspaceSnapshot` evaluates ownership and calls `ComputeTurnState` for the reader, so CI, draft and conflict changes need no recomputation. A PR whose files are not known for its head commit is reported in `ownership_pending_pr_ids` and is never a turn.

```mermaid
stateDiagram-v2
    [*] --> HiddenGate: opened (draft / CI failing / conflicts)
    [*] --> AuthoredByMe: I wrote it (never my turn to review)
    HiddenGate --> WaitingOnMe: CI green, ready, touches my owned files
    WaitingOnMe --> TeammateApproved: fellow owner approves
    WaitingOnMe --> WaitingOnAuthor: I comment or request changes
    WaitingOnMe --> Snoozed: snooze until commit / CI
    WaitingOnAuthor --> WaitingOnMe: author pushes or replies
    Snoozed --> WaitingOnMe: new commit pushed
    WaitingOnMe --> ApprovedByMe: I approve
    ApprovedByMe --> MergedOrClosed: merged / closed
    TeammateApproved --> MergedOrClosed: merged / closed
    AuthoredByMe --> MergedOrClosed: merged / closed
```

A PR the reader wrote is never `WaitingOnMe`: it is `AuthoredByMe`. It comes back to its author as the **author's turn** when `service.AuthorTurnReasons` finds a reason on the head commit (changes requested, a reviewer's comment after the author's last reply, CI failing, conflicts, or approved and mergeable); the snapshot lists those in `inbox_author_turn`, whoever owns the files, and the notifier sends an `author` notification for each reason new on the head commit.

## 5. UX (Hive-inspired)

Visual source of truth: `design/references/` (Claude Design export; tokens ported to `frontend/src/styles.css`). Low mental load first: dim what isn't actionable, act in one click, cancel anything slow.

- **Sidebar perspectives:**
  - **Minha Vez** (CODEOWNERS inbox): PRs in `WaitingOnMe`, then "Sua vez como autor" (the user's own PRs back in their hands, with why), with toggles to peek at dimmed ones (teammate approved, waiting on author, draft, the user's own PR with its reviewers).
  - **Radar Dependabot:** open Dependabot PRs grouped by verdict (safe to batch merge / review blast radius / breaking), with "approve & merge selected".
  - **Seats de Repositórios:** one live tile per followed repo: open PRs, CI pulse, Dependabot queue.
  - **Linha do Tempo:** live webhook activity across followed repos.
- **Docked inspection drawer** (resizable):
  - **Dependabot PR:** verdict card, dependency path graph, release notes / CVE digest, blast-radius snippets.
  - **CODEOWNERS PR:** diff of owned files only, teammate review status, claim, approve / request changes / snooze.

## 6. Repository readiness (designed and built 2026-12-13)

The first slice of "Repository readiness & review signals" ([roadmap §13](roadmap.md#13-repository-readiness--review-signals)). Review bots (CodeRabbit, Copilot, Claude...) serve the PR author; PR Follower serves the reviewer. A repository's readiness checklist shows which of the things that make review work are in place, guides the team to add the missing ones, and is the catalog the later slices (bot reviews scoped to owned files, an optional "brief me" with an operator's API key) read. Every slice is an option the operator can rely on without it being forced: the checklist only reads, sends nothing out and needs no new GitHub permission.

**Items**, in order of impact. Each is `done`, `missing`, `unknown` (never guessed: a truncated tree, a refused read, nothing to judge from) or dismissed ("Não se aplica", shared by the repository's followers, with who and when, reversible):

1. `CODEOWNERS`.
2. Default branch protected: classic protection (`protected` on the branch) or an active ruleset requiring a pull request (`GET /repos/{o}/{r}/rules/branches/{b}`, Metadata read). A refused read is `unknown` with a permission hint.
3. CI workflows (`.github/workflows/*`).
4. Agent guidelines: `AGENTS.md`, `CLAUDE.md`, `.github/copilot-instructions.md`, `.cursorrules`.
5. AI review bot active: a review by a bot (`pr_reviews.reviewer_type = 'Bot'`, else the `[bot]` login suffix) on a PR in the last 30 days; `missing` when PRs had reviews but none by a bot; `unknown` when there were no reviews.
6. PR template.
7. `dependabot.yml`, only when the tree has a package manifest.
8. Linter config, only for the stacks the tree shows (JS/TS, Go, Python).

The catalog (key, path patterns, "applies only if", starter template) is Go data in `domain/service`; visible text is `readiness.item.<key>.*` in both locales. Starter templates, in English, exist only for agent guidelines, the PR template and `dependabot.yml`; the others link to GitHub's documentation.

**Detection.** One Git Trees call (`git/trees/<default-branch-sha>?recursive=1`) per check, matched in memory against the catalog; existence only, no file contents. A truncated tree falls back to listing the root and `.github/`, and deeper items are `unknown`. Protection costs one or two more calls. The bot item reads stored reviews when the workspace is read (no GitHub call). Reads use the GitHub App's token, a follower's token as fallback, like the CODEOWNERS refresh.

**Freshness.** Every check starts by reading the default branch (one call that gives both its `protected` flag and its head commit): when the head is still `checked_sha` the stored file items are kept and only protection (and the bot item) is re-evaluated, so re-queuing is cheap. A `push` to the default branch touching a catalog path (or truncated at 20 commits) re-queues the check, crediting the pusher; "Sincronizar" re-queues every followed repository; flipping a card re-queues it when `protection_checked_at` is over an hour old. No new webhook subscription.

**Storage** (one forward-only migration):
- `pr_reviews.reviewer_type TEXT NOT NULL DEFAULT ''` (GitHub's `user.type`; `''` = not known yet, filled by webhooks and sync from then on).
- `repository_readiness(repository_id, item_key, state, evidence_path)`: one row per item, upserted; an SSE event only when a state changed (ADR-0011).
- `repository_readiness_dismissals(repository_id, item_key, dismissed_by, dismissed_at)`: kept apart so a recheck never wipes the team's choices.
- `repository_readiness_checks(repository_id PK, status, attempts, claimed_at, finished_at, checked_sha, protection_checked_at, error_code)`: the queue, the freshness clock and the live status (`pending` / `checking` / `done` / `failed`); each status change publishes `repository.readiness_status`.
- `repository_readiness_checks.trigger_login` (migration 00017): who caused the queued check (the pusher, the user who asked), so the timeline credits them when the check runs later on any replica.

**Running checks** (ADR-0012). Never on the import's path: a follow is saved first and its check queued. A workspace load that finds repositories `pending` or without a check row starts a drain loop on that replica: claim up to 10 (a compare-and-set `UPDATE ... WHERE status = 'pending' ... RETURNING` per row, one SQL path for the SQLite tests and Postgres: a losing replica waits on the row lock, re-checks the guard and moves on, so a claim may return fewer than 10), check them two at a time, claim the next 10, until none is left; stop on `rate_limited` and resume after `retry_at`; a claim older than five minutes can be taken again. Nothing runs at boot, so an upgraded deployment fills its checklists over a few panel loads. Retries use full-jitter backoff (ADR-0006, 400/401/404/422 permanent); a check that still fails is `failed` with an ADR-0013 code, re-queued only by a push, a sync or "Verificar de novo".

**API** (followers of the repository only, 404 otherwise; identity from the session):
- The workspace snapshot carries per repository only the counts for the ring (`done`, `applicable`, `unknown`) and the check status.
- `GET /api/v1/repositories/{id}/readiness`: items, dismissals and check status, fetched when a card flips.
- `PUT` / `DELETE /api/v1/repositories/{id}/readiness/{item}/dismissal`: idempotent.
- `POST /api/v1/repositories/{id}/readiness/check`: re-queues, or joins the check already running.

**Events.** `repository.readiness_status` and `repository.readiness_updated` feed the live stream only; the timeline lists the item events. **Timeline** (`activity_events`, no notifications): an item dismissed or restored (by whom), an item done by a push (credited to the pusher: "AGENTS.md adicionado — @ana"), an item back to missing.

**UX: the seat card flips.**
- **PR face** (default): a new top line above the repository name. Left: an 18 px ring with "5/7 · 2 pendentes"; "✓ pronto" when complete; "verificando…" with a soft pulse while queued or checking (one state for the user); a grey "? não verificado" when the check failed. Never red. Right: a borderless gear in a thin circle (`aria-label` "Prontidão do repositório"). The gear and the ring flip the card. The "Sem CODEOWNERS" tag goes: it is item 1.
- **Readiness face:** the same top line in the same place (the full ring and the title on the left, a turn-back control where the gear was). On failure, a notice bar with the error's message and "Verificar de novo", which only re-queues the check (the request returns at once; the check itself runs in the background and is not cancellable): the bar then gives way to the "verificando…" state until the check ends; items keep their last state, marked as possibly stale. Missing items first in impact order, done ones collapsed into "N concluídos". Each row: state icon, title, a one-line "why" (from the reviewer's side) that opens on click, the primary "Criar no GitHub" (GitHub's new-file page prefilled with the starter template; the filename and "copiar template" if `value=` does not prefill), and "Não se aplica" with an undo toast and "dispensado por @x". An "Ajustes" group at the bottom is reserved for later per-repo switches.
- **Ring:** done / applicable. Dismissed items leave the denominator; unknown ones are left out and shown with "?". An item that becomes done live ticks itself off and the ring fills on both faces.
- **The flip:** the face keeps the card's size (it scrolls inside), so the grid never moves. About 600 ms: perspective on the grid, the card lifts above its neighbours (scale ~1.04, a growing shadow) and settles with a slight overshoot, its edge darkens past 90°, the gear makes a quarter turn, and flipping back reverses the turn. Esc flips back; focus moves to the heading of the face shown. Flip state is per card and per session. `prefers-reduced-motion` crossfades.
- **Only what is seen moves:** transform and opacity only; an `IntersectionObserver` per card plus `document.visibilityState`: an update off-screen or in a hidden tab jumps to its final state and is never replayed, and the pulse pauses.

**To verify on real GitHub while building it:** that GitHub's new-file page prefills content from `?value=`; that the app sees the branch's `protected` field with today's permissions; how Copilot's reviews arrive (`user.type`, login).

## 7. Bot reviews for the reviewer (designed and built 2026-12-14)

The second slice of "Repository readiness & review signals" ([roadmap §13](roadmap.md#13-repository-readiness--review-signals)). Review bots (CodeRabbit, Copilot, Claude...) leave findings as review threads written for the author; the reviewer opening the drawer wants to know, for the files they own, what the bots flagged and whether the author dealt with it. No AI here: condensing is text handling; an AI summary is the "brief me" slice.

**Turn rule: bots never move the turn.** A review by a bot (`PullRequestReview.IsBot()`) is skipped by the turn engine entirely: a bot's COMMENTED review on the head commit no longer hands the PR back to its author ("Sua vez como autor"), and a bot's approval or request for changes is no reviewer's decision. The readiness item "AI review bot active" still reads them. Shipped on its own, first (2026-12-14).

**Source: fetched when the drawer opens, never stored.** One GraphQL call per drawer open (`repository.pullRequest(number).reviewThreads(first: 100)` with `isResolved`, `resolvedBy { login }`, `isOutdated`, `path`, `line`, `comments(first: 1) { author { __typename login avatarUrl } body url }` and `comments { totalCount }`), kept only for threads whose first comment's author is a `Bot` (GraphQL logins carry no `[bot]` suffix, so the type is the only signal; code scanners such as CodeQL count too). Read with the reader's own token, like the drawer's changed files: the reader can always see the PR, and one call per open stays on their rate limit. No schema change, no new webhook subscription, no new permission (*Pull requests: read* covers review threads), nothing sent anywhere new. More than 100 threads shows the first 100 and says so. A query is a `POST`, so it retries only when GitHub says it was not processed (ADR-0011's `RetryNonIdempotent`: rate limits and `Retry-After`); any other failure reaches the drawer's "Tentar de novo". GraphQL's errors returned with a 200 (`NOT_FOUND`, `FORBIDDEN`, `RATE_LIMITED`) map to the same ADR-0013 kinds as REST's, so no new error code. GitHub Enterprise Server's endpoint (`<host>/api/graphql`) is derived from its REST base.

**API:** `GET /api/v1/repositories/{owner}/{name}/pulls/{number}/bot-findings`, beside the drawer's files (followers of the repository only, 404 otherwise; identity from the session). Answers `{"enabled": false}` when the operator switched the module off; otherwise `threads_total`, `truncated` and, per finding: bot login and avatar URL, severity, summary, full text, path, line, owned-by-reader, resolved (and by whom), outdated, reply count and GitHub URL. Ownership uses the reader's stored CODEOWNERS match, as the changed files do. The response is computed on each request; nothing is shared between replicas (ADR-0012).

**Condensing** (`domain/service`, pure and table-tested on real CodeRabbit, Copilot and Claude bodies):
- *Severity* (`high` / `medium` / `low`) from the markers a bot writes, as a small catalog read on public PRs in December 2026: CodeRabbit's "Critical/Major/Minor/Trivial" line (and its older "⚠️ Potential issue" / "🧹 Nitpick"), Codex's `P0`–`P3` badge, a leading `[P2]` (Claude), and a coloured word ("🟡 Medium ·", "🟡 Medium (Category):", Sourcery and heydeer). Copilot and Claude usually mark none: no tag, never a guess.
- *Summary*: the first sentence of the body after dropping HTML comments, `<details>` blocks (CodeRabbit's "prompt for AI agents"; a finding wrapped whole in one, as gitar's, is unwrapped with its summary as the title), suggestion and code fences, a footer after `---` (Claude's "Generated by"), images and markdown marks; an ellipsis does not end the sentence; capped at 140 characters at a word.
- *Full text*: the same cleanup without the cap, rendered as plain text (no HTML from GitHub reaches the panel).

**UX: a "Revisões de bots" section in the drawer**, after the human reviews:
- *Loading:* the PR's last result in the SPA's store shows at once and refreshes quietly; with nothing cached, a skeleton of three lines. The store reads again when the open PR gets a new review (a bot may have just reviewed); a failed refresh keeps the cached answer.
- *Error:* "Não foi possível carregar as revisões dos bots" with the ADR-0013 message for the code and "Tentar de novo"; the rest of the drawer is unaffected.
- *Empty:* "Nenhum bot revisou este PR" (or the section is hidden when the module is off).
- *Order:* unresolved findings on files the reader owns, open; then collapsed groups "N em outros arquivos" and "N resolvidos ou desatualizados".
- *Each row:* the bot's avatar (its GitHub icon; a generic bot glyph if none), severity tag, one-line summary, `path:line`, "resolvido por @x" / "desatualizado" tags, reply count; a click expands the full text, and "Abrir no GitHub" opens the thread.

**Operator switch:** on by default, since it costs nothing and sends nothing out; `BOT_REVIEWS_ENABLED=false` turns it off (no GitHub call, the section hidden), documented in `production-setup.md` and the upgrade guide. Avatars load from `avatars.githubusercontent.com`, which the panel's future Content-Security-Policy must allow.

**Verified on real GitHub (2026-12-14, public PRs):** Copilot's, CodeRabbit's and Claude's threads all arrive with `author.__typename = "Bot"` and logins without `[bot]` (`copilot-pull-request-reviewer`, `coderabbitai`, `claude`); the severity markers above are the ones they write today; the condenser was run over 60 real bot threads from 12 bots. Still to see in a deployment: the call made with a GitHub App user token (the check used a CLI OAuth token).

## 8. "Brief me" (designed 2026-12-14)

*Slices 1 (Anthropic) and 2 (OpenAI-compatible) built 2026-12-14, slices 3 (OpenCode) and 4 (Gemini) 2026-12-15; each awaits its check against a real API ([roadmap §13](roadmap.md#13-repository-readiness--review-signals)).*

The third slice of "Repository readiness & review signals" ([roadmap §13](roadmap.md#13-repository-readiness--review-signals)). A reviewer opening the drawer asks for a short AI briefing of the PR from their side: what changed in the files they own, what the conversation and the bots already raised, what the repository's own rules ask a reviewer to check. Unlike every earlier slice, this one **sends company code to a third party**, so it is off unless the operator configures a provider, a team can keep a repository out of it, and the drawer says what is sent and where before the first click.

**Providers, one per build slice.** The operator picks one provider for the deployment; the reader never chooses. Each provider is one adapter behind a `port.BriefModel` (`Brief(ctx, BriefPrompt) (BriefText, error)`), built and verified on its own, in this order:
1. **Anthropic** (Messages API, `x-api-key`, default model `claude-sonnet-5-5`), together with everything below that is not provider-specific.
2. **OpenAI-compatible** (Chat Completions, `Authorization: Bearer`, `BRIEF_BASE_URL` required): OpenAI itself, Azure OpenAI or LiteLLM gateways, a self-hosted vLLM or Ollama. This is the path for a company that must keep code inside its own network.
3. **OpenCode** (OpenCode console inference, `https://opencode.ai/inference`, Bearer token): the Chat Completions adapter with its base URL filled in (`/inference/openai/v1`, where every paid text model is served), room for reasoning tokens on top of the answer's limit, and a probe of its own. `BRIEF_MODEL` is required, `BRIEF_BASE_URL` is refused (one address), free models are turned down (403 outside OpenCode's client, and several train on requests). The Go subscription is left out: it has another base URL, requires a session header and is meant for coding agents.
4. **Gemini** (`generativelanguage.googleapis.com/v1beta/models/<model>:generateContent`, `x-goog-api-key`, `system_instruction`, default model `gemini-3.8-flash`), with room for thinking tokens on top of the answer's limit. A wrong key is a 400 with reason `API_KEY_INVALID`, not a 401. The docs ask for a project with billing on: Google may train on what an unpaid one sends.

The drawer's brief footer has "Pedir outro provedor": GitHub's new-issue page on this project with a `provider-request.yml` issue form (provider, API docs link, whether it is self-hosted, why), so requests arrive in one shape. It ships with slice 1.

**Configuration** (documented in `production-setup.md`, the AWS and Floci guides and the upgrade guide; the key is a secret, never logged):
- `BRIEF_PROVIDER`: `anthropic` | `openai` | `opencode` | `gemini`; unset means off (no provider call, and the drawer has no "Resumo" section).
- `BRIEF_API_KEY`, `BRIEF_MODEL` (a per-provider default), `BRIEF_BASE_URL` (required for `openai`, refused for `opencode`, optional otherwise; lets Anthropic and Gemini go through a gateway too).
- `BRIEF_DAILY_LIMIT_PER_USER` (default 30 generations; a cache hit is free), `BRIEF_MAX_INPUT_BYTES` (default 200 KB of prompt).

**Configuration check and provider status.** Naming a provider proves nothing: the key may be refused, the model may not exist, the gateway may be unreachable. Three layers make a wrong setting visible before a reviewer clicks, and none of them takes the panel down: briefs are optional, so a broken brief setting turns briefs off and says why, while everything else keeps working.
1. **Static check at startup** (pure, table-tested, in `infrastructure/config`): every `BRIEF_*` variable is read together and **every** problem is reported at once, each with its fix. An unknown provider lists the valid ones and the closest match ("`antropic`: did you mean `anthropic`?"); a key without a provider says briefs are off and why; a provider without a key; a model or base URL without a provider; a base URL that does not parse, or that uses `http` to anything but localhost, a private address or an internal host name (a single label, `*.svc.cluster.local`, `*.internal`); a number that does not parse or is out of range. A key whose prefix belongs to another provider (`sk-ant-` with `gemini`) is a warning only, since gateways issue their own keys. Any error sets the state to `misconfigured`.
2. **Live probe** (cheap authenticated reads that spend no model tokens, per provider: Anthropic `GET /v1/models/{model}`; OpenAI-compatible `GET /models`, then looks for the model in the list; Gemini `GET /v1beta/models/{model}`; OpenCode `GET /console/api/v2/me` for the key, because its model list answers 200 to a wrong one, then `GET /inference/openai/v1/models` for the model). It proves at once that the provider is reachable, the key is accepted and the model exists, giving `ready`, `key_refused`, `model_not_found` or `unreachable`. It runs after startup, then every 30 minutes, claimed by one replica at a time with a compare-and-set on the status row (the same SQL on SQLite and Postgres). A real generation answered with "key refused" or "model not found" moves the state at once, so a revoked key shows up without waiting for the next probe. The probe is a `GET`, retried with `resilience.Retry`.
3. **`server -check-config`**: runs the static check and the probe, prints the report and exits non-zero on any error. Devops runs it as a one-off task before rolling out a new key.

**State is shared, per configuration.** `brief_provider_status(config_fingerprint PK, provider, model, host, key_hint, state, problems, checked_at, next_check_at, claimed_by, claimed_at)`. The fingerprint is a SHA-256 of provider, model, base URL and key, so during a rolling deploy each replica reads the row for the settings it is actually running. `key_hint` holds the key's last four characters only. `problems` holds codes, never text: each one is phrased in both locales.

**Showing which provider is used.**
- **At startup, one log line:** `brief: provider=anthropic model=claude-sonnet-5-5 host=api.anthropic.com key=…XYZ4 state=ready` (or the list of problems).
- **`GET /api/v1/brief/status`** (any signed-in user): `state`, `provider`, `model`, `host` (never the full base URL, which may name internal paths, and never the key), `checked_at` and the problem codes. The drawer reads it once per session and again on the `brief.status_changed` SSE event, published only when the state changes (ADR-0011).
- **In the drawer**, the "what is sent and where" line names the provider and model from that status, so it always matches what the server is running. When the state is not `ready`, the section says "Resumo indisponível" with the problem in the reader's language and a one-line hint to pass on, for example "A chave foi recusada pelo provedor: peça para quem opera o painel conferir `BRIEF_API_KEY`." There is no admin role, so readers are the ones who notice and pass it on.
- Each generated brief stores its provider and model, so a brief made before a provider change still says which provider made it.

**What is sent** (the answer to "where may company code go": to the one provider the operator set, and only this):
- The PR's title, description, author, base and head branches, and the list of every changed file's name with its counts.
- **The patches of the files the reader owns** (their stored CODEOWNERS match, as the drawer's files use), largest-first trimmed to fit `BRIEF_MAX_INPUT_BYTES` and saying so; other files' patches never.
- **The conversation:** conversation-tab comments, review bodies with their state, and review threads with their replies (human and bot, bot findings condensed by the §7 condenser), read live in one GraphQL call with the reader's token, like the bot findings. Nothing of it is stored by this call (the separate roadmap item about storing conversation comments for the turn engine stays separate).
- **The repository's rule files**, from the readiness catalog's evidence paths (agent guidelines, PR template), read at the **base** branch so a PR cannot rewrite the rules that brief its own review; 32 KB each at most.

Everything from the PR is untrusted: the prompt fences it as data, the model gets no tools, and the brief is advisory text only. The drawer labels it "Gerado por IA — confira antes de decidir".

**Output.** The model is asked for JSON with fixed fields, each a short list of plain-text lines: `summary` (one or two sentences), `your_files` (what changed in the reader's files), `risks`, `open_threads` (unanswered questions and unresolved findings), `rule_checks` (what the repository's rules ask that this PR touches), `questions` (what the reader might ask the author). Parsing is lenient: unknown fields are dropped, a body that is not JSON is shown as a single plain-text block. No HTML or markdown from the model reaches the panel. The brief is written in the reader's locale (`pt-BR` or `en-US`).

**Generation and cache** (ADR-0012: any replica serves any request):
- `POST /api/v1/repositories/{owner}/{name}/pulls/{number}/brief` generates; `GET` returns the cached brief or `{"enabled": false}` / `{"repository_disabled": true}`. Followers only, 404 otherwise; identity from the session.
- `pr_briefs(pull_request_id, head_sha, owned_files_hash, locale, status, body, provider, model, input_bytes, trimmed, created_by, created_at, error_code, provider_host)`, unique on the first four columns. The panel names the provider and the host of each brief; `openai` reads as OpenAI only on `api.openai.com`, and as an OpenAI-compatible API anywhere else. A generation claims its row with a compare-and-set (`status = 'generating'`); a second click on any replica joins it and gets the result through a `pull_request.brief_ready` SSE event. A claim older than five minutes may be taken again.
- A reader whose owned files and locale match someone else's brief for the same head gets it for free. The brief shows the commit and time it was made for; it is marked stale when the head moved or a review arrived after it, and "Gerar de novo" makes a new one. The old one stays until the new one is stored, so a cancel, a provider failure or a replica that goes away leaves it in place.
- Cancellable end to end (ADR-0007: `AbortSignal`, `X-Operation-ID`); a cancelled generation releases its claim. The provider call is a `POST`, so `resilience.RetryNonIdempotent` retries only on rate limits and `Retry-After`; 400/401/404/422 are permanent.
- **Errors** (ADR-0013's rule carried to the provider, see ADR-0018 below): the provider adapter turns each answer into an `entity.ErrBrief*` kind, never a bare error. New API codes `brief_off`, `brief_misconfigured`, `brief_key_refused`, `brief_model_not_found`, `brief_provider_unavailable` (down, unreachable, or no usable answer), `brief_provider_busy` (overloaded or rate-limited past retries, with `retry_at` only when the provider gave a time), `brief_prompt_cut` (the operator's own server read only part of the prompt, seen from the tokens it reports), `brief_no_credits` (the provider account has no credits or reached its spend limit; only a generation finds out, so the provider state stays `ready`), `brief_daily_limit`, `brief_repository_disabled`, each in `KNOWN_CODES` with `actions.error.<code>` in both locales.

**Per-repository switch.** The readiness face's reserved "Ajustes" group gets "Resumos por IA" (shown only when a provider is set): on by default, and any follower can turn it off. `repository_brief_optouts(repository_id, disabled_by, disabled_at)` stores it, `PUT`/`DELETE /api/v1/repositories/{id}/brief-optout` sets it idempotently, and turning it off or on goes on the timeline with who did it. While it is off, the API refuses to generate for that repository and the drawer says the team turned it off.

**UX: a "Resumo" section at the top of the drawer.**
- *Before the first brief:* one line saying what will be sent and where ("Envia o diff dos seus arquivos, a conversa e as regras do repositório para Anthropic (claude-sonnet-5-5)") and the "Gerar resumo" button.
- *Generating:* a skeleton with "Cancelar"; other readers who join see the same state.
- *Ready:* the summary first, then the non-empty groups in this order: seus arquivos, riscos, pendências na conversa, regras do repositório, perguntas para o autor. The footer shows the commit and time (with the date when it was not made today), "trecho cortado" when trimmed, the provider and model, "Gerar de novo" and "Pedir outro provedor". A stale brief keeps showing with a "desatualizado" tag.
- *Error:* the ADR-0013 message and "Tentar de novo". The rest of the drawer is unaffected.

**ADRs these flows touch** (each checked in every slice's PR, with the evidence in its description):
- **0001 Inward dependencies:** `port.BriefModel` and `port.BriefStatusStore` in `domain/port`; building the prompt, trimming it to size and parsing the answer are pure functions in `domain/service`; `usecase/brief` orchestrates; one adapter per provider under `adapter/briefmodel/<provider>`; config parsing in `infrastructure/config`. Frontend: the `BriefGateway` token in `domain/gateways`, the store in `application/stores`, bound in `app.config.ts`.
- **0002 Test first:** each piece starts as a failing test. Adapters are tested against `httptest` servers that replay responses recorded from the real API, each probe outcome included; the config check is a table of every problem above; every new store, gateway and component gets its `.spec.ts`.
- **0004 Forward-only migrations:** one new migration for `pr_briefs`, `brief_usage`, `brief_provider_status` and `repository_brief_optouts`, with `IF NOT EXISTS`; queries in `queries.sql`, then `sqlcgen` regenerated. The SQL is the same on SQLite and Postgres, and Postgres concurrency tests cover the claims.
- **0005 Zero clone:** rule files come from the contents API at the base commit, patches from the PR files API; nothing touches the disk.
- **0006 Retry with full-jitter backoff:** probes use `resilience.Retry`; the generation (`POST`) uses `RetryNonIdempotent`; 400/401/404/422 are `Permanent`; an in-memory `SingleFlightGroup` dedupes same-key generations on one replica before the Postgres claim dedupes across replicas.
- **0007 Cancellable end to end:** the SPA sends an `AbortSignal` and an `X-Operation-ID`; a cancel that reaches another replica goes through `port.ReplicaBroadcast` to the replica holding the call; `ctx.Err()` is checked before each GitHub read and before the provider call; a cancelled generation releases its claim and is not counted against the daily limit.
- **0008 English code, pt-BR UI:** the prompt and code are English, the answer is asked for in the reader's locale, and every visible string and problem code has a key in both locale files.
- **0009 Angular shape:** OnPush, signals, `@if`/`@for`; the Resumo section is split into sub-components (status line, brief groups, footer) under 220 lines each; the "Resumos por IA" switch goes in the readiness face's "Ajustes" group.
- **0010 Identity from the session:** `created_by`, the daily limit and the switch's author come from `currentUser(r)`; GitHub reads use the reader's token; briefs, the switch and status are behind `RequireSession`, and briefs and the switch are for followers only.
- **0011 Idempotent:** `pr_briefs` is upserted by its natural key; `brief_usage` rows are keyed by the generation's run id (so a retried request counts once); the switch is `PUT`/`DELETE` and logs a timeline event only when it actually changed; `brief_ready` and `brief.status_changed` fire only on a real change.
- **0012 Any replica serves any request:** generation claims, usage, provider status and switches all live in Postgres; claims are compare-and-set and carry a run id (no heartbeat: a claim older than five minutes, a minute past the longest provider call, may be taken and reads as a failed brief); the in-memory single-flight has its `replica-local:` note.
- **0013 Acknowledged failures:** applied to the provider through ADR-0018. A failed generation leaves a note with a recovery action ("Tentar de novo", or when to retry), and the rest of the drawer keeps working.
- **0017 Notifications:** a brief creates no notification; `brief_ready` is a live-stream hint only, and switch changes are timeline activity, which the notifier ignores.

**New ADR-0018, "Company code leaves only to the operator's AI provider"** (written in slice 1, test first, with its gate in `adrcheck`):
1. Code and PR content may leave the deployment only through `port.BriefModel`, to the one provider the operator configured. Provider host names and AI SDK imports appear only under `adapter/briefmodel/`.
2. The prompt includes only what §8 "What is sent" lists. The prompt builder in `domain/service` is the one place that decides it, and a test pins its inputs.
3. Every provider adapter wraps each failure in an `entity.ErrBrief*` kind (ADR-0013's rule) and ships a probe. The gate checks that every adapter implements `Probe`, has a probe test for each outcome, and that every brief code is in `KNOWN_CODES` in both locales.
4. A brief setting that is wrong or out of reach turns briefs off and reports why. It never stops the API from starting.

**Build slices** (each its own PR with `make check` green): (1) core + ADR-0018 and its gate + the configuration check and provider status + Anthropic + the per-repository switch + the issue form; (2) OpenAI-compatible; (3) OpenCode; (4) Gemini. Each provider slice adds its adapter and probe, its provider name in the config check, its docs, and contract tests against recorded responses. Each is also checked once against the real API before its roadmap item is ticked.

## 9. Status

What is done and what is open, by module: [`roadmap.md`](roadmap.md). Tick items off there in the PR that finishes them.
