-- +goose Up
-- Who caused a queued readiness check (the pusher, the user who asked; '' for a sync or the
-- backfill). It lives on the queue row, not in memory, so the timeline credits them whichever
-- replica ends up running the check (ADR-0012). Plain ADD COLUMN, like 00016: SQLite (tests) has no
-- IF NOT EXISTS for columns, and goose applies each version once.
ALTER TABLE repository_readiness_checks ADD COLUMN trigger_login TEXT NOT NULL DEFAULT '';
