-- Adds the FAILED run status and run.error_message, and enforces the CHECK
-- constraints on run.mode, run.status and snapshot.variant. Those constraints
-- were added to 001_init.sql after some databases had already applied it, so
-- they are missing there. Dropping and re-adding them by their default names
-- works for both kinds of database.

-- +goose Up
ALTER TABLE run DROP CONSTRAINT IF EXISTS run_mode_check;
ALTER TABLE run ADD CONSTRAINT run_mode_check CHECK (mode IN ('DUAL', 'SINGLE'));
ALTER TABLE run DROP CONSTRAINT IF EXISTS run_status_check;
ALTER TABLE run ADD CONSTRAINT run_status_check CHECK (status IN ('RUNNING', 'WAITING_USER', 'COMPLETED', 'FAILED'));
ALTER TABLE snapshot DROP CONSTRAINT IF EXISTS snapshot_variant_check;
ALTER TABLE snapshot ADD CONSTRAINT snapshot_variant_check CHECK (variant IN ('A', 'B', 'BEFORE', 'AFTER'));
ALTER TABLE run ADD COLUMN error_message TEXT;

-- +goose Down
-- Fails on the status CHECK if any run is FAILED; resolve those rows first.
ALTER TABLE run DROP COLUMN error_message;
ALTER TABLE run DROP CONSTRAINT IF EXISTS run_status_check;
ALTER TABLE run ADD CONSTRAINT run_status_check CHECK (status IN ('RUNNING', 'WAITING_USER', 'COMPLETED'));
