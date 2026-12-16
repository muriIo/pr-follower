# Production Setup

Step-by-step runbook for putting PR Follower on a public domain: from nothing to a verified deploy, then how to run it. Last checked against the code on 2026-11-17 (`main` with the release workflow). The sign-in model is [ADR-0010](adr/0010-github-only-identity-and-installation-scoped-access.md). Update this file in the PR that changes an env var, a route or the deploy shape.

Installing it for the first time? [`INSTALL.md`](../INSTALL.md) is the short, cloud-agnostic path with ready files (Docker Compose, Kubernetes); this runbook is the detail behind each of its steps.

Work through the sections in order: each one uses what the previous ones produced. Deploying on AWS? [`aws-setup.md`](aws-setup.md) maps these steps to AWS services (and explains the choices); it reuses §2, §4–5, §10–11 and §13 from here.

| Placeholder | Meaning |
|---|---|
| `app.example.com` | Your production domain. |
| `REGISTRY` | `ghcr.io/muriio` for the published images (§7), or your own registry if you build them yourself. |
| `TAG` | The release version you deploy, e.g. `0.1.0` (§7). |
| `/opt/pr-follower` | The deploy directory of the single-host example (§9). |

## 0. Before you start

### What you need

- A domain or subdomain you control, and access to its DNS.
- A host or container platform that runs Linux images and reaches the internet over HTTPS.
- A TLS-terminating reverse proxy or load balancer (Caddy, nginx, Traefik, a cloud load balancer…) with a publicly trusted certificate: GitHub refuses to deliver webhooks to an untrusted one.
- PostgreSQL 17 or newer (tested on 17; works on 18) with automated backups, preferably managed.
- A secret manager (1Password, Vault, a cloud secret manager…) for the secrets created in §2 and §5.
- On GitHub: an organization where you are an **owner** (recommended) or your personal account, to own the app; and a throwaway test repository for §11.
- Only if you build the images yourself (§7.2): Docker and this repository, with `make check` passing.

### Readiness

Open items in [`roadmap.md`](roadmap.md) that matter in production. None blocks a deploy, but know them before users arrive:

- [x] **Verified against real GitHub** (2026-11-16, [`real-github-verification.md`](real-github-verification.md)); what is still unverified is listed in the roadmap.
- **Several API replicas** are supported (§13.10, ADR-0012) and were run as two processes behind one proxy; a cancel landing on the other replica is covered by tests only. They may start together: migrations take a database lock (ADR-0016).
- **No periodic resync.** Webhooks lost while the API was down are not fetched on their own: redeliver them (§13.1) or users click **Sincronizar**.
- **Expired sessions are never purged** automatically: §13.6 has the SQL.
- **Failed Dependabot analyses** show in the Radar as "Análise falhou" with the reason and a retry; the reason is also logged.
- **CI** runs `make check` on every PR, and a release is published only from a commit merged by a PR whose CI passed (§7). Run it yourself before a build from a local checkout (§7.2).

Sign-in, sessions, token encryption and webhook verification are production-ready.

## 1. Understand the shape

```
browser ───┐
           ├─ https ─▶ TLS proxy ─ http ─▶ panel (nginx :8080) ─ /api/* ─▶ api (Go :8080) ─▶ Postgres 17+
GitHub ────┘           (public)            serves the SPA                       │
(webhooks)                                                                      └─ https ─▶ github.com
                                                                                           api.github.com
                                                                                           codeload.github.com
```

- **panel** (`pr-follower-panel`, nginx, UID 101) serves the Angular app and proxies `/api/*` to the API (`API_UPSTREAM`), with an unbuffered location for the live event stream. Browsers and GitHub only ever talk to this one origin, which is what makes the session cookie work.
- **api** (`pr-follower-api`, Go, UID 10001) is the only component that talks to Postgres and GitHub. It needs no public port.
- **Postgres** holds all state (§13.7). Migrations are embedded in the API and run every time it starts, before it listens.
- **TLS** terminates in front of the panel; the panel listens on plain HTTP 8080.
- **Network.** The API needs outbound HTTPS to `github.com` (sign-in), `api.github.com` (REST) and `codeload.github.com` (repository tarballs). If you filter inbound traffic by source, allow GitHub's webhook ranges (`hooks` in `https://api.github.com/meta`) as well as your users.

The API also works in the background, in-process:

| Work | Behaviour |
|---|---|
| Dependabot analysis | 2 workers, up to 256 queued, 2 minutes per PR. Only with the GitHub App credentials. |
| Sync ("Sincronizar") | One background job per user, kept in Postgres (`sync_jobs`) so any replica reports or cancels it. The replica running it records a heartbeat every second; a job silent for 15 s (its replica stopped) is reported as interrupted and can be run again. A repository card's own sync button is one plain request for that repository, with no job behind it. |
| Activity (timeline, live stream) | Stored in Postgres. Replicas wake each other with `LISTEN/NOTIFY`, with a 5 s poll as a safety net. Events older than 7 days are pruned hourly. |
| Installation tokens | Exchanged with the app's private key, cached, renewed 5 minutes before they expire (they last 1 hour). |

**Any number of API replicas** can serve the same users: activity, sync jobs and cancel requests go through Postgres (ADR-0012). §13.10 lists what running more than one takes.

## 2. Generate the secrets

Generate these once, on a trusted machine, and put each one straight into the secret manager under a clear name.

| Secret | Command | Used in |
|---|---|---|
| Webhook secret | `openssl rand -hex 32` | The app's webhook (§4.4) and `GITHUB_WEBHOOK_SECRET` |
| Token encryption key | `openssl rand -base64 32` | `TOKEN_ENCRYPTION_KEY` |
| Database password | `openssl rand -base64 32 \| tr -d '/+='` | The Postgres role (§3) and `DATABASE_URL` |

The database password command drops `/`, `+` and `=`, so the password needs no escaping inside a URL.

The token encryption key must decode to exactly 32 bytes: `printf '%s' 'THE_KEY' | base64 -d | wc -c` prints `32`. It encrypts every stored GitHub token; losing or changing it signs every user out (§13.5).

GitHub produces the rest in §5: the client secret and the app's private key.

## 3. Prepare Postgres

1. Create a PostgreSQL **17 or newer** instance (17 is what the dev stack and CI use; 18 also runs in production) on a private network the API can reach. Turn on automated backups with point-in-time recovery.
2. Create the role, and a database **owned by it**. Since Postgres 15 only the database owner may create tables in `public` by default, and the API creates its tables on first start:

   ```sql
   CREATE ROLE prfollower LOGIN PASSWORD 'the database password from §2';
   CREATE DATABASE pr_follower OWNER prfollower;
   ```

   A managed service's console does the same; what matters is that `prfollower` owns `pr_follower`.
3. Build the connection string. Recommended:

   ```
   postgres://prfollower:PASSWORD@DB_HOST:5432/pr_follower?sslmode=verify-full&sslrootcert=/run/secrets/db-ca.pem
   ```

   - `sslmode=verify-full` encrypts the connection **and** checks that the server's certificate chains to your provider's CA and names `DB_HOST`. Mount the provider's CA file into the API container at the `sslrootcert` path, readable by UID 10001 (it is public, not a secret: a ConfigMap on Kubernetes). On AWS RDS: [`global-bundle.pem`](https://truststore.pki.rds.amazonaws.com/global/global-bundle.pem) for any commercial region, or the smaller per-region bundle (`https://truststore.pki.rds.amazonaws.com/<region>/<region>-bundle.pem`); see [`aws-setup.md`](aws-setup.md) §7.
   - `sslmode=require` only encrypts: it accepts any certificate, so whoever can intercept the traffic can pose as the database. Use it only where you cannot mount the CA file.
   - Use a **direct** connection or a session-mode pooler. The API keeps one connection open for `LISTEN`, which a transaction-mode pooler (PgBouncer `pool_mode = transaction`) does not carry: live updates would then only arrive through the 5 s poll.
   - Budget connections: up to `DB_MAX_OPEN_CONNS` (default 25), plus 2 for `LISTEN`, per API replica. Lower `DB_MAX_OPEN_CONNS` on small plans.
4. Check it from a machine on that network:

   ```bash
   psql 'postgres://prfollower:PASSWORD@DB_HOST:5432/pr_follower?sslmode=verify-full&sslrootcert=ca.pem' -c 'select version()'
   ```

Don't run migrations by hand. The API applies the forward-only migrations ([ADR-0004](adr/0004-forward-only-goose-migrations-and-sqlc.md)) at start, holding a Postgres advisory lock while it does ([ADR-0016](adr/0016-migrations-take-an-advisory-lock.md)), so replicas starting together migrate once; `SELECT max(version_id) FROM goose_db_version;` shows the applied version afterwards.

## 4. Create the production GitHub App

Use a separate app for production. Keep your dev app (callback on `localhost`) for development, so the production client secret and private key never sit on a laptop.

### 4.1 Choose the owner

Create the app under the **organization** that runs PR Follower, so it does not depend on one person's account: open `https://github.com/organizations/<org>/settings/apps/new` (in the menus: **Organization → Settings → Developer settings → GitHub Apps → New GitHub App**). Org owners can make other members **App managers**. A personal app works the same way: `https://github.com/settings/apps/new`. The `…/settings/installations` page lists the apps *installed* on an account, not the apps it owns, and has no way to create one.

### 4.2 Basic information and sign-in

| Field | Value | Why |
|---|---|---|
| GitHub App name | `PR Follower` (unique on GitHub, max 34 characters) | Shown when users install and authorize it. |
| Description | One line on what it does | Shown on the install page. |
| Homepage URL | `https://app.example.com` | Required. |
| Callback URL | `https://app.example.com/api/v1/auth/github/callback` | Must equal `PUBLIC_URL` + `/api/v1/auth/github/callback` character for character. Add only this one. |
| Expire user authorization tokens | ✅ on | Users get 8-hour tokens and a refresh token; the API refreshes them. |
| Request user authorization (OAuth) during installation | ❌ **off** | When on, GitHub sends installers to the Callback URL without our login state (they land on `state_mismatch`) and disables the Setup URL. |
| Enable Device Flow | ❌ off | Not used. |

### 4.3 Post installation

| Field | Value | Why |
|---|---|---|
| Setup URL | `https://app.example.com/` | GitHub returns installers here with `installation_id`, and the app opens the import screen on that account. |
| Redirect on update | ✅ on | The same return after someone adds or removes repositories on an installation. |

### 4.4 Webhook

| Field | Value |
|---|---|
| Active | ✅ on |
| Webhook URL | `https://app.example.com/api/v1/webhooks/github` |
| Webhook secret | The webhook secret from §2 |
| SSL verification | ✅ enabled |

The server does not need to exist yet. GitHub sends a `ping` the moment the app is created; **it fails, and that is expected**: nothing answers at that URL yet. You redeliver it from **Advanced → Recent Deliveries** in §11, where it answers `202`.

### 4.5 Permissions

**Repository permissions** (everything not listed: *No access*):

| Permission | Access | Used for |
|---|---|---|
| Pull requests | Read & write | Read PRs, their files and reviews; approve; `@dependabot` comments. |
| Contents | Read & write | Merge (write); CODEOWNERS, lockfiles and tarballs (read); the file tree the readiness checklist scans (read). |
| Checks | Read-only | Check runs (CI). |
| Commit statuses | Read-only | Legacy statuses (Jenkins, Vercel). |
| Metadata | Read-only | Mandatory; set automatically. Also lets the readiness checklist read a branch's protection and rulesets. |

**Organization permissions:** Members *Read-only*, to read the user's teams for team entries in CODEOWNERS and, when `ALLOWED_GITHUB_ORGS` is set, to check that a user belongs to your organization (§13.11). **Account permissions:** none.

Approve, merge and comment use the signed-in user's own token, so they are limited by these permissions *and* by what that user may do on the repository.

The repository readiness checklist needs nothing beyond this table: no extra permission, event or environment variable.

### 4.6 Events

Subscribe to exactly these. Each event's checkbox appears only once its permission in §4.5 is set, so set the permissions first:

| Event | What the API does with it |
|---|---|
| Pull request | Opens, updates, closes and merges PRs; reads their changed files; schedules the Dependabot analysis. |
| Pull request review | Stores reviews, which decide "approved by me", "teammate approved" and "waiting on author". |
| Push | Re-reads CODEOWNERS when a push to the default branch touches it, and queues a new readiness check when it touches a file the checklist looks at (or GitHub truncated the push). |
| Status | Legacy commit statuses, listed beside check runs. |
| Check run | CI state of each check. |

`installation` and `installation_repositories` are always delivered to GitHub Apps; they keep repository access in sync. *Check suite* and *Issue comment* appear in the product plan but are not ingested yet: the API acknowledges and ignores them, so leave them off.

### 4.7 Where it can be installed

- **Any account**: anyone can install the app on their user or organization. This is the ADR-0010 model: sign-in is open to every GitHub account (unless `ALLOWED_GITHUB_ORGS` is set, §13.11), and what each user sees is limited by where the app is installed.
- **Only on this account**: only the owning account can install it. Choose this for a private, single-organization instance. Anyone can still sign in, but other users find nothing to import. To keep everyone outside your organization from signing in at all, also set `ALLOWED_GITHUB_ORGS` (§13.11).

You can change this later on the app's **Advanced** page.

Click **Create GitHub App**.

## 5. Collect the app credentials

On the app's **General** page:

1. **App ID** → `GITHUB_APP_ID`.
2. **Client ID** (starts with `Iv`) → `GITHUB_CLIENT_ID`.
3. **Generate a new client secret** → `GITHUB_CLIENT_SECRET`. GitHub shows it once: put it straight into the secret manager.
4. The app's URL name, the `<slug>` in its public page `https://github.com/apps/<slug>` → `GITHUB_APP_SLUG`.
5. **Private keys → Generate a private key.** The browser downloads `<slug>.<date>.private-key.pem`. Store it in the secret manager. Never copy it into `backend/` or `frontend/` (the image build contexts) or commit it, and delete the downloaded copy once it is stored.
6. Optional: confirm the key belongs to this app. GitHub shows each key's SHA-256 fingerprint under **Private keys**; this prints the same value:

   ```bash
   openssl rsa -in <slug>.<date>.private-key.pem -pubout -outform DER | openssl sha256 -binary | openssl base64
   ```

7. Optional: upload a logo under **Display information**, so the install and authorization pages look trustworthy.

## 6. Write the configuration

### 6.1 API environment

| Variable | Required | Value | Notes |
|---|---|---|---|
| `PUBLIC_URL` | yes | `https://app.example.com` | Config. The origin users open. Builds the GitHub callback URL; `https://` makes the cookies `Secure`. A trailing slash is dropped. Default `http://localhost:4200`. |
| `DATABASE_URL` | yes | from §3 | Secret (it holds the password). Default: a local dev database. |
| `GITHUB_CLIENT_ID` | yes | from §5 | Config (public). Without it (or the secret) sign-in is disabled: the login answers `auth_error=not_configured` and every API route `401`. |
| `GITHUB_CLIENT_SECRET` | yes | from §5 | Secret. |
| `GITHUB_APP_ID` | yes* | from §5 | Config (public). With the private key, the API reads as the app (installation token), so webhook-time reads, CODEOWNERS refreshes and the Dependabot analysis do not depend on a signed-in follower. |
| `GITHUB_APP_PRIVATE_KEY_FILE` | yes* | `/run/secrets/github-app.pem` | Secret. Preferred: the mounted `.pem` (§6.2). Wins over `GITHUB_APP_PRIVATE_KEY`. A file the API cannot read stops it at start. |
| `GITHUB_APP_PRIVATE_KEY` | | the `.pem` contents | Secret. Alternative to the file for platforms that only take variables: one line, newlines written as `\n` (§6.2). A key that does not parse stops the API at start. |
| `GITHUB_APP_SLUG` | yes | from §5 | Config (public). Builds the **+ Adicionar conta do GitHub** link (`https://github.com/apps/<slug>/installations/new`). Without it the import screen has no install link. |
| `GITHUB_WEBHOOK_SECRET` | yes | from §2 | Secret. Without it the API uses the public development value `dev-webhook-secret`, with which anyone could forge deliveries, so it refuses to start when `PUBLIC_URL` is https. |
| `TOKEN_ENCRYPTION_KEY` | yes | from §2 | Secret. Standard base64 of 32 bytes. Unset: a random key on every start, so GitHub sign-ins do not survive a restart. Invalid: the API stops at start. |
| `ALLOWED_ORIGIN` | no | `https://app.example.com` | CORS. The app is same-origin, so this only narrows the default `*`. |
| `PORT` | no | `8080` | Default. |
| `DB_MAX_OPEN_CONNS` / `DB_MAX_IDLE_CONNS` | no | `25` / `10` | Defaults. Values that are not positive numbers fall back to them. |
| `ALLOWED_GITHUB_ORGS` | no | `acme` or `acme,acme-labs` | Comma-separated organization logins, case-insensitive. Set: only members (public or private) of at least one of them can sign in, and users who leave lose their access within 15 minutes (§13.11). Unset or empty: sign-in is open to every GitHub account. Needs `GITHUB_APP_ID` and the key: without them the API refuses to start. |
| `BOT_REVIEWS_ENABLED` | no | `false` | Review bots' findings in the PR drawer (§13.12). On when unset; `false`, `0`, `off` or `no` turns them off. |
| `BRIEF_PROVIDER` | no | `anthropic` | "Brief me", AI briefs in the PR drawer (§13.13). Off when unset. `anthropic` (Anthropic's API), `openai` (any OpenAI-compatible Chat Completions API: OpenAI, a LiteLLM gateway, a self-hosted vLLM or Ollama), `opencode` (OpenCode's pay-as-you-go models) or `gemini` (Google's Gemini API, on a paid project). |
| `BRIEF_API_KEY` | with a provider | `sk-ant-...` | Secret. The provider's API key. Logged only as its last four characters. Optional for `openai` when `BRIEF_BASE_URL` is localhost, a private address or an internal host name (a single label such as `ollama`, `*.svc.cluster.local`, `*.internal`), for a self-hosted server that takes no key. |
| `BRIEF_MODEL` | `openai`, `opencode`: yes | `claude-sonnet-5-5` | The model briefs use. `anthropic` defaults to `claude-sonnet-5-5` and `gemini` to `gemini-3.8-flash`; `openai` has no default: use the id the server's `GET /models` lists. `opencode` has none either: use the id of a paid chat model from `https://opencode.ai/inference/v1/models`, such as `kimi-k3`. |
| `BRIEF_BASE_URL` | `openai`: yes | `https://api.openai.com/v1` | For `openai`, the API root with `/v1` (`https://api.openai.com/v1`, `http://localhost:11434/v1` for Ollama). For `anthropic` and `gemini`, an optional gateway that speaks their API. Leave it unset for `opencode`, which has one address (setting it is reported as a problem). `https`, or `http` only to localhost, a private address or an internal host name (a single label such as `ollama`, `*.svc.cluster.local`, `*.internal`). Redirects are not followed, so give the final address. |
| `BRIEF_DAILY_LIMIT_PER_USER` | no | `30` | Briefs each user may generate per 24 hours (1 to 10000). Reading a brief someone already made is free. |
| `BRIEF_MAX_INPUT_BYTES` | no | `200000` | The most prompt one brief sends (10000 to 4000000); larger diffs are cut, largest first, and the brief says so. |

Variables marked **Secret** go in the secret manager; the rest is plain configuration and can live beside it in a non-secret store (a ConfigMap on Kubernetes, `deploy/kubernetes/api.yaml` reads `pr-follower-config` when it exists). The API reads all of them once, at start: after changing one, restart it (§13.4).

\* Without `GITHUB_APP_ID` and a key the API still runs: it logs a warning, falls back to followers' tokens, and turns the Dependabot analysis off ("Sem análise" everywhere). Treat both as required in production.

For the single-host example, as `/opt/pr-follower/api.env` (mode `0600`, filled from the secret manager, never committed):

```dotenv
PUBLIC_URL=https://app.example.com
DATABASE_URL=postgres://prfollower:PASSWORD@DB_HOST:5432/pr_follower?sslmode=verify-full&sslrootcert=/run/secrets/db-ca.pem
GITHUB_CLIENT_ID=Iv23...
GITHUB_CLIENT_SECRET=...
GITHUB_APP_ID=123456
GITHUB_APP_SLUG=pr-follower
GITHUB_APP_PRIVATE_KEY_FILE=/run/secrets/github-app.pem
GITHUB_WEBHOOK_SECRET=...
TOKEN_ENCRYPTION_KEY=...
ALLOWED_ORIGIN=https://app.example.com
# Optional: only members of these GitHub organizations can sign in (§13.11)
ALLOWED_GITHUB_ORGS=acme
# Optional: hide review bots' findings in the PR drawer (§13.12); on when unset
# BOT_REVIEWS_ENABLED=false
# Optional: AI briefs in the PR drawer (§13.13); off when unset. The key is a secret.
# BRIEF_PROVIDER=anthropic
# BRIEF_API_KEY=sk-ant-...
```

One variable per line, unquoted, with no spaces around `=`.

### 6.2 The private key

The API runs as **UID 10001**, so the mounted key must be readable by that user. On a Linux Docker host:

```bash
sudo install -d -m 0755 /opt/pr-follower/secrets
sudo install -m 0400 -o 10001 -g 10001 <slug>.<date>.private-key.pem /opt/pr-follower/secrets/github-app.pem
```

On Kubernetes, mount it from a Secret with `defaultMode: 0440` and set the pod's `securityContext.fsGroup: 10001`.

If your platform only takes environment variables, set `GITHUB_APP_PRIVATE_KEY` to the key as one line instead:

```bash
awk 'NF {sub(/\r/, ""); printf "%s\\n", $0}' <slug>.<date>.private-key.pem
```

### 6.3 Panel environment

| Variable | Value | Notes |
|---|---|---|
| `API_UPSTREAM` | Internal URL of the API, e.g. `http://api:8080` (default) | Scheme, host and port only. A trailing slash or path makes nginx strip the `/api/` prefix and every API call fails. nginx resolves the host once, at start (§13.2). |

The panel image accepts request bodies up to 5 MB on `/api/` (GitHub deliveries); the API reads up to 5 MiB of a delivery.

### 6.4 Read-only filesystem

Both images run as non-root users and work with a **read-only root filesystem** (`readOnlyRootFilesystem: true` on Kubernetes, `read_only: true` in Compose, `readonlyRootFilesystem` on ECS), given these writable paths:

| Container | Writable path | Why |
|---|---|---|
| panel | `/tmp` | nginx keeps its pid file and temp files there. A request body larger than nginx's in-memory buffer (two memory pages: 8 KB on x86-64), such as most GitHub deliveries, is written to `/tmp/client_temp` first: the log line `a client request body is buffered to a temporary file` is normal. Without it nginx does not start (`mkdir() "/tmp/proxy_temp" failed (30: Read-only file system)`). |
| panel | `/etc/nginx/conf.d`, writable by UID 101 | The image's entrypoint renders `default.conf` there from the template and `API_UPSTREAM` at every start. Without it: `can't create /etc/nginx/conf.d/default.conf: Read-only file system`. |
| api | `/tmp` | It writes nothing on disk today; a small `/tmp` keeps Go's temp directory usable. |

`deploy/kubernetes/` (`emptyDir` volumes) and `deploy/compose/` (`tmpfs`) already do this. A Compose `tmpfs` is owned by root, hence `/etc/nginx/conf.d:uid=101,gid=101` there.

## 7. Get the images

### 7.1 Published images

Every release publishes both images to GitHub Container Registry, public, for `linux/amd64` and `linux/arm64`:

```text
ghcr.io/muriio/pr-follower-api:X.Y.Z
ghcr.io/muriio/pr-follower-panel:X.Y.Z
```

Releases are listed at <https://github.com/muriIo/pr-follower/releases>, with what changed in each. A release is published only from a commit on `main` whose CI (`make check`) passed. **The image tag is the release name without the `v`**: release `v0.1.0` publishes `:0.1.0` (there is no `:v0.1.0`). Each image also carries the tags `X.Y` (the newest patch of that minor, so it moves with every patch) and `sha-<commit>`; there is no `latest`.

- Give both images the **same** version, and deploy each **by digest**: `ghcr.io/muriio/pr-follower-api:0.1.0@sha256:…`. A tag is a name the registry lets its owner move; a digest is the hash of the image itself, so it always means the same bytes. Each release's notes list both digests. Kustomize: `newTag` + `digest` under `images:`; Compose and ECS: `image:TAG@sha256:…`.
- Each image carries an SBOM (its packages and versions) and build provenance (the commit and workflow run that produced it), signed with a GitHub artifact attestation. Before deploying a digest, check that **this** repository's **release workflow** built it **from that tag**. `gh` must be signed in (`gh auth login`, or `GH_TOKEN`): it fetches the attestations from the GitHub API.

  ```bash
  VERSION=0.1.0
  DIGEST=$(docker buildx imagetools inspect ghcr.io/muriio/pr-follower-api:$VERSION --format '{{json .Manifest}}' \
    | python3 -c 'import json,sys; print(json.load(sys.stdin)["digest"])')    # or copy it from the release notes
  gh attestation verify oci://ghcr.io/muriio/pr-follower-api@$DIGEST \
    --repo muriIo/pr-follower \
    --signer-workflow muriIo/pr-follower/.github/workflows/release.yml \
    --source-ref refs/tags/v$VERSION \
    --deny-self-hosted-runners
  # the same for pr-follower-panel; then deploy exactly these digests
  docker buildx imagetools inspect ghcr.io/muriio/pr-follower-api:$VERSION --format '{{json .SBOM}}'   # the SBOM
  ```

  Why these flags: `--owner muriIo` alone would accept an attestation from *any* workflow in *any* repository of that account. `--repo` narrows it to this repository, `--signer-workflow` to the release workflow (which runs only on `v*` tags from `main`), and `--source-ref` to this release. Verifying the digest rather than the tag means what you checked is what you deploy, even if the tag moves in between.

- The API image is a static Go binary on Alpine 3.22 with CA certificates and the migrations embedded. The panel image is `nginx-unprivileged` 1.27 with the built SPA. Both run as non-root users.
- Mirroring them into your own registry (ECR, Artifact Registry, …) keeps deploys independent of GHCR: copy by digest, e.g. `docker buildx imagetools create -t REGISTRY/pr-follower-api:TAG ghcr.io/muriio/pr-follower-api:TAG`.

### 7.2 Building your own images

For a fork or a patched build. From a clean checkout of the commit you want to ship:

```bash
git status --short          # must print nothing: the tag has to name exactly this code
make check
TAG=$(git rev-parse --short=12 HEAD)
docker build --platform linux/amd64 -t REGISTRY/pr-follower-api:$TAG   backend
docker build --platform linux/amd64 --build-arg VERSION=$TAG -t REGISTRY/pr-follower-panel:$TAG frontend
docker push REGISTRY/pr-follower-api:$TAG
docker push REGISTRY/pr-follower-panel:$TAG
```

- Match `--platform` to the server (`linux/arm64` on Graviton or Ampere). `make docker-build` builds the same two images for your machine's platform, tagged `latest`, which is fine for local tries but not for deploys.
- Give both images the same tag and deploy by that immutable tag, never `latest`.
- `VERSION` is what the panel shows beside its name (here the commit; a release shows `v0.3.0`). Without it the panel says `dev`.

## 8. Set up the TLS proxy

Whatever you use, it must:

1. Serve `app.example.com` with a publicly trusted certificate (full chain) and redirect HTTP to HTTPS.
2. Forward every path to the panel on HTTP 8080 and keep the `Host` header.
3. Accept request bodies of **at least 5 MB**. GitHub deliveries (a `push` listing many files) can exceed 1 MB, a common proxy default; a refused one shows `413` in Recent Deliveries.
4. Neither buffer nor compress `/api/v1/events/stream` (Server-Sent Events). The API sends a heartbeat every 25 s, so an idle timeout of 60 s or more keeps the stream open. A proxy that cuts streams after a maximum duration is tolerated: the browser reconnects and reloads.
5. Wait at least **300 s** for a response on `/api/*`, load balancer idle timeouts included: approve, merge and batch merge wait on GitHub, and the panel allows them 300 s.
6. Pass cookies through untouched and cache nothing under `/api/`.
7. Leave `/api/` uncompressed. The panel already compresses its own files (JS, CSS, texts), so the proxy needs no compression at all; compressing API responses could leak a secret through their length (BREACH).

The panel sends no HSTS header; add one at the proxy if you want it.

**Caddy** covers all of this with its defaults (automatic certificates, HTTP→HTTPS, immediate flushing of `text/event-stream`, no body limit, no response timeout):

```caddy
app.example.com {
	reverse_proxy 127.0.0.1:8080
	header Strict-Transport-Security "max-age=31536000"
}
```

**nginx** on the host needs the limits spelled out. A `location` that sets any `proxy_set_header` inherits none from the `server`, so each one lists them all:

```nginx
server {
    listen 80;
    server_name app.example.com;
    return 301 https://$host$request_uri;
}

server {
    listen 443 ssl;
    server_name app.example.com;
    ssl_certificate     /etc/letsencrypt/live/app.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/app.example.com/privkey.pem;
    add_header Strict-Transport-Security "max-age=31536000" always;
    client_max_body_size 5m;                 # GitHub webhook deliveries

    location = /api/v1/events/stream {       # live updates (SSE)
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Connection "";
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
        proxy_buffering off;
        proxy_read_timeout 1h;
    }

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
        proxy_read_timeout 300s;
    }
}
```

Point the proxy at `127.0.0.1:8080` when it runs on the host (the compose file in §9 publishes the panel on loopback only), or at `panel:8080` when it runs as a container on the same network.

## 9. Deploy

Any container platform works. This single-host example uses Docker Compose; the comments carry the requirements to translate to other platforms.

`/opt/pr-follower/compose.yml`:

```yaml
name: pr-follower

services:
  api:
    image: REGISTRY/pr-follower-api:TAG       # TAG@sha256:… to pin the digest (§7.1)
    env_file: api.env                         # §6.1, mode 0600
    volumes:
      - ./secrets/github-app.pem:/run/secrets/github-app.pem:ro   # §6.2, readable by UID 10001
    restart: unless-stopped                   # the API exits if Postgres is unreachable at start
    stop_grace_period: 20s                    # it drains for up to 10 s on SIGTERM
    read_only: true                           # §6.4
    tmpfs: [/tmp]
    healthcheck:
      test: ["CMD", "wget", "-qO-", "http://127.0.0.1:8080/api/v1/healthz"]   # the API and its database
      interval: 10s
      timeout: 3s
      retries: 3
      start_period: 6m                        # it may wait up to 5 min for another replica's migration
    logging:
      options: { max-size: 10m, max-file: "5" }

  panel:
    image: REGISTRY/pr-follower-panel:TAG     # same TAG as the api
    environment:
      API_UPSTREAM: http://api:8080           # §6.3
    read_only: true                           # §6.4
    tmpfs:
      - /tmp
      - /etc/nginx/conf.d:uid=101,gid=101
    ports:
      - "127.0.0.1:8080:8080"                 # only the TLS proxy on this host reaches it
    depends_on:
      api: { condition: service_healthy }     # nginx must resolve `api` when it starts
    restart: unless-stopped
    healthcheck:
      test: ["CMD", "wget", "-qO-", "http://127.0.0.1:8080/healthz"]
      interval: 10s
      timeout: 3s
      retries: 3
    logging:
      options: { max-size: 10m, max-file: "5" }
```

1. Put `compose.yml`, `api.env` and `secrets/github-app.pem` in `/opt/pr-follower` with the modes from §6.
2. Log in to the registry: `docker login REGISTRY`.
3. Start: `cd /opt/pr-follower && docker compose pull && docker compose up -d`.
4. Follow the API: `docker compose logs -f api`. A good start logs a single line, `INFO PR Follower Go v1.27 server listening port=8080`. Any `WARN` or `ERROR` at start means a missing or wrong setting: see [The API does not start](#the-api-does-not-start).
5. `docker compose ps` shows both services `healthy`.

Expose only the TLS proxy. The API and Postgres need no public port: browsers and GitHub webhooks both arrive through the panel's `/api/*` proxy.

## 10. Point DNS and smoke-test

1. Point `app.example.com` at the TLS proxy (A/AAAA or CNAME). Wait until `dig +short app.example.com` returns it and the proxy holds a valid certificate.
2. From your own machine:

   ```bash
   # HTTP redirects to HTTPS (Caddy answers 308)
   curl -s -o /dev/null -w '%{http_code} %{redirect_url}\n' http://app.example.com/
   #   301 https://app.example.com/

   # The panel is up (nginx answers this itself, without the API)
   curl -s https://app.example.com/healthz
   #   ok

   # The API is up and reaches its database
   curl -s https://app.example.com/api/v1/healthz
   #   {"status":"ok"}          (503 {"status":"unavailable"}: the API cannot reach Postgres)

   # The API is reachable through the panel, and protected
   curl -s -o /dev/null -w '%{http_code}\n' https://app.example.com/api/v1/auth/me
   #   401

   # Sign-in is configured, PUBLIC_URL is right, cookies are Secure
   curl -s -o /dev/null -D - https://app.example.com/api/v1/auth/github/login | grep -iE '^(location|set-cookie):'
   #   location: https://github.com/login/oauth/authorize?client_id=Iv23...&code_challenge=...&code_challenge_method=S256&redirect_uri=https%3A%2F%2Fapp.example.com%2Fapi%2Fv1%2Fauth%2Fgithub%2Fcallback&state=...
   #   set-cookie: pf_oauth=...; Path=/api/v1/auth/github; Max-Age=600; HttpOnly; Secure; SameSite=Lax

   # Webhooks are reachable and refuse unsigned deliveries
   curl -s -o /dev/null -w '%{http_code}\n' -X POST https://app.example.com/api/v1/webhooks/github -d '{}'
   #   401
   ```

   - `location: /?auth_error=not_configured`: `GITHUB_CLIENT_ID` or `GITHUB_CLIENT_SECRET` is missing.
   - A `redirect_uri` on another origin: `PUBLIC_URL` is wrong.
   - No `Secure` on the cookie: `PUBLIC_URL` does not start with `https://`.

3. Check the webhook secret with a `ping` signed the way GitHub signs deliveries:

   ```bash
   read -rs SECRET             # paste the webhook secret from the secret manager; it is not echoed
   body='{"zen":"smoke test"}'
   sig=$(printf '%s' "$body" | openssl dgst -sha256 -hmac "$SECRET" | sed 's/^.* //')
   curl -s -w '%{http_code}\n' -X POST https://app.example.com/api/v1/webhooks/github \
     -H 'Content-Type: application/json' -H 'X-GitHub-Event: ping' \
     -H "X-Hub-Signature-256: sha256=$sig" --data "$body"
   #   {"accepted":true}
   #   202
   unset SECRET
   ```

   `401` here means the deployed `GITHUB_WEBHOOK_SECRET` is not the secret you pasted.

## 11. Verify end to end with GitHub

Use the throwaway test repository. Keep the app's **Advanced → Recent Deliveries** open: every delivery must answer `202`.

1. **Redeliver the ping.** The `ping` GitHub sent when the app was created failed; open it and click **Redeliver**. Expect `202`.
2. **Sign in.** Open `https://app.example.com`, click **Entrar com GitHub** (*Sign in with GitHub*), authorize the app. You land in the workspace with your avatar. In the browser's dev tools, the `pf_session` cookie is `HttpOnly`, `Secure`, `SameSite=Lax` and expires in 30 days.
3. **Install.** Open **Seats de Repositórios → + Importar repositório → + Adicionar conta do GitHub** and install the app on the test repository only. GitHub returns you to the import screen with that account selected. The `installation` delivery answers `202`. A `401` means `GITHUB_WEBHOOK_SECRET` differs from the app's webhook secret.
4. **Import.** Follow the test repository. Its open PRs appear in its Seat.
5. **Webhook to live update.** Open **Linha do Tempo** and leave it open. Open a PR on the test repository: it appears in the timeline within seconds, without a reload, and its `pull_request` delivery answers `202`. This proves the deliveries, the database and the live stream through both proxies. In dev tools, the `events/stream` request stays open.
6. **Access removal.** On GitHub, remove the test repository from the installation (**Configure** on the installation page). Its Seat shows "Sem acesso" (*No access*) within seconds; add it back and the warning clears. Both `installation_repositories` deliveries answer `202`.
7. **Restart.** `docker compose restart api`, wait for `healthy`, reload the page and click **Sincronizar** (*Sync*). You are still signed in and the sync finishes. Had `TOKEN_ENCRYPTION_KEY` been unset, the restart would have made your GitHub token unreadable and signed you out here.
8. **Sign out.** **Sair** returns you to the sign-in screen; signing in again works.

Acting on PRs (approve, merge, `@dependabot` comments), the Dependabot analysis and the CODEOWNERS refresh are covered by [`real-github-verification.md`](real-github-verification.md); run it against this instance if you have not run it with a dev app.

## 12. Go-live checklist

- [ ] §10 and §11 pass, and every delivery in Recent Deliveries answers `202`.
- [ ] The API's start-up log has no `WARN` line (all of §6.1 is set; no ephemeral key, no missing app credentials).
- [ ] `PUBLIC_URL`, the Callback URL, the Setup URL and the Webhook URL share the same `https://` origin.
- [ ] Only the TLS proxy is reachable from the internet; the API and Postgres are not.
- [ ] The TLS proxy accepts 5 MB bodies, does not buffer the event stream and waits 300 s on `/api/*`.
- [ ] Every secret lives in the secret manager; `api.env` is `0600`; the downloaded `.pem` is deleted.
- [ ] Database backups are on, and a restore has been tried (§13.7).
- [ ] Someone watches Recent Deliveries and the API logs (§13.1).
- [ ] If the instance is for one organization only, the app is set to **Only on this account** (§4.7).

## 13. Operate

### 13.1 What to watch

- **Recent Deliveries** (app → **Advanced**). GitHub does not retry a failed delivery, and only deliveries from the last 3 days can be redelivered. Check after every deploy or outage and **Redeliver** the failures: ingestion is idempotent ([ADR-0011](adr/0011-idempotent-integrations.md)), so redelivering one that already arrived changes nothing. After a longer outage, users click **Sincronizar** to bring the repositories they follow back in line.
- **API logs.** Alert on any `ERROR`, and on `dependabot analysis failed`, `dependabot analysis queue full`, `activity listener disconnected`, `reading the activity log failed` and `pruning old activity failed` ([Troubleshooting](#troubleshooting)).
- **An uptime probe** on `https://app.example.com/api/v1/healthz` expecting `200`: that answer needs the TLS proxy, the panel, the API and Postgres all up. The panel's `/healthz` covers only the panel, and the API's own `/healthz` (liveness) does not touch the database.
- **GitHub's emails** to installation owners about permission requests (§13.8).
- **Database size.** Activity is pruned after 7 days; expired sessions are not (§13.6).

### 13.2 Upgrades

Each release has an **upgrade guide** (`docs/upgrades/vX.Y.Z.md`, also at the top of its release notes) with every step from the previous release: new or changed variables, GitHub App permissions and events, deploy-file changes, migrations. It is the checklist; the steps below are the routine around it. Skipping releases, apply each guide in between, in order.

1. See whether the release carries a migration (its guide says so too):

   ```bash
   git diff --stat vDEPLOYED vNEW -- backend/internal/infrastructure/database/migrations/
   ```

   Without a checkout, the release notes list every PR in the release.

2. If it does, take a database snapshot first (or note the time for point-in-time recovery).
3. Verify the new images (§7.1), or build and push your own (§7.2).
4. Set the new `TAG` (and digest) on **both** services in `compose.yml`, then `docker compose pull && docker compose up -d`. Compose recreates the API (which migrates before it listens), then the panel. With several replicas, deploy them however your platform does: the first to start takes the migration lock, the others wait for it (§13.10).
5. Follow `docker compose logs -f api` until `server listening`, then rerun §10.
6. Redeliver the deliveries that failed during the restart (§13.1).

Users get the new SPA on their next page load (`index.html` is served `no-cache`), and their sessions survive.

nginx resolves `API_UPSTREAM` once, at start. If the API container is recreated or restarted without the panel and its address changes, the panel keeps answering `502`: `docker compose restart panel`. Deploying both with the same tag avoids it.

### 13.3 Rollback

Deploy the previous tag only if no migration shipped since it; otherwise fix forward. Migrations are forward-only, and an older binary does not know the newer schema. Restoring the pre-upgrade snapshot and deploying the old tag also works, but loses everything written since: keep it as a last resort.

### 13.4 Rotating secrets

| Secret | Steps | Effect on users |
|---|---|---|
| Client secret | **Generate a new client secret** on the app page; deploy it as `GITHUB_CLIENT_SECRET` and restart the API; sign in once to check; delete the old secret on GitHub. | None. |
| App private key | **Generate a private key** (an app can hold several); deploy it (§6.2) and restart the API; check the log has no `invalid GitHub App credentials` and that **Analisar agora** works on a Dependabot PR; delete the old key on GitHub. | None. Installation tokens already issued last at most an hour. |
| Webhook secret | Generate one (§2); set it on the app (**General → Webhook secret**) and as `GITHUB_WEBHOOK_SECRET`, restarting the API, as close together as you can; redeliver the deliveries that failed in between (they show `401`). | None. |
| Database password | Change it on the provider; update `DATABASE_URL`; restart the API. | A few seconds of downtime. |

The API reads every variable and the key file once, at start. A secret synced into the platform by an operator (External Secrets, a CSI driver) or edited in place therefore reaches the API only on its next start: `kubectl rollout restart deploy/pr-follower-api`, a new ECS deployment, or `docker compose up -d --force-recreate api`.

### 13.5 Rotating `TOKEN_ENCRYPTION_KEY`

Stored GitHub tokens become unreadable and are treated as missing: each user is signed out at their next GitHub-backed action and signs in again. Rotate on a suspected leak, not routinely: generate a key (§2), replace it in the secret manager, restart the API.

### 13.6 Sessions and housekeeping

Sessions last 30 days. GitHub user tokens last 8 hours and are refreshed with a 6-month refresh token. Run these with `psql` on `DATABASE_URL`:

```sql
-- Sign everyone out
TRUNCATE sessions;

-- Sign one user out
DELETE FROM sessions WHERE user_id = (SELECT id FROM users WHERE login = 'octocat');

-- Purge expired sessions (nothing does it automatically yet: schedule it weekly)
DELETE FROM sessions WHERE expires_at < extract(epoch FROM now());
```

A user can also revoke the app on GitHub (**Settings → Applications → Authorized GitHub Apps**): their token stops working and they are signed out at their next GitHub-backed action.

### 13.7 Backups and restore

The database holds users (with their GitHub tokens, encrypted), sessions, the repositories each user follows, PRs with their files, reviews, checks and statuses, Dependabot analyses, triage state (snooze, claim) and 7 days of activity. GitHub data comes back with a re-import or **Sincronizar**; follows and triage state exist only here.

To restore: restore the backup into a new instance, point `DATABASE_URL` at it, restart the API, redeliver recent failed deliveries, and have users click **Sincronizar**. The restore needs the `TOKEN_ENCRYPTION_KEY` that was in use when the backup was taken; with another key, users simply sign in again.

### 13.8 Changing the app's permissions or events

When a release needs a new permission, change it on the app page. GitHub asks every installation owner to accept it (by email and on the installation page). Until an owner accepts, their installation keeps the old permissions, and actions there fail with *Resource not accessible by integration*. New events that need no new permission start arriving at once. Deploy the code that uses them before or together with the change, and update §4.5–4.6.

### 13.9 Moving to another domain

Update `PUBLIC_URL`, `ALLOWED_ORIGIN` and the TLS proxy, and on the app the Homepage, Callback, Setup and Webhook URLs. Cookies belong to the old domain, so everyone signs in again. Keep the old domain redirecting to the new one.

### 13.10 Running more than one API replica

Every request may land on any replica: no sticky sessions are needed. Activity, sync jobs (`sync_jobs`) and operation cancels (`NOTIFY` on `pr_follower_operation_cancel`) are shared through Postgres (ADR-0012).

- Use direct Postgres connections: replicas wake each other with `LISTEN/NOTIFY` (a transaction-pooling proxy breaks it). Each replica holds two `LISTEN` connections (activity, cancels).
- A deploy that stops a replica mid-sync reports that sync as interrupted ("Sincronize de novo"); nothing it already did is lost.
- Replicas may start together, on upgrades too: the migrator holds a Postgres advisory lock (`pg_try_advisory_lock`, [ADR-0016](adr/0016-migrations-take-an-advisory-lock.md)), so the first one migrates and the others wait for it, up to 5 minutes, then find nothing pending. Give health checks that much start-up time (`startupProbe` in `deploy/kubernetes/api.yaml`, `start_period` in Compose). The lock lives in the connection: a replica that dies mid-migration releases it. While a replica waits, `SELECT pid, granted FROM pg_locks WHERE locktype = 'advisory';` shows it.
- Budget `DB_MAX_OPEN_CONNS` + 2 connections per replica.

### 13.11 Restricting sign-in to your organization

By default anyone with a GitHub account can sign in (ADR-0010); what they see is limited by where the app is installed. Set `ALLOWED_GITHUB_ORGS` to let only members of your organization in at all, and to take access away from people who leave it (ADR-0015).

**Enable it on a new deployment:**

1. Install the app on each organization you list (§4.7). The check runs as the app's installation on that organization.
2. Make sure the app has **Organization permissions → Members: Read-only** (§4.5). It sees private (concealed) members too, and does not depend on the user's own token.
3. Set `ALLOWED_GITHUB_ORGS=acme` (several: `acme,acme-labs`; a member of any one is admitted) next to `GITHUB_APP_ID` and the key, and start the API. It logs `sign-in restricted to github organization members`.

**Adopt it on an existing deployment:**

1. On the app's **Permissions & events** page, check that **Organization permissions → Members** is *Read-only*. Apps created from §4.5 already have it. If you add it now, each organization owner must **accept the new permission** (GitHub emails them; they review the request on the installation's settings page, §13.8). Until then every sign-in fails closed with "could not verify".
2. Set `ALLOWED_GITHUB_ORGS` in the API environment (§6.1, your secret manager or task definition).
3. Restart (or redeploy) every API replica.
4. Within 15 minutes the first sweep removes the access of users who are not members (below). Watch the logs for `revoked access of a user who left the allowed github organizations`.

**What a refused user sees.** The login screen, in their language:

- *not a member* (`auth_error=not_org_member`): GitHub confirmed the account belongs to none of the listed organizations. No user row and no session are created.
- *could not verify* (`auth_error=org_membership_unverified`): GitHub could not be asked (unavailable, rate limited, the app not installed on the organization, or the Members permission not granted). Sign-in fails closed: nobody is let in on a guess, and nobody is told they are not a member. The API logs the cause (`sign-in refused: github organization membership could not be verified`).

**How fast a leaver loses access.** Every API replica rechecks, every 15 minutes (and at start), each user who has a session or follows a repository. A user GitHub confirms is no longer a member of any listed organization loses all sessions (signed out on their next request, "Sua sessão expirou"), all follows (no live events, nothing to list) and their per-user triage state (snoozes, turn state) and sync job. Their user row stays, so claims and the activity history still show their name. Signing in again is then refused. When membership cannot be verified for a user, nothing is changed for them and the API logs `could not verify github organization membership; access left unchanged`; the next sweep tries again. Removing someone from the organization on GitHub also removes their GitHub access at once, so actions on GitHub already fail before the sweep runs.

**Cost.** One GitHub call per allowed organization at each sign-in (plus one to find the installation), and the same per user with access at each sweep, on the organization installation's rate limit. A renamed account is looked up by its GitHub id, so a rename never revokes anyone.

To turn it off, unset `ALLOWED_GITHUB_ORGS` and restart: sign-in is open again and the sweep stops. Revoked follows are not restored; users import their repositories again.

### 13.12 Review bots' findings in the drawer

The PR drawer has a **Revisões de bots** section: what review bots (CodeRabbit, Copilot, Claude, CodeQL and other GitHub App accounts) flagged on the PR, condensed to one line each, open findings on the reader's own CODEOWNERS files first, with whether the author resolved each. It is on by default because it needs nothing new: each drawer open makes one GitHub GraphQL call with the reader's own token (*Pull requests: read*, already granted), nothing is stored, and nothing is sent anywhere but GitHub. No webhook subscription or permission changes.

The panel shows each bot's avatar from `avatars.githubusercontent.com`; a browser or proxy that blocks it gets a generic bot icon instead. A Content-Security-Policy on the panel must allow that host in `img-src` to show the avatars.

To turn it off, set `BOT_REVIEWS_ENABLED=false` (§6.1) and restart every API replica: the API stops calling GitHub for it and the drawer hides the section.

### 13.13 AI briefs ("Brief me")

The PR drawer can show a **Resumo**: a short AI briefing of the PR from the reader's side (what changed in their files, risks, open threads, what the repository's rules ask, questions for the author), made when the reader clicks **Gerar resumo**. It is **off** until you set `BRIEF_PROVIDER`, because it is the one feature that sends company code outside the deployment ([ADR-0018](adr/0018-company-code-leaves-only-to-the-operators-ai-provider.md)).

**What is sent, and where.** Only to the provider you configure, and only: the PR's title, description, author, branches and file list; the patches of the files the reader owns through CODEOWNERS (other files' patches never), trimmed to `BRIEF_MAX_INPUT_BYTES`; the PR conversation (comments, reviews, review threads); and the repository's agent guidelines and PR template, read at the base branch. The drawer says so, with the provider and model, before the first click. The model gets no tools and its answer is shown as plain text, labelled "Gerado por IA — confira antes de decidir".

**Turn it on.**
1. Get an API key from the provider (Anthropic: the Claude Console; OpenAI: the platform's API keys page; OpenCode: a service account key from the OpenCode Console; Gemini: Google AI Studio, in a project with billing on; a gateway: its admin). Use a key for this deployment only, so you can revoke it alone.
2. Put `BRIEF_API_KEY` in the secret store and set the provider as in §6.1:
   - **Anthropic:** `BRIEF_PROVIDER=anthropic` (optionally `BRIEF_MODEL`, `BRIEF_BASE_URL`).
   - **OpenAI-compatible:** `BRIEF_PROVIDER=openai`, `BRIEF_BASE_URL` (the API root with `/v1`) and `BRIEF_MODEL` (an id from its `GET /models`). This is the path when code must stay inside your network: point it at a vLLM or Ollama server on a private address or an internal host name (`http://ollama:11434/v1`), where no key is needed, or at a LiteLLM gateway that applies your company's policy.
     **Ollama:** match its context window to the prompt. Ollama cuts a longer prompt without an error, from the start. The panel notices from the tokens the server reports, discards the brief and says so in the drawer (`brief_prompt_cut`); a window that is not a multiple of 4,096 is noticed only when the prompt is far larger. Code takes about 3 bytes per token and a thinking model needs some 6,000 tokens to answer, so with `OLLAMA_CONTEXT_LENGTH=16384` set `BRIEF_MAX_INPUT_BYTES=30000`; the default of 200,000 bytes needs a window of about 75,000 tokens. A brief may take up to 4 minutes before it is reported as failed.
   - **OpenCode:** `BRIEF_PROVIDER=opencode` and `BRIEF_MODEL` (a paid chat model's id). Briefs are paid from the workspace's OpenCode credits. Free models are reported as `model_not_found`: OpenCode serves them only to its own client, and several keep or train on what they receive. OpenCode passes each request to the company behind the model, and how long that company keeps it depends on the model (none for most open models, 30 days for OpenAI and Anthropic ones when this was written): check the model's row in [OpenCode's privacy notes](https://opencode.ai/docs/zen/) before choosing. The OpenCode Go subscription is not supported.
   - **Gemini:** `BRIEF_PROVIDER=gemini` (optionally `BRIEF_MODEL`, `BRIEF_BASE_URL`). **Use a key from a project with billing on.** On an unpaid project Google may use what it receives to improve its products and have people read it, and asks you not to send confidential content; on a paid one it does not train on it ([terms](https://ai.google.dev/gemini-api/terms)). The panel cannot tell the two apart, so check it in Google AI Studio.
3. Before rolling it out, run the check as a one-off with the same environment: `server -check-config` (in the image: `docker run --rm --env-file api.env $REGISTRY/pr-follower-api:$TAG server -check-config`). It lists every setting problem with its fix and probes the provider with reads that spend no tokens; it exits non-zero on any error. Those reads also pass on an account without credits: `state=ready` proves the key and the model, not that there is money to pay for a brief. Check the balance in the provider's console, then make one brief in the drawer.
4. Restart every API replica. The log shows one line such as `brief: provider=anthropic model=claude-sonnet-5-5 host=api.anthropic.com key=…XYZ4 state=ready`.
5. The API needs outbound HTTPS to the provider's host (`api.anthropic.com`, `opencode.ai`, `generativelanguage.googleapis.com`, or the host of your `BRIEF_BASE_URL`): allow it in any egress firewall.

**Status.** A wrong setting never stops the API: briefs turn off and say why. The API probes the provider after start and every 30 minutes (one replica at a time) and records `ready`, `key_refused`, `model_not_found` or `unreachable`; a generation refused for the key or the model updates it at once. An account without credits, or at its spend limit, stays `ready`, because no probe sees it: the drawer says so when someone asks for a brief (`brief_no_credits`), and works again as soon as credits are added, with no restart. Every brief the provider refuses leaves a warning in the API log, `brief: the provider made no brief`, with the provider, model, host, code and the provider's own explanation (never the key, and withheld when it quotes the prompt). Any signed-in user sees it in the drawer ("Resumo indisponível" with a hint to pass on) and at `GET /api/v1/brief/status` (provider, model, host and state; never the key or the full base URL).

**Per repository.** The back of each seat card has an "Ajustes" group with **Resumos por IA**: any follower can turn briefs off for that repository, and the timeline records who did.

**Cost and limits.** Each user may generate `BRIEF_DAILY_LIMIT_PER_USER` briefs a day (30 by default); a brief is cached per commit, owned files and language, so a teammate with the same files reads it for free. Briefs are stored in Postgres (`pr_briefs`) with the provider and model that made them.

**Rotate the key** like any secret (§13.4): update it and restart; the probe checks the new one. **Turn it off** by unsetting `BRIEF_PROVIDER` and restarting: the drawer loses the section and nothing more is sent. Stored briefs stay in the database and are not shown.

## Troubleshooting

### The API does not start

The API logs one `ERROR` line and exits:

| Log line | Cause | Fix |
|---|---|---|
| `failed to load configuration` … `GITHUB_WEBHOOK_SECRET must be set` | `PUBLIC_URL` is https and `GITHUB_WEBHOOK_SECRET` is unset (or the public development value). | Set the app's webhook secret (§2, §6.1). |
| `failed to load configuration` … `ALLOWED_GITHUB_ORGS needs the GitHub App credentials` | `ALLOWED_GITHUB_ORGS` is set but `GITHUB_APP_ID` or the key is not: membership could never be checked. | Set the app credentials (§5, §6.1), or unset `ALLOWED_GITHUB_ORGS`. |
| `failed to load configuration` … `read GITHUB_APP_PRIVATE_KEY_FILE` | The key file is missing at that path or not readable by UID 10001. | Mount it as in §6.2. |
| `failed to connect to database` | `DATABASE_URL` is wrong, Postgres is unreachable or refuses TLS, or a migration failed. It gives up after 4 quick attempts; the restart policy retries. | Check the URL, network and `sslmode`, and that the role owns the database (§3). |
| `failed to connect to database` … `failed to acquire lock` | Another process held the migration lock for 5 minutes: a very long migration, or a stuck session. | Wait for the other replica to finish; otherwise find the holder with `SELECT pid FROM pg_locks WHERE locktype = 'advisory' AND granted;` and, once sure it is stale, `SELECT pg_terminate_backend(<pid>);` (§13.10). |
| `failed to connect to database` … `x509: certificate signed by unknown authority` or `certificate is valid for …, not …` | `sslmode=verify-full`: the CA file at `sslrootcert` is not your provider's, or `DB_HOST` is not the name on the certificate (an IP or a CNAME instead of the endpoint). | Mount the provider's CA bundle (§3) and use the endpoint name the provider gives. |
| `invalid TOKEN_ENCRYPTION_KEY` | Not standard base64 of exactly 32 bytes. | Fix the copy first (§2 has the check). Generating a new key signs everyone out (§13.5). |
| `invalid GitHub App credentials` | The key is not a PEM RSA key, often because its newlines were lost. | Use the file (§6.2), or regenerate the one-line form. |
| `failed to start the activity hub` | The activity log cannot be read. | Check the database and the migration state. |

The API starts but warns:

| Log line | Effect |
|---|---|
| `GitHub sign-in disabled: set GITHUB_CLIENT_ID and GITHUB_CLIENT_SECRET` | Login answers `not_configured`; every API route `401`. |
| `GitHub App credentials not set: background reads use the token of a signed-in follower` | Webhook-time reads need a signed-in follower; no Dependabot analysis. |
| `GitHub App credentials incomplete` | Only one of `GITHUB_APP_ID` and the key is set. |
| `TOKEN_ENCRYPTION_KEY not set: using an ephemeral key` | Every restart makes stored GitHub tokens unreadable and signs users out. |

### Health checks

| Symptom | Cause | Fix |
|---|---|---|
| `/healthz` answers `ok` but the panel shows errors | The panel's `/healthz` is answered by nginx alone. | Check `/api/v1/healthz`, which reaches the API and Postgres. |
| `/api/v1/healthz` answers `503` | The API is up but cannot reach Postgres within 2 s. | Check the database, its network path and `DATABASE_URL`. The API recovers on its own once Postgres answers. |
| Every API call answers `502`, and Kubernetes shows the API pods `Running` but not `Ready` | Readiness uses `/api/v1/healthz`: with Postgres unreachable, every replica leaves the Service at once, and the panel has nowhere to send `/api/*`. Liveness (`/healthz`) keeps them running, so nothing restarts in a loop. | Fix the database; the pods turn ready within one probe period. |
| A Kubernetes API pod restarts during a rollout, before it ever listened | It waited for another replica's migration longer than its `startupProbe` allows. | Raise `failureThreshold` of the `startupProbe`; the migrator itself gives up after 5 minutes. |

### Sign-in

The sign-in screen shows why a login failed (`?auth_error=`):

| Code | Meaning | Fix |
|---|---|---|
| `not_configured` | The API has no `GITHUB_CLIENT_ID` / `GITHUB_CLIENT_SECRET`. | Set both and restart the API. |
| `state_mismatch` | The login cookie was missing or did not match. | `PUBLIC_URL` must be the domain users open; "Request user authorization (OAuth) during installation" must be off; the proxy must not strip cookies; the attempt must finish within 10 minutes. |
| `access_denied` | The user cancelled on GitHub. | Nothing to fix. |
| `login_failed` | GitHub rejected the code exchange or the profile read. | Check the client secret, and that the Callback URL is exactly `PUBLIC_URL` + `/api/v1/auth/github/callback`. API logs show the cause. |
| `not_org_member` | `ALLOWED_GITHUB_ORGS` is set and GitHub confirmed the user is a member of none of those organizations. | Add them to the organization on GitHub, or the organization to `ALLOWED_GITHUB_ORGS` (§13.11). |
| `org_membership_unverified` | Membership could not be checked; sign-in fails closed. The API log line `sign-in refused: github organization membership could not be verified` names the cause: *not installed on the … organization* (install the app there), *lacks the organization Members (read) permission* (an owner must accept it, §13.11), a rate limit or GitHub being unavailable (try again later). | As the cause says. |

After a sign-out the app explains it: "Sua sessão expirou" when the session expired or was deleted (§13.6), "Seu acesso ao GitHub expirou" when the user's GitHub token expired, was revoked, or became unreadable (a changed or unset `TOKEN_ENCRYPTION_KEY`).

GitHub shows **"The redirect_uri is not associated with this application"** on its own page when the app's Callback URL differs from `PUBLIC_URL` + `/api/v1/auth/github/callback`.

### Webhook deliveries

What Recent Deliveries shows for a failed delivery:

| Response | Cause | Fix |
|---|---|---|
| `401` | Signature mismatch: `GITHUB_WEBHOOK_SECRET` differs from the app's webhook secret (or the delivery is over 5 MiB, which the API cuts short). | Set the same secret on both sides (§10 step 3 checks it), then redeliver. |
| `413` | A proxy refused the body. | Allow 5 MB bodies at the TLS proxy (§8). |
| `502` / `504` | The API is down, or the panel holds the address of an API container that was replaced. | `docker compose ps`; `docker compose restart panel` (§13.2). |
| `500` | The database or a GitHub read failed while storing the delivery. A `push` that touches CODEOWNERS fails here when nobody can read the file (no app credentials and no signed-in follower) instead of keeping stale rules. | Read the API log, fix the cause, redeliver. |
| *timed out* | The API took more than GitHub's 10 s. `pull_request` deliveries read the PR's changed files and `push` deliveries re-read CODEOWNERS, so a slow or rate-limited GitHub shows up here. | Redeliver. |
| SSL or connection error | DNS, firewall or the certificate chain. | Fix the proxy (§8); GitHub needs a trusted, complete chain while SSL verification is on. |

### Live updates

- **The timeline changes only on reload.** Something buffers `/api/v1/events/stream`. In dev tools the request should stay open; if it ends or receives nothing, turn off buffering and compression for that path at the TLS proxy (§8).
- **Changes arrive about 5 s late.** `LISTEN` is not working, usually behind a transaction-mode pooler, and the poll delivers them instead. Use a direct connection (§3).
- **The stream reconnects every few minutes.** The proxy caps connection length. It is harmless (the app reconnects and reloads), but raise the cap if you can.
- **`activity listener disconnected; reconnecting`** after a database restart or failover is expected; it reconnects by itself and catches up.

### PR data

- **A PR's files stay "not evaluated".** They have not been read yet. Check that the app has *Contents* and *Pull requests* read on that installation, and that the app credentials are set; otherwise a follower's token is needed.
- **Dependabot PRs stay "Sem análise".** The analysis reads lockfiles and repository tarballs as the GitHub App, so it needs `GITHUB_APP_ID` and the private key: without them the API warns at start, **Analisar agora** answers `503` "dependabot analysis needs the GitHub App credentials", and nothing is analysed. It also needs *Contents* read on the installation. Analyses run in the background (two at once, two minutes each); failures are logged as `dependabot analysis failed` with the PR id. Grouped updates and non-npm PRs stay "Sem análise" by design, with their own explanation.
- **Commit statuses missing** (Jenkins, Vercel and other CI that does not use check runs). They arrive as **Status** events, so the app must be subscribed to Status (§4.6) and have *Commit statuses* read. PRs stored before the subscription get theirs on their next status event, or with **Sincronizar**.
- **CODEOWNERS changes not picked up.** The rules are re-read when a push to the default branch touches `.github/CODEOWNERS`, `CODEOWNERS` or `docs/CODEOWNERS` (or when GitHub truncated a push at 20 commits), so the app must be subscribed to **Push**. The refresh reads as the GitHub App, or as a follower when the app credentials are not set.

- **A repository's readiness checklist stays on "verificando…" or shows "não verificado".** Checks run in the background from a queue in Postgres, a few at a time, and the API logs each one: `readiness: check failed` (with the repository id and the cause), `readiness: claim failed` and `readiness: recording the end of a check failed`. "Verificando…" that never ends means the queue is not being worked: look for those lines, and check that the database is reachable. Checks read as the GitHub App, or as a follower when the app credentials are not set (§6.1), so the app needs *Contents* and *Metadata* read on that installation (§4.5), and the repository needs a signed-in follower if the app is not configured. "Não verificado" means GitHub refused the branch-protection or ruleset read; the other items are still checked. Past the GitHub rate limit the queue waits for the limit to reset and resumes by itself; the checklist's "check again" action queues a repository again. Checklist state is stored, so any API replica serves it.

### Actions on GitHub

Approve, merge and `@dependabot` comments are sent with the signed-in user's own token, so they are limited by what the app may do *and* by what that user may do.

- **"GitHub denied the action" with *Resource not accessible by integration*:** the installation owner has not accepted the app's *Pull requests* / *Contents* write permission. GitHub emailed them; they accept on the installation page (§13.8).
- **`409 checks_running`:** a check run or status of the head commit has not finished; approve and merge wait for it.
- **`429 rate_limited`** with a retry time: the user's GitHub rate limit (5,000 requests per hour) is spent. A sync stops there and says how many repositories it left and when to try again.
- **Approving your own PR** is refused: GitHub never allows it, and the app does not offer it. Merging it is allowed.
