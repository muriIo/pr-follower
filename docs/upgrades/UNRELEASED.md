# Upgrading to vX.Y.Z

From **v0.3.0**. `/bump-version` replaces `vX.Y.Z` and `X.Y.Z` in this file with the release's version when it cuts the release. Each pull request that changes something an operator must act on or will notice adds its steps below ([`README.md`](README.md)).

## Before you start

## Required steps

## Optional steps

## Behaviour changes

- **Reviewer type stored (no action needed).** Migrations `00016` and `00017` add a column with a default to `pr_reviews`, create the tables of the repository readiness checklist and add `trigger_login` to its check queue; they run on their own when the server starts. Bot reviewers are now recognised by the account type GitHub reports, for reviews read from now on. Older reviews fall back to the `[bot]` login suffix until the next "Sincronizar".

- A PR is never "waiting on your review" for the person who wrote it, even when CODEOWNERS gives them its files: it shows dimmed in Minha Vez as "✍️ Seu PR" and no longer sends them "review requested".
- Minha Vez has a new section, **Sua vez como autor**, listing your own PRs that came back to you (changes requested, a reviewer's comment, CI failing, conflicts, or approved and ready to merge); they count in the Minha Vez badge. A new notification kind with the same name tells you once per reason and has its own switch in the notification settings. The server adds a column to `notification_watches` on start (migration 00015); nothing to configure.

- The API image is built with Go 1.27.5, which fixes standard-library advisories in `net/http`, `mime/multipart` and `encoding/json` (`GO-2026-7037`, `-7038`, `-7039`, `-7049`, `-7051`, `-7052`; details in [`docs/security.md`](../security.md)). Deploying the new images is enough; nothing to configure.

## Check that it worked

## Roll back

- The previous release runs on this database as is: it ignores the `notification_watches.author_turn` column that migration 00015 adds.
