# Upgrading to vX.Y.Z

From **v0.3.0**. `/bump-version` replaces `vX.Y.Z` and `X.Y.Z` in this file with the release's version when it cuts the release. Each pull request that changes something an operator must act on or will notice adds its steps below ([`README.md`](README.md)).

## Before you start

## Required steps

## Optional steps

## Behaviour changes

- The API image is built with Go 1.27.5, which fixes standard-library advisories in `net/http`, `mime/multipart` and `encoding/json` (`GO-2026-7037`, `-7038`, `-7039`, `-7049`, `-7051`, `-7052`; details in [`docs/security.md`](../security.md)). Deploying the new images is enough; nothing to configure.

## Check that it worked

## Roll back
