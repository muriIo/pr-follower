-- +goose Up
-- Why a PR the user wrote was in their hands when the notifier last saw it (comma-separated
-- reasons, most pressing first; '' while its reviewers have it), so each new reason notifies once.
ALTER TABLE notification_watches ADD COLUMN author_turn TEXT NOT NULL DEFAULT '';
