-- Adds the FAILED run status and run.error_message, and enforces the CHECK
-- constraints on run.mode, run.status and snapshot.variant. Those constraints
-- were added to 001_init.sql after some databases had already applied it, so
-- they are missing there.
--
-- SQLite cannot alter a CHECK constraint, so run and snapshot are rebuilt
-- (create new table, copy rows, drop old, rename). Dropping a table runs an
-- implicit DELETE, which would cascade to snapshot and diff if foreign keys
-- were enabled on this connection. goose leaves them off; the guard below
-- aborts the migration, before any change, if they are on.

-- +goose Up
CREATE TEMP TABLE migration_003_guard (foreign_keys_must_be_off INTEGER CHECK (foreign_keys_must_be_off = 0));
INSERT INTO migration_003_guard SELECT foreign_keys FROM pragma_foreign_keys;
DROP TABLE migration_003_guard;

CREATE TABLE run_new (
	id TEXT PRIMARY KEY,
	suite_id TEXT NOT NULL,
	mode TEXT NOT NULL CHECK (mode IN ('DUAL', 'SINGLE')),
	status TEXT NOT NULL CHECK (status IN ('RUNNING', 'WAITING_USER', 'COMPLETED', 'FAILED')),
	base_a TEXT,
	base_b TEXT,
	base_single TEXT,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	error_message TEXT,
	FOREIGN KEY (suite_id) REFERENCES suite(id) ON DELETE CASCADE
);
INSERT INTO run_new (id, suite_id, mode, status, base_a, base_b, base_single, created_at)
	SELECT id, suite_id, mode, status, base_a, base_b, base_single, created_at FROM run;
DROP TABLE run;
ALTER TABLE run_new RENAME TO run;
CREATE INDEX IF NOT EXISTS idx_run_suite_id ON run(suite_id);

CREATE TABLE snapshot_new (
	id TEXT PRIMARY KEY,
	run_id TEXT NOT NULL,
	step_id TEXT NOT NULL,
	variant TEXT NOT NULL CHECK (variant IN ('A', 'B', 'BEFORE', 'AFTER')),
	status_code INTEGER NOT NULL,
	body TEXT NOT NULL,
	body_hash TEXT NOT NULL,
	latency_ms INTEGER NOT NULL,
	bytes INTEGER NOT NULL,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	FOREIGN KEY (run_id) REFERENCES run(id) ON DELETE CASCADE,
	FOREIGN KEY (step_id) REFERENCES suite_step(id) ON DELETE CASCADE
);
INSERT INTO snapshot_new SELECT id, run_id, step_id, variant, status_code, body, body_hash, latency_ms, bytes, created_at FROM snapshot;
DROP TABLE snapshot;
ALTER TABLE snapshot_new RENAME TO snapshot;
CREATE INDEX IF NOT EXISTS idx_snapshot_run_id ON snapshot(run_id);
CREATE INDEX IF NOT EXISTS idx_snapshot_step_id ON snapshot(step_id);

-- +goose Down
-- Fails on the status CHECK if any run is FAILED; resolve those rows first.
CREATE TEMP TABLE migration_003_guard (foreign_keys_must_be_off INTEGER CHECK (foreign_keys_must_be_off = 0));
INSERT INTO migration_003_guard SELECT foreign_keys FROM pragma_foreign_keys;
DROP TABLE migration_003_guard;

CREATE TABLE run_old (
	id TEXT PRIMARY KEY,
	suite_id TEXT NOT NULL,
	mode TEXT NOT NULL CHECK (mode IN ('DUAL', 'SINGLE')),
	status TEXT NOT NULL CHECK (status IN ('RUNNING', 'WAITING_USER', 'COMPLETED')),
	base_a TEXT,
	base_b TEXT,
	base_single TEXT,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	FOREIGN KEY (suite_id) REFERENCES suite(id) ON DELETE CASCADE
);
INSERT INTO run_old (id, suite_id, mode, status, base_a, base_b, base_single, created_at)
	SELECT id, suite_id, mode, status, base_a, base_b, base_single, created_at FROM run;
DROP TABLE run;
ALTER TABLE run_old RENAME TO run;
CREATE INDEX IF NOT EXISTS idx_run_suite_id ON run(suite_id);
