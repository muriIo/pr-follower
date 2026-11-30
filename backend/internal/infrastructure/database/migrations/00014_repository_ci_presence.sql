-- +goose Up
-- Whether a repository runs CI on its PRs, learned from them: '' (nothing learned) | present (a PR
-- reported a check) | absent (a PR was merged without any). Until a new commit's first check reports,
-- GitHub shows a PR of a repository with CI exactly like one without; this memory tells them apart,
-- so approving and merging wait for the CI to start.
ALTER TABLE repositories ADD COLUMN ci_presence TEXT NOT NULL DEFAULT '';

-- What the stored checks already teach: a repository whose PRs reported a check run or a commit
-- status has CI.
UPDATE repositories SET ci_presence = 'present'
WHERE ci_presence = ''
  AND (
    EXISTS (
        SELECT 1 FROM pr_check_runs c
        JOIN pull_requests p ON p.repository_id = c.repository_id AND p.head_sha = c.head_sha
        WHERE c.repository_id = repositories.id
    )
    OR EXISTS (
        SELECT 1 FROM pr_commit_statuses s
        JOIN pull_requests p ON p.repository_id = s.repository_id AND p.head_sha = s.head_sha
        WHERE s.repository_id = repositories.id
    )
  );
