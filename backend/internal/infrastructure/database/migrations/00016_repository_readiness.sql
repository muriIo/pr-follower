-- +goose Up
-- Who wrote a review, as GitHub types the account: Bot | User | ... ('' = not known yet, as for
-- reviews stored before this migration; readers fall back to the "[bot]" login suffix). The default
-- keeps an unattended upgrade working. Plain ADD COLUMN, like the earlier migrations: SQLite (tests)
-- has no IF NOT EXISTS for columns, and goose applies each version once.
ALTER TABLE pr_reviews ADD COLUMN reviewer_type TEXT NOT NULL DEFAULT '';

-- The readiness checklist of a repository, one row per catalog item the last check evaluated:
-- state is the item's verdict and evidence_path the file that proved it ('' when none).
CREATE TABLE IF NOT EXISTS repository_readiness (
    repository_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    item_key TEXT NOT NULL,
    state TEXT NOT NULL,
    evidence_path TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (repository_id, item_key)
);

-- Items a person dismissed as not applicable to a repository, with who and when. The user row may
-- go away; the login stays.
CREATE TABLE IF NOT EXISTS repository_readiness_dismissals (
    repository_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    item_key TEXT NOT NULL,
    dismissed_by_user_id BIGINT REFERENCES users(id) ON DELETE SET NULL,
    dismissed_by_login TEXT NOT NULL,
    dismissed_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (repository_id, item_key)
);

-- The check queue, one row per repository: status pending | checking | done | failed, claimed by
-- any replica (ADR-0012), with the commit it read and when branch protection was last read.
CREATE TABLE IF NOT EXISTS repository_readiness_checks (
    repository_id BIGINT PRIMARY KEY REFERENCES repositories(id) ON DELETE CASCADE,
    status TEXT NOT NULL DEFAULT 'pending',
    attempts INT NOT NULL DEFAULT 0,
    claimed_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    checked_sha TEXT NOT NULL DEFAULT '',
    protection_checked_at TIMESTAMPTZ,
    error_code TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_repository_readiness_checks_queue ON repository_readiness_checks (status, claimed_at);
