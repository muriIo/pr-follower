# Upgrading to vX.Y.Z

From **v0.4.0**. `/bump-version` replaces `vX.Y.Z` and `X.Y.Z` in this file with the release's version when it cuts the release. Each pull request that changes something an operator must act on or will notice adds its steps below ([`README.md`](README.md)).

## Before you start

## Required steps

## Optional steps

## Behaviour changes

- **Each repository card has a sync button**, beside the gear: it brings only that repository in line with GitHub. "Sincronizar" at the top still syncs all of them. New route: `POST /api/v1/repositories/{id}/sync`.
- **"Brief me" says when the AI provider account has no credits** or reached its spend limit, instead of "did not answer just now". Adding credits is enough; no restart. `state=ready` and `server -check-config` still do not check the balance.
- **"Brief me" says when the AI provider is overloaded** or limiting requests, with a time to try again only when the provider gives one. The API code is `brief_provider_busy`, which used to be `brief_provider_unavailable`.
- **A brief the provider refuses is logged**: a warning `brief: the provider made no brief` with the provider, model, host, code and the provider's explanation, without the key or the prompt.

## Check that it worked

## Roll back
