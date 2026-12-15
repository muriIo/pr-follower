-- name: UpsertUser :one
INSERT INTO users (github_id, login, name, avatar_url, teams_json, encrypted_token, encrypted_refresh_token, access_token_expires_at, refresh_token_expires_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, CURRENT_TIMESTAMP)
ON CONFLICT (github_id) DO UPDATE SET
    login = EXCLUDED.login,
    name = EXCLUDED.name,
    avatar_url = EXCLUDED.avatar_url,
    teams_json = EXCLUDED.teams_json,
    encrypted_token = EXCLUDED.encrypted_token,
    encrypted_refresh_token = EXCLUDED.encrypted_refresh_token,
    access_token_expires_at = EXCLUDED.access_token_expires_at,
    refresh_token_expires_at = EXCLUDED.refresh_token_expires_at,
    updated_at = CURRENT_TIMESTAMP
RETURNING id, github_id, login, name, avatar_url, teams_json, encrypted_token, created_at, updated_at, encrypted_refresh_token, access_token_expires_at, refresh_token_expires_at;

-- name: GetUserByID :one
SELECT id, github_id, login, name, avatar_url, teams_json, encrypted_token, created_at, updated_at, encrypted_refresh_token, access_token_expires_at, refresh_token_expires_at
FROM users
WHERE id = $1;

-- name: GetUserByGitHubID :one
SELECT id, github_id, login, name, avatar_url, teams_json, encrypted_token, created_at, updated_at, encrypted_refresh_token, access_token_expires_at, refresh_token_expires_at
FROM users
WHERE github_id = $1;

-- name: UpsertRepository :one
INSERT INTO repositories (github_repo_id, installation_id, owner, name, full_name, default_branch, codeowners_json, access, codeowners_status, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, CURRENT_TIMESTAMP)
ON CONFLICT (github_repo_id) DO UPDATE SET
    installation_id = EXCLUDED.installation_id,
    access = EXCLUDED.access,
    codeowners_status = EXCLUDED.codeowners_status,
    owner = EXCLUDED.owner,
    name = EXCLUDED.name,
    full_name = EXCLUDED.full_name,
    default_branch = EXCLUDED.default_branch,
    codeowners_json = EXCLUDED.codeowners_json,
    updated_at = CURRENT_TIMESTAMP
RETURNING id, github_repo_id, installation_id, owner, name, full_name, default_branch, codeowners_json, created_at, updated_at, access, codeowners_status, ci_presence;

-- name: GetRepositoryByID :one
SELECT id, github_repo_id, installation_id, owner, name, full_name, default_branch, codeowners_json, created_at, updated_at, access, codeowners_status, ci_presence
FROM repositories
WHERE id = $1;

-- name: GetRepositoryByGitHubRepoID :one
SELECT id, github_repo_id, installation_id, owner, name, full_name, default_branch, codeowners_json, created_at, updated_at, access, codeowners_status, ci_presence
FROM repositories
WHERE github_repo_id = $1;

-- name: ListFollowedRepositoriesByUser :many
SELECT r.id, r.github_repo_id, r.installation_id, r.owner, r.name, r.full_name, r.default_branch, r.codeowners_json, r.created_at, r.updated_at, r.access, r.codeowners_status, r.ci_presence
FROM repositories r
JOIN user_repo_follows urf ON urf.repository_id = r.id
WHERE urf.user_id = $1
ORDER BY r.full_name ASC;

-- name: FollowRepository :exec
INSERT INTO user_repo_follows (user_id, repository_id)
VALUES ($1, $2)
ON CONFLICT (user_id, repository_id) DO NOTHING;

-- name: UnfollowRepository :exec
DELETE FROM user_repo_follows
WHERE user_id = $1 AND repository_id = $2;

-- name: UpsertPullRequest :one
INSERT INTO pull_requests (
    repository_id, repository_name, github_pr_id, number, title, author_login, html_url,
    is_dependabot, is_draft, state, mergeable_state, ci_status, head_sha, base_ref,
    claimed_by_user_id, claimed_by_login, updated_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7,
    $8, $9, $10, $11, $12, $13, $14,
    $15, $16, CURRENT_TIMESTAMP
)
ON CONFLICT (github_pr_id) DO UPDATE SET
    title = EXCLUDED.title,
    is_draft = EXCLUDED.is_draft,
    state = EXCLUDED.state,
    mergeable_state = EXCLUDED.mergeable_state,
    ci_status = EXCLUDED.ci_status,
    head_sha = EXCLUDED.head_sha,
    claimed_by_user_id = EXCLUDED.claimed_by_user_id,
    claimed_by_login = EXCLUDED.claimed_by_login,
    updated_at = CURRENT_TIMESTAMP
RETURNING id, repository_id, repository_name, github_pr_id, number, title, author_login, html_url,
          is_dependabot, is_draft, state, mergeable_state, ci_status, head_sha, base_ref,
          claimed_by_user_id, claimed_by_login, updated_at;

-- name: AdvancePullRequestGitHubVersion :execrows
-- Moves a PR's GitHub version forward only: no row is written when the stored one is newer.
INSERT INTO pull_request_github_versions (pull_request_id, github_updated_at)
VALUES ($1, $2)
ON CONFLICT (pull_request_id) DO UPDATE SET github_updated_at = EXCLUDED.github_updated_at
WHERE pull_request_github_versions.github_updated_at <= EXCLUDED.github_updated_at;

-- name: GetPullRequestByID :one
SELECT id, repository_id, repository_name, github_pr_id, number, title, author_login, html_url,
       is_dependabot, is_draft, state, mergeable_state, ci_status, head_sha, base_ref,
       claimed_by_user_id, claimed_by_login, updated_at
FROM pull_requests
WHERE id = $1;

-- name: GetPullRequestByRepoAndNumber :one
SELECT id, repository_id, repository_name, github_pr_id, number, title, author_login, html_url,
       is_dependabot, is_draft, state, mergeable_state, ci_status, head_sha, base_ref,
       claimed_by_user_id, claimed_by_login, updated_at
FROM pull_requests
WHERE repository_id = $1 AND number = $2;

-- name: UpsertDependabotAnalysis :one
INSERT INTO dependabot_analyses (
    pull_request_id, head_sha, ecosystem, package_name, from_version, to_version,
    semver_bump_type, is_direct_dep, dep_scope, risk_verdict, risk_score,
    verdict_summary_key, path_graph_json, blast_radius_json, advisories_json, updated_at
) VALUES (
    $1, $2, $3, $4, $5, $6,
    $7, $8, $9, $10, $11,
    $12, $13, $14, $15, CURRENT_TIMESTAMP
)
ON CONFLICT (pull_request_id, head_sha) DO UPDATE SET
    risk_verdict = EXCLUDED.risk_verdict,
    risk_score = EXCLUDED.risk_score,
    verdict_summary_key = EXCLUDED.verdict_summary_key,
    path_graph_json = EXCLUDED.path_graph_json,
    blast_radius_json = EXCLUDED.blast_radius_json,
    advisories_json = EXCLUDED.advisories_json,
    updated_at = CURRENT_TIMESTAMP
RETURNING id, pull_request_id, head_sha, ecosystem, package_name, from_version, to_version,
          semver_bump_type, is_direct_dep, dep_scope, risk_verdict, risk_score,
          verdict_summary_key, path_graph_json, blast_radius_json, advisories_json, updated_at;

-- name: GetDependabotAnalysisByPRAndSHA :one
SELECT id, pull_request_id, head_sha, ecosystem, package_name, from_version, to_version,
       semver_bump_type, is_direct_dep, dep_scope, risk_verdict, risk_score,
       verdict_summary_key, path_graph_json, blast_radius_json, advisories_json, updated_at
FROM dependabot_analyses
WHERE pull_request_id = $1 AND head_sha = $2;

-- name: UpsertUserPRState :one
INSERT INTO pr_user_states (
    pull_request_id, user_id, turn_state, team_already_approved, approved_by_login,
    snoozed_until_condition, snoozed_at_sha, owned_files_json, updated_at
) VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, CURRENT_TIMESTAMP
)
ON CONFLICT (pull_request_id, user_id) DO UPDATE SET
    turn_state = EXCLUDED.turn_state,
    team_already_approved = EXCLUDED.team_already_approved,
    approved_by_login = EXCLUDED.approved_by_login,
    snoozed_until_condition = EXCLUDED.snoozed_until_condition,
    snoozed_at_sha = EXCLUDED.snoozed_at_sha,
    owned_files_json = EXCLUDED.owned_files_json,
    updated_at = CURRENT_TIMESTAMP
RETURNING id, pull_request_id, user_id, turn_state, team_already_approved, approved_by_login,
          snoozed_until_condition, snoozed_at_sha, owned_files_json, updated_at;

-- name: GetUserPRState :one
SELECT id, pull_request_id, user_id, turn_state, team_already_approved, approved_by_login,
       snoozed_until_condition, snoozed_at_sha, owned_files_json, updated_at
FROM pr_user_states
WHERE pull_request_id = $1 AND user_id = $2;

-- name: CreateSession :exec
-- idempotent: token_hash is the SHA-256 of a random 256-bit token, so a retry cannot collide.
INSERT INTO sessions (token_hash, user_id, expires_at)
VALUES ($1, $2, $3);

-- name: GetSessionByTokenHash :one
SELECT token_hash, user_id, expires_at, created_at
FROM sessions
WHERE token_hash = $1;

-- name: DeleteSession :exec
DELETE FROM sessions
WHERE token_hash = $1;

-- name: DeleteExpiredSessions :execrows
-- A session expires at expires_at (Unix seconds), like entity.Session.IsExpired.
DELETE FROM sessions
WHERE expires_at <= $1;

-- name: ListRepositoriesByInstallation :many
SELECT id, github_repo_id, installation_id, owner, name, full_name, default_branch, codeowners_json, created_at, updated_at, access, codeowners_status, ci_presence
FROM repositories
WHERE installation_id = $1
ORDER BY full_name ASC;

-- name: RecordRepositoryCIPresence :execrows
-- Writes only a change, so the caller knows whether it learned something new (ADR-0011).
UPDATE repositories
SET ci_presence = $2, updated_at = CURRENT_TIMESTAMP
WHERE id = $1 AND ci_presence <> $2;

-- name: UpdateRepositoryAccess :exec
UPDATE repositories
SET installation_id = $2, access = $3, updated_at = CURRENT_TIMESTAMP
WHERE id = $1;

-- name: CountUserRepositoryFollow :one
SELECT COUNT(*) FROM user_repo_follows
WHERE user_id = $1 AND repository_id = $2;

-- name: UpsertCheckRun :exec
INSERT INTO pr_check_runs (check_run_id, repository_id, head_sha, name, status, conclusion, title, details_url, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, CURRENT_TIMESTAMP)
ON CONFLICT (check_run_id) DO UPDATE SET
    head_sha = EXCLUDED.head_sha,
    name = EXCLUDED.name,
    status = EXCLUDED.status,
    conclusion = EXCLUDED.conclusion,
    title = EXCLUDED.title,
    details_url = EXCLUDED.details_url,
    updated_at = CURRENT_TIMESTAMP;

-- name: GetCheckRun :one
SELECT check_run_id, repository_id, head_sha, name, status, conclusion, title, details_url
FROM pr_check_runs
WHERE check_run_id = $1;

-- name: ListCheckRunsByHead :many
SELECT check_run_id, repository_id, head_sha, name, status, conclusion, title, details_url
FROM pr_check_runs
WHERE repository_id = $1 AND head_sha = $2
ORDER BY check_run_id ASC;

-- name: UpsertCommitStatus :exec
INSERT INTO pr_commit_statuses (status_id, repository_id, head_sha, context, state, description, target_url, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, CURRENT_TIMESTAMP)
ON CONFLICT (status_id) DO UPDATE SET
    head_sha = EXCLUDED.head_sha,
    context = EXCLUDED.context,
    state = EXCLUDED.state,
    description = EXCLUDED.description,
    target_url = EXCLUDED.target_url,
    updated_at = CURRENT_TIMESTAMP;

-- name: GetCommitStatus :one
SELECT status_id, repository_id, head_sha, context, state, description, target_url
FROM pr_commit_statuses
WHERE status_id = $1;

-- name: ListCommitStatusesByHead :many
SELECT status_id, repository_id, head_sha, context, state, description, target_url
FROM pr_commit_statuses
WHERE repository_id = $1 AND head_sha = $2
ORDER BY status_id ASC;

-- name: ListOpenPullRequestsByHead :many
SELECT id, repository_id, repository_name, github_pr_id, number, title, author_login, html_url,
       is_dependabot, is_draft, state, mergeable_state, ci_status, head_sha, base_ref,
       claimed_by_user_id, claimed_by_login, updated_at
FROM pull_requests
WHERE repository_id = $1 AND head_sha = $2 AND state = 'OPEN'
ORDER BY number ASC;

-- name: UpsertPullRequestChangedFiles :exec
INSERT INTO pr_changed_files (pull_request_id, head_sha, files_json, updated_at)
VALUES ($1, $2, $3, CURRENT_TIMESTAMP)
ON CONFLICT (pull_request_id) DO UPDATE SET
    head_sha = EXCLUDED.head_sha,
    files_json = EXCLUDED.files_json,
    updated_at = CURRENT_TIMESTAMP;

-- name: ListRepositoryFollowerIDs :many
SELECT user_id FROM user_repo_follows
WHERE repository_id = $1
ORDER BY user_id ASC;

-- name: GetPullRequestReview :one
SELECT github_review_id, pull_request_id, reviewer_login, reviewer_type, state, commit_sha, submitted_at
FROM pr_reviews
WHERE github_review_id = $1;

-- name: UpsertPullRequestReview :exec
INSERT INTO pr_reviews (github_review_id, pull_request_id, reviewer_login, reviewer_type, state, commit_sha, submitted_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, CURRENT_TIMESTAMP)
ON CONFLICT (github_review_id) DO UPDATE SET
    reviewer_type = CASE WHEN EXCLUDED.reviewer_type = '' THEN pr_reviews.reviewer_type ELSE EXCLUDED.reviewer_type END,
    state = EXCLUDED.state,
    commit_sha = EXCLUDED.commit_sha,
    updated_at = CURRENT_TIMESTAMP;

-- name: InsertActivityEvent :one
-- idempotent: a log, not state. Webhooks only publish when state changed (ADR-0011), and a repeated activity is a repeated fact; readers deliver by seq, so a retry costs at most one duplicate row.
INSERT INTO activity_events (event_id, type, repository_id, repository_name, pull_request_id, pr_number, actor_login, params_json, occurred_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING seq;

-- name: ListActivityEventsSince :many
SELECT seq, event_id, type, repository_id, repository_name, pull_request_id, pr_number, actor_login, params_json, occurred_at
FROM activity_events
WHERE seq > $1
ORDER BY seq ASC
LIMIT $2;

-- name: ListRecentActivityEventsByRepository :many
SELECT seq, event_id, type, repository_id, repository_name, pull_request_id, pr_number, actor_login, params_json, occurred_at
FROM activity_events
WHERE repository_id = $1
ORDER BY seq DESC
LIMIT $2;

-- name: GetLatestActivitySeq :one
SELECT CAST(COALESCE(MAX(seq), 0) AS BIGINT) AS seq FROM activity_events;

-- name: DeleteActivityEventsBefore :execrows
DELETE FROM activity_events WHERE occurred_at < $1;

-- name: ClaimSyncJob :one
-- Starts a run unless one is going (running with a fresh heartbeat). No row back means not claimed.
INSERT INTO sync_jobs (
    user_id, run_id, state, progress_total, progress_done, progress_current,
    result_json, error_json, cancel_requested, started_at, heartbeat_ms, finished_at
) VALUES (
    sqlc.arg(user_id), sqlc.arg(run_id), 'running', 0, 0, '', '', '', FALSE, sqlc.arg(started_at), sqlc.arg(heartbeat_ms), NULL
)
ON CONFLICT (user_id) DO UPDATE SET
    run_id = EXCLUDED.run_id,
    state = 'running',
    progress_total = 0,
    progress_done = 0,
    progress_current = '',
    result_json = '',
    error_json = '',
    cancel_requested = FALSE,
    started_at = EXCLUDED.started_at,
    heartbeat_ms = EXCLUDED.heartbeat_ms,
    finished_at = NULL
WHERE sync_jobs.state <> 'running' OR sync_jobs.heartbeat_ms < sqlc.arg(stale_before_ms)
RETURNING run_id;

-- name: GetSyncJob :one
SELECT user_id, run_id, state, progress_total, progress_done, progress_current, result_json, error_json,
       cancel_requested, started_at, heartbeat_ms, finished_at
FROM sync_jobs
WHERE user_id = $1;

-- name: HeartbeatSyncJob :one
UPDATE sync_jobs
SET progress_total = sqlc.arg(progress_total),
    progress_done = sqlc.arg(progress_done),
    progress_current = sqlc.arg(progress_current),
    heartbeat_ms = sqlc.arg(heartbeat_ms)
WHERE user_id = sqlc.arg(user_id) AND run_id = sqlc.arg(run_id) AND state = 'running'
RETURNING cancel_requested;

-- name: FinishSyncJob :exec
UPDATE sync_jobs
SET state = sqlc.arg(state),
    progress_total = sqlc.arg(progress_total),
    progress_done = sqlc.arg(progress_done),
    progress_current = sqlc.arg(progress_current),
    result_json = sqlc.arg(result_json),
    error_json = sqlc.arg(error_json),
    heartbeat_ms = sqlc.arg(heartbeat_ms),
    finished_at = sqlc.arg(finished_at)
WHERE user_id = sqlc.arg(user_id) AND run_id = sqlc.arg(run_id);

-- name: RequestSyncJobCancel :execrows
UPDATE sync_jobs
SET cancel_requested = TRUE
WHERE user_id = sqlc.arg(user_id) AND state = 'running' AND heartbeat_ms >= sqlc.arg(stale_before_ms);

-- name: UpsertAnalysisFailure :exec
INSERT INTO dependabot_analysis_failures (pull_request_id, head_sha, error_kind, message, failed_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (pull_request_id, head_sha) DO UPDATE SET
    error_kind = EXCLUDED.error_kind,
    message = EXCLUDED.message,
    failed_at = EXCLUDED.failed_at;

-- name: GetAnalysisFailure :one
SELECT pull_request_id, head_sha, error_kind, message, failed_at
FROM dependabot_analysis_failures
WHERE pull_request_id = $1 AND head_sha = $2;

-- name: ListUsersWithAccess :many
-- ADR-0015: the users who can still read stored data (a session or a followed repository).
SELECT u.id, u.github_id, u.login
FROM users u
WHERE EXISTS (SELECT 1 FROM sessions s WHERE s.user_id = u.id)
   OR EXISTS (SELECT 1 FROM user_repo_follows f WHERE f.user_id = u.id)
ORDER BY u.id ASC;

-- name: DeleteUserSessions :execrows
DELETE FROM sessions
WHERE user_id = $1;

-- name: DeleteUserFollows :execrows
DELETE FROM user_repo_follows
WHERE user_id = $1;

-- name: DeleteUserPRStates :execrows
DELETE FROM pr_user_states
WHERE user_id = $1;

-- name: DeleteUserSyncJob :execrows
DELETE FROM sync_jobs
WHERE user_id = $1;

-- name: InsertNotification :one
-- idempotent: a second reading of the same activity hits (user_id, dedup_key) and returns no row (ADR-0011, ADR-0017).
INSERT INTO notifications (
    user_id, dedup_key, kind, reason, repository_id, repository_name, pull_request_id, pr_number,
    pr_title, commit_sha, actor_login, details_json, created_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
ON CONFLICT (user_id, dedup_key) DO NOTHING
RETURNING id;

-- name: ListNotificationsBefore :many
SELECT id, user_id, kind, reason, repository_id, repository_name, pull_request_id, pr_number,
       pr_title, commit_sha, actor_login, details_json, created_at, read_at
FROM notifications
WHERE user_id = $1 AND id < $2
ORDER BY id DESC
LIMIT $3;

-- name: ListNotificationsSince :many
SELECT id, user_id, kind, reason, repository_id, repository_name, pull_request_id, pr_number,
       pr_title, commit_sha, actor_login, details_json, created_at, read_at
FROM notifications
WHERE id > $1
ORDER BY id ASC
LIMIT $2;

-- name: GetLatestNotificationID :one
SELECT CAST(COALESCE(MAX(id), 0) AS BIGINT) AS id FROM notifications;

-- name: CountUnreadNotifications :one
SELECT COUNT(*) FROM notifications WHERE user_id = $1 AND read_at IS NULL;

-- name: MarkNotificationRead :execrows
UPDATE notifications SET read_at = $3 WHERE user_id = $1 AND id = $2 AND read_at IS NULL;

-- name: MarkAllNotificationsRead :execrows
UPDATE notifications SET read_at = $2 WHERE user_id = $1 AND read_at IS NULL;

-- name: DeleteNotificationsBefore :execrows
DELETE FROM notifications WHERE created_at < $1;

-- name: GetNotificationSettings :one
SELECT user_id, paused, popups_off, updated_at FROM notification_settings WHERE user_id = $1;

-- name: UpsertNotificationSettings :exec
INSERT INTO notification_settings (user_id, paused, popups_off, updated_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT (user_id) DO UPDATE SET
    paused = EXCLUDED.paused,
    popups_off = EXCLUDED.popups_off,
    updated_at = EXCLUDED.updated_at;

-- name: GetNotificationWatch :one
SELECT user_id, pull_request_id, repository_id, turn, head_sha, approved_sha, risk, author_turn
FROM notification_watches
WHERE user_id = $1 AND pull_request_id = $2;

-- name: UpsertNotificationWatch :exec
INSERT INTO notification_watches (user_id, pull_request_id, repository_id, turn, head_sha, approved_sha, risk, author_turn)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (user_id, pull_request_id) DO UPDATE SET
    repository_id = EXCLUDED.repository_id,
    turn = EXCLUDED.turn,
    head_sha = EXCLUDED.head_sha,
    approved_sha = EXCLUDED.approved_sha,
    risk = EXCLUDED.risk,
    author_turn = EXCLUDED.author_turn;

-- name: HasNotificationBaseline :one
SELECT COUNT(*) FROM notification_baselines WHERE user_id = $1 AND repository_id = $2;

-- name: InsertNotificationBaseline :exec
INSERT INTO notification_baselines (user_id, repository_id, created_at)
VALUES ($1, $2, $3)
ON CONFLICT (user_id, repository_id) DO NOTHING;

-- name: ListFollowsWithoutNotificationBaseline :many
SELECT f.user_id, f.repository_id
FROM user_repo_follows f
WHERE NOT EXISTS (
    SELECT 1 FROM notification_baselines b
    WHERE b.user_id = f.user_id AND b.repository_id = f.repository_id
)
ORDER BY f.user_id, f.repository_id
LIMIT $1;

-- name: DeleteUnfollowedNotificationWatches :execrows
-- An unfollow forgets what the notifier saw, so following again starts silently from scratch.
DELETE FROM notification_watches
WHERE NOT EXISTS (
    SELECT 1 FROM user_repo_follows f
    WHERE f.user_id = notification_watches.user_id AND f.repository_id = notification_watches.repository_id
);

-- name: DeleteUnfollowedNotificationBaselines :execrows
DELETE FROM notification_baselines
WHERE NOT EXISTS (
    SELECT 1 FROM user_repo_follows f
    WHERE f.user_id = notification_baselines.user_id AND f.repository_id = notification_baselines.repository_id
);

-- name: GetLogPosition :one
SELECT seq FROM log_positions WHERE name = $1;

-- name: SaveLogPosition :exec
INSERT INTO log_positions (name, seq) VALUES ($1, $2)
ON CONFLICT (name) DO UPDATE SET seq = EXCLUDED.seq;

-- name: ListReadinessItemsOfRepository :many
SELECT item_key, state, evidence_path FROM repository_readiness WHERE repository_id = $1;

-- name: InsertReadinessItem :execrows
-- A first sight of an item; zero rows back means another writer stored it first.
INSERT INTO repository_readiness (repository_id, item_key, state, evidence_path, updated_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (repository_id, item_key) DO NOTHING;

-- name: ChangeReadinessItemState :execrows
-- Compare-and-set: only the writer that saw previous_state moves the item, so one change is
-- announced once even when two replicas save at the same time.
UPDATE repository_readiness
SET state = sqlc.arg(state), evidence_path = sqlc.arg(evidence_path), updated_at = sqlc.arg(updated_at)
WHERE repository_id = sqlc.arg(repository_id) AND item_key = sqlc.arg(item_key) AND state = sqlc.arg(previous_state);

-- name: SetReadinessItemEvidence :exec
UPDATE repository_readiness SET evidence_path = $3, updated_at = $4
WHERE repository_id = $1 AND item_key = $2 AND evidence_path <> $3;

-- name: InsertReadinessDismissal :execrows
-- The first dismissal wins: a second one changes nothing, so zero rows back means "already there".
INSERT INTO repository_readiness_dismissals (repository_id, item_key, dismissed_by_user_id, dismissed_by_login, dismissed_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (repository_id, item_key) DO NOTHING;

-- name: DeleteReadinessDismissal :execrows
DELETE FROM repository_readiness_dismissals WHERE repository_id = $1 AND item_key = $2;

-- name: EnqueueReadinessCheck :execrows
-- Makes the check pending: a new row, a finished or failed one, or one whose claim went stale.
-- A pending check, or one whose claim is alive, is left as it is (zero rows back).
INSERT INTO repository_readiness_checks (repository_id, status, trigger_login)
VALUES (sqlc.arg(repository_id), 'pending', sqlc.arg(trigger_login))
ON CONFLICT (repository_id) DO UPDATE SET
    status = 'pending',
    trigger_login = EXCLUDED.trigger_login
WHERE repository_readiness_checks.status IN ('done', 'failed')
   OR (repository_readiness_checks.status = 'checking' AND repository_readiness_checks.claimed_at < sqlc.arg(stale_before));

-- name: ReplaceReadinessCheckTrigger :exec
-- A check that is already waiting is credited to whoever asked for it last.
UPDATE repository_readiness_checks SET trigger_login = $2 WHERE repository_id = $1 AND status = 'pending';

-- name: InsertMissingReadinessCheck :execrows
-- Only for repositories that exist and have no row yet.
INSERT INTO repository_readiness_checks (repository_id, status)
SELECT id, 'pending' FROM repositories WHERE id = $1
ON CONFLICT (repository_id) DO NOTHING;

-- name: ListReadinessCheckCandidates :many
-- The checks a claim may try, in a stable order.
SELECT repository_id FROM repository_readiness_checks
WHERE status = 'pending' OR (status = 'checking' AND claimed_at < sqlc.arg(stale_before))
ORDER BY repository_id
LIMIT sqlc.arg(max_rows);

-- name: ClaimReadinessCheck :one
-- Compare-and-set on the status: of two replicas trying the same row, one gets it and the other
-- gets no row back (Postgres makes the second wait for the first and then re-reads the row).
UPDATE repository_readiness_checks
SET status = 'checking', claimed_at = sqlc.arg(claimed_at), attempts = attempts + 1
WHERE repository_id = sqlc.arg(repository_id)
  AND (status = 'pending' OR (status = 'checking' AND claimed_at < sqlc.arg(stale_before)))
RETURNING repository_id, status, attempts, claimed_at, finished_at, checked_sha, protection_checked_at, error_code, trigger_login;

-- name: FinishReadinessCheck :execrows
-- Ends a claim as done or failed. Only the claim that still holds the row may end it.
UPDATE repository_readiness_checks
SET status = sqlc.arg(status), finished_at = sqlc.arg(finished_at), checked_sha = sqlc.arg(checked_sha),
    protection_checked_at = sqlc.arg(protection_checked_at), error_code = sqlc.arg(error_code)
WHERE repository_id = sqlc.arg(repository_id) AND status = 'checking' AND claimed_at = sqlc.arg(claimed_at);

-- name: HandBackReadinessCheck :execrows
-- Gives an unfinished claim back to the queue without touching what the last finished check read.
UPDATE repository_readiness_checks SET status = 'pending'
WHERE repository_id = sqlc.arg(repository_id) AND status = 'checking' AND claimed_at = sqlc.arg(claimed_at);

-- name: GetBrief :one
SELECT pull_request_id, head_sha, owned_files_hash, locale, status, body, provider, model, input_bytes,
       trimmed, created_by, created_at, error_code, run_id, claimed_at, provider_host
FROM pr_briefs
WHERE pull_request_id = $1 AND head_sha = $2 AND owned_files_hash = $3 AND locale = $4;

-- name: LatestBrief :one
SELECT pull_request_id, head_sha, owned_files_hash, locale, status, body, provider, model, input_bytes,
       trimmed, created_by, created_at, error_code, run_id, claimed_at, provider_host
FROM pr_briefs
WHERE pull_request_id = $1 AND owned_files_hash = $2 AND locale = $3
ORDER BY created_at DESC
LIMIT 1;

-- name: InsertBriefClaim :execrows
-- A first claim of the key; zero rows back means a row is already there.
INSERT INTO pr_briefs (pull_request_id, head_sha, owned_files_hash, locale, status, created_by, created_at, run_id, claimed_at)
VALUES ($1, $2, $3, $4, 'generating', $5, $6, $7, $6)
ON CONFLICT (pull_request_id, head_sha, owned_files_hash, locale) DO NOTHING;

-- name: TakeBriefClaim :execrows
-- Compare-and-set: takes a failed row, a stale claim, or a row in also_status ('ready' to replace a
-- brief, 'failed' otherwise). A live claim, or a ready brief not replaced, is left alone (zero rows).
-- A ready brief stays on the row until FinishBrief, so RestoreBrief can put it back: a generating row
-- has a body only then.
UPDATE pr_briefs
SET status = 'generating', error_code = '',
    body = CASE WHEN status = 'failed' THEN '' ELSE body END,
    created_by = CASE WHEN status = 'failed' OR body = '' THEN sqlc.arg(created_by) ELSE created_by END,
    created_at = CASE WHEN status = 'failed' OR body = '' THEN sqlc.arg(claimed_at) ELSE created_at END,
    run_id = sqlc.arg(run_id), claimed_at = sqlc.arg(claimed_at)
WHERE pull_request_id = sqlc.arg(pull_request_id) AND head_sha = sqlc.arg(head_sha)
  AND owned_files_hash = sqlc.arg(owned_files_hash) AND locale = sqlc.arg(locale)
  AND (status = 'failed'
       OR (status = 'generating' AND claimed_at < sqlc.arg(stale_before))
       OR status = sqlc.arg(also_status));

-- name: FinishBrief :execrows
-- Only the run that still holds the claim may end it.
UPDATE pr_briefs
SET status = sqlc.arg(status), body = sqlc.arg(body), provider = sqlc.arg(provider), model = sqlc.arg(model),
    input_bytes = sqlc.arg(input_bytes), trimmed = sqlc.arg(trimmed), error_code = sqlc.arg(error_code),
    created_by = sqlc.arg(created_by), created_at = sqlc.arg(created_at), claimed_at = NULL, provider_host = sqlc.arg(provider_host)
WHERE pull_request_id = sqlc.arg(pull_request_id) AND head_sha = sqlc.arg(head_sha)
  AND owned_files_hash = sqlc.arg(owned_files_hash) AND locale = sqlc.arg(locale)
  AND status = 'generating' AND run_id = sqlc.arg(run_id);

-- name: RestoreBrief :execrows
-- Ends a run by putting back the ready brief it was replacing; zero rows when there was none.
UPDATE pr_briefs
SET status = 'ready', claimed_at = NULL
WHERE pull_request_id = $1 AND head_sha = $2 AND owned_files_hash = $3 AND locale = $4
  AND status = 'generating' AND run_id = $5 AND body <> '';

-- name: ReleaseBrief :execrows
DELETE FROM pr_briefs
WHERE pull_request_id = $1 AND head_sha = $2 AND owned_files_hash = $3 AND locale = $4
  AND status = 'generating' AND run_id = $5;

-- name: InsertBriefUsage :exec
INSERT INTO brief_usage (run_id, user_id, used_at) VALUES ($1, $2, $3)
ON CONFLICT (run_id) DO NOTHING;

-- name: CountBriefUsage :one
SELECT COUNT(*) FROM brief_usage WHERE user_id = $1 AND used_at >= $2;

-- name: GetBriefOptout :one
SELECT repository_id, disabled_by, disabled_at FROM repository_brief_optouts WHERE repository_id = $1;

-- name: InsertBriefOptout :execrows
-- The first opt-out wins: zero rows back means briefs were already off.
INSERT INTO repository_brief_optouts (repository_id, disabled_by_user_id, disabled_by, disabled_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT (repository_id) DO NOTHING;

-- name: DeleteBriefOptout :execrows
DELETE FROM repository_brief_optouts WHERE repository_id = $1;

-- name: GetBriefStatus :one
SELECT config_fingerprint, provider, model, host, key_hint, state, problems, checked_at, next_check_at
FROM brief_provider_status WHERE config_fingerprint = $1;

-- name: InsertBriefStatus :exec
INSERT INTO brief_provider_status (config_fingerprint, provider, model, host, key_hint, state, problems, next_check_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (config_fingerprint) DO NOTHING;

-- name: ClaimBriefProbe :execrows
-- Compare-and-set: one replica probes once the next check is due and no live claim holds the row.
UPDATE brief_provider_status SET claimed_by = sqlc.arg(claimed_by), claimed_at = sqlc.arg(now)
WHERE config_fingerprint = sqlc.arg(config_fingerprint) AND next_check_at <= sqlc.arg(now)
  AND (claimed_at IS NULL OR claimed_at < sqlc.arg(stale_before));

-- name: ChangeBriefState :execrows
-- Compare-and-set on what the writer last read: of two replicas recording the same move, one
-- changes the row and the other gets zero rows back (and only touches it).
UPDATE brief_provider_status
SET state = sqlc.arg(state), problems = sqlc.arg(problems), provider = sqlc.arg(provider), model = sqlc.arg(model),
    host = sqlc.arg(host), key_hint = sqlc.arg(key_hint), checked_at = sqlc.arg(checked_at),
    next_check_at = sqlc.arg(next_check_at), claimed_by = '', claimed_at = NULL
WHERE config_fingerprint = sqlc.arg(config_fingerprint)
  AND state = sqlc.arg(previous_state) AND problems = sqlc.arg(previous_problems);

-- name: TouchBriefStatus :exec
-- Records a check that moved nothing, and releases the probe claim.
UPDATE brief_provider_status
SET checked_at = sqlc.arg(checked_at), next_check_at = sqlc.arg(next_check_at), claimed_by = '', claimed_at = NULL
WHERE config_fingerprint = sqlc.arg(config_fingerprint);
