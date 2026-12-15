-- +goose Up
-- "Brief me" (docs/implementation-plan.md §8, ADR-0018). Everything another request or replica may
-- need lives here (ADR-0012); every write converges to a target state (ADR-0011).

-- One brief per PR head, reader's owned files and locale. A generation claims its row with a
-- compare-and-set on status = 'generating' and its run_id; a claim older than two minutes may be
-- taken again. body is the parsed brief as JSON; error_code the API code a failed one ended with.
CREATE TABLE IF NOT EXISTS pr_briefs (
    pull_request_id BIGINT NOT NULL REFERENCES pull_requests(id) ON DELETE CASCADE,
    head_sha TEXT NOT NULL,
    owned_files_hash TEXT NOT NULL,
    locale TEXT NOT NULL,
    status TEXT NOT NULL,
    body TEXT NOT NULL DEFAULT '',
    provider TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    input_bytes BIGINT NOT NULL DEFAULT 0,
    trimmed BOOLEAN NOT NULL DEFAULT FALSE,
    created_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    error_code TEXT NOT NULL DEFAULT '',
    run_id TEXT NOT NULL DEFAULT '',
    claimed_at TIMESTAMPTZ,
    PRIMARY KEY (pull_request_id, head_sha, owned_files_hash, locale)
);

-- The newest brief of a reader's view of a PR, whatever its head (shown as stale after a push).
CREATE INDEX IF NOT EXISTS idx_pr_briefs_latest ON pr_briefs (pull_request_id, owned_files_hash, locale, created_at);

-- One row per finished generation, keyed by its run id so a retried request counts once. A cache
-- hit or a cancelled generation adds none. No foreign key: a usage row outlives nothing it needs.
CREATE TABLE IF NOT EXISTS brief_usage (
    run_id TEXT PRIMARY KEY,
    user_id BIGINT NOT NULL,
    used_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_brief_usage_user ON brief_usage (user_id, used_at);

-- The provider's state per configuration (a SHA-256 of provider, model, base URL and key), so
-- during a rolling deploy each replica reads the row of the settings it runs. key_hint holds the
-- key's last four characters only; problems holds comma-separated codes, never text. The probe is
-- claimed by one replica at a time (claimed_by, claimed_at) once next_check_at has passed.
CREATE TABLE IF NOT EXISTS brief_provider_status (
    config_fingerprint TEXT PRIMARY KEY,
    provider TEXT NOT NULL,
    model TEXT NOT NULL,
    host TEXT NOT NULL,
    key_hint TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL,
    problems TEXT NOT NULL DEFAULT '',
    checked_at TIMESTAMPTZ,
    next_check_at TIMESTAMPTZ NOT NULL,
    claimed_by TEXT NOT NULL DEFAULT '',
    claimed_at TIMESTAMPTZ
);

-- Repositories whose team turned briefs off ("Resumos por IA" on the readiness face). The user row
-- may go away; the login stays.
CREATE TABLE IF NOT EXISTS repository_brief_optouts (
    repository_id BIGINT PRIMARY KEY REFERENCES repositories(id) ON DELETE CASCADE,
    disabled_by_user_id BIGINT REFERENCES users(id) ON DELETE SET NULL,
    disabled_by TEXT NOT NULL,
    disabled_at TIMESTAMPTZ NOT NULL
);
