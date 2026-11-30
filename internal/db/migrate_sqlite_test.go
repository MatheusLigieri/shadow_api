package db_test

import (
	"database/sql"
	"strings"
	"testing"

	"shadow_api/internal/testutil"
)

// legacyInitSchema is 001_init.sql as first committed (aa7160c), before its
// CHECK constraints were added. Databases created then never got them.
const legacyInitSchema = `
CREATE TABLE suite (id TEXT PRIMARY KEY, name TEXT NOT NULL);
CREATE TABLE suite_step (
	id TEXT PRIMARY KEY, suite_id TEXT NOT NULL, position INTEGER NOT NULL,
	method TEXT NOT NULL, path TEXT NOT NULL, headers_json TEXT NOT NULL,
	body_text TEXT NOT NULL, extractors_json TEXT,
	FOREIGN KEY (suite_id) REFERENCES suite(id) ON DELETE CASCADE
);
CREATE TABLE run (
	id TEXT PRIMARY KEY, suite_id TEXT NOT NULL, mode TEXT NOT NULL, status TEXT NOT NULL,
	base_a TEXT, base_b TEXT, base_single TEXT,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	FOREIGN KEY (suite_id) REFERENCES suite(id) ON DELETE CASCADE
);
CREATE TABLE snapshot (
	id TEXT PRIMARY KEY, run_id TEXT NOT NULL, step_id TEXT NOT NULL, variant TEXT NOT NULL,
	status_code INTEGER NOT NULL, body TEXT NOT NULL, body_hash TEXT NOT NULL,
	latency_ms INTEGER NOT NULL, bytes INTEGER NOT NULL,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	FOREIGN KEY (run_id) REFERENCES run(id) ON DELETE CASCADE,
	FOREIGN KEY (step_id) REFERENCES suite_step(id) ON DELETE CASCADE
);
CREATE TABLE diff (
	id TEXT PRIMARY KEY, run_id TEXT NOT NULL, step_id TEXT NOT NULL, passed BOOLEAN NOT NULL,
	diff_json TEXT NOT NULL, summary TEXT NOT NULL,
	FOREIGN KEY (run_id) REFERENCES run(id) ON DELETE CASCADE,
	FOREIGN KEY (step_id) REFERENCES suite_step(id) ON DELETE CASCADE
);
CREATE INDEX idx_run_suite_id ON run(suite_id);
CREATE INDEX idx_snapshot_run_id ON snapshot(run_id);
CREATE INDEX idx_snapshot_step_id ON snapshot(step_id);
`

const seedData = `
INSERT INTO suite VALUES ('s1', 'suite');
INSERT INTO suite_step VALUES ('st1', 's1', 1, 'GET', '/x', '{}', '', NULL);
INSERT INTO run (id, suite_id, mode, status, base_a, base_b) VALUES ('r1', 's1', 'DUAL', 'COMPLETED', 'http://a', 'http://b');
INSERT INTO snapshot (id, run_id, step_id, variant, status_code, body, body_hash, latency_ms, bytes)
	VALUES ('sn1', 'r1', 'st1', 'A', 200, '{}', 'h', 1, 2);
INSERT INTO diff (id, run_id, step_id, passed, diff_json, summary) VALUES ('d1', 'r1', 'st1', 1, '[]', 'no changes');
`

func mustExec(t *testing.T, db *sql.DB, q string) {
	t.Helper()
	if _, err := db.Exec(q); err != nil {
		t.Fatalf("exec: %v", err)
	}
}

func count(t *testing.T, db *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func TestSQLiteMigrationsAllowFailedRunWithErrorMessage(t *testing.T) {
	db := testutil.OpenSQLite(t)
	if err := testutil.MigrateSQLite(t, db, 0, 0); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	mustExec(t, db, `INSERT INTO suite VALUES ('s1', 'suite')`)

	if _, err := db.Exec(`INSERT INTO run (id, suite_id, mode, status, error_message)
		VALUES ('r1', 's1', 'DUAL', 'FAILED', 'connection refused')`); err != nil {
		t.Fatalf("FAILED run with error_message should be accepted: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO run (id, suite_id, mode, status) VALUES ('r2', 's1', 'DUAL', 'BOGUS')`); err == nil {
		t.Fatal("unknown run status should be rejected")
	}
}

func TestSQLiteMigration003AddsConstraintsToLegacySchemaKeepingData(t *testing.T) {
	db := testutil.OpenSQLite(t)
	mustExec(t, db, legacyInitSchema)
	if err := testutil.MigrateSQLite(t, db, 2, 2); err != nil {
		t.Fatalf("migrate 002: %v", err)
	}
	mustExec(t, db, seedData)

	if err := testutil.MigrateSQLite(t, db, 3, 3); err != nil {
		t.Fatalf("migrate 003: %v", err)
	}

	for table, want := range map[string]int{"suite": 1, "suite_step": 1, "run": 1, "snapshot": 1, "diff": 1} {
		if got := count(t, db, table); got != want {
			t.Fatalf("%s: expected %d rows after migration, got %d", table, want, got)
		}
	}
	if _, err := db.Exec(`INSERT INTO run (id, suite_id, mode, status) VALUES ('r2', 's1', 'TRIPLE', 'RUNNING')`); err == nil {
		t.Fatal("unknown run mode should be rejected after 003")
	}
	if _, err := db.Exec(`INSERT INTO snapshot (id, run_id, step_id, variant, status_code, body, body_hash, latency_ms, bytes)
		VALUES ('sn2', 'r1', 'st1', 'C', 200, '', 'h', 1, 0)`); err == nil {
		t.Fatal("unknown snapshot variant should be rejected after 003")
	}

	// Foreign keys from snapshot and diff must still point at the rebuilt tables.
	mustExec(t, db, "PRAGMA foreign_keys = ON")
	rows, err := db.Query("PRAGMA foreign_key_check")
	if err != nil {
		t.Fatalf("foreign_key_check: %v", err)
	}
	if rows.Next() {
		t.Fatal("foreign_key_check reported violations after 003")
	}
	rows.Close()
	mustExec(t, db, "DELETE FROM run WHERE id = 'r1'")
	if got := count(t, db, "snapshot") + count(t, db, "diff"); got != 0 {
		t.Fatalf("deleting a run should still cascade to snapshot and diff, %d rows left", got)
	}
}

func TestSQLiteMigration003RefusesToRunWithForeignKeysOn(t *testing.T) {
	db := testutil.OpenSQLite(t)
	if err := testutil.MigrateSQLite(t, db, 1, 2); err != nil {
		t.Fatalf("migrate 001-002: %v", err)
	}
	mustExec(t, db, seedData)
	mustExec(t, db, "PRAGMA foreign_keys = ON")

	err := testutil.MigrateSQLite(t, db, 3, 3)
	if err == nil || !strings.Contains(err.Error(), "foreign_keys_must_be_off") {
		t.Fatalf("expected 003 to refuse with foreign keys on, got %v", err)
	}
	if got := count(t, db, "snapshot") + count(t, db, "diff"); got != 2 {
		t.Fatalf("a refused migration must not delete data, %d snapshot+diff rows left", got)
	}
}
