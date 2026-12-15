-- +goose Up
-- The host a brief was made on, beside its provider: 'openai' is any server that speaks that API, so
-- only the host tells a reader whether the code went to OpenAI or to the operator's own server.
-- '' for a brief made before this column. Plain ADD COLUMN, like 00017.
ALTER TABLE pr_briefs ADD COLUMN provider_host TEXT NOT NULL DEFAULT '';
