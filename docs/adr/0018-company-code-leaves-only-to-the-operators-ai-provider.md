# ADR-0018: Company Code Leaves Only to the Operator's AI Provider

## Status
Accepted (2026-12-14). Builds on ADR-0001 (inward dependencies), ADR-0006 (retry), ADR-0011 (idempotent integrations), ADR-0012 (any replica serves any request) and ADR-0013 (acknowledged and recoverable failures). Design: [`implementation-plan.md` §8](../implementation-plan.md#8-brief-me-designed-2026-12-14).

## Context
"Brief me" asks an AI model for a short briefing of a PR from the reader's side. It is the first feature that sends company code (patches, the PR conversation, the repository's rule files) to a third party. Until now everything PR Follower read stayed inside the deployment and GitHub.

Three things can go wrong. Code can leak somewhere nobody chose: a second SDK pulled in by a later feature, a prompt assembled in a handler that adds "just one more file", a provider host typed into a use case. A wrong setting can go unnoticed: naming a provider proves nothing, the key may be refused or the model may not exist, and the first to find out would be a reviewer clicking a button. And a provider failure can surface as an unexplained error, which ADR-0013 already forbids for GitHub.

## Decision
1. **One door.** Code and PR content leave the deployment only through `port.BriefModel`, to the one provider the operator configured (`BRIEF_PROVIDER`). Provider API hosts and AI SDK imports appear only under `backend/internal/adapter/briefmodel/`, one package per provider. Adapters use `briefmodel.Client`, which never follows a redirect: one would carry the code to a host the operator did not choose.
2. **One place decides what is sent.** The prompt holds only what §8 "What is sent" lists: the PR's metadata and file list, the patches of the files the reader owns, the conversation, and the repository's rule files read at the base branch. `service.BuildBriefPrompt` in `domain/service` is the only code that builds an `entity.BriefPrompt`, and its tests pin those inputs. PR content is fenced as untrusted data and the model gets no tools.
3. **Every failure has a kind, every provider a probe.** Each adapter wraps every failure in an `entity.ErrBrief*` kind (key refused, model not found, provider unavailable with an optional retry time), as ADR-0013 asks of GitHub. Each adapter implements `Probe`, authenticated reads that spend no model tokens and prove the key and the model (a model list that answers any key proves nothing about the key), and has a test for each probe outcome. Every brief API code is in the SPA's `KNOWN_CODES` with `actions.error.<code>` in both locales.
4. **A wrong setting turns briefs off; it never stops the server.** The static check (`config.CheckBriefSettings`) reports every problem at once with its fix and cannot fail startup; the live probe records `ready`, `key_refused`, `model_not_found` or `unreachable` in Postgres per configuration fingerprint; `server -check-config` lets devops run both before a rollout.
5. **Teams can opt a repository out**, and the drawer says what is sent and where before the first click.

## Consequences
- **Positive:** where company code may go is answerable by reading one port, one prompt builder and one adapter per provider; a reviewer of a later PR sees at once if code starts leaving another way.
- **Positive:** a revoked key or a mistyped model shows in the drawer, the status endpoint and the startup log before anyone clicks.
- **Negative:** each new provider costs its own adapter, probe, tests and docs; a gateway that speaks a known API (`BRIEF_BASE_URL`) is the cheap path.
- **Negative:** the host and SDK scan is textual: a host built from pieces at runtime would slip past it, so review still matters.

## Compliance & Automated Gate
`adrcheck.ValidateRepository` fails when a Go file in `backend/` outside `adapter/briefmodel/` (tests excepted) imports an AI SDK or names an AI provider's API host; when a file outside `domain/service` builds a non-empty `BriefPrompt`; when a package under `adapter/briefmodel/` has no `Probe` method, no probe test, a test file that does not name each probe outcome (`ErrBriefKeyRefused`, `ErrBriefModelNotFound`, `ErrBriefProviderUnavailable`), or builds an error with `errors.New` or `fmt.Errorf` without `%w`; when a brief API code is missing from `KNOWN_CODES` (ADR-0013's gate then requires its `actions.error.<code>` in both locales); and when `CheckBriefSettings` returns an `error`.
