package httpapi

import (
	"context"
	"database/sql"
	"net/http"
	"testing"
	"time"

	"shadow_api/internal/model"
	"shadow_api/internal/repository/sqlrepo"
	"shadow_api/internal/testutil"
)

// newDeleteFlow returns a flow backed by a database the test can query
// directly. foreignKeys toggles SQLite's ON DELETE CASCADE.
func newDeleteFlow(t *testing.T, foreignKeys bool) (runFlow, *sql.DB) {
	t.Helper()
	db := testutil.OpenSQLite(t)
	if err := testutil.MigrateSQLite(t, db, 0, 0); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if foreignKeys {
		if _, err := db.Exec("PRAGMA foreign_keys = ON"); err != nil {
			t.Fatalf("enable foreign keys: %v", err)
		}
	}
	return runFlow{t: t, h: newTestHandlerWithRepo(sqlrepo.New(db, "sqlite"))}, db
}

// suiteRows counts the rows that belong to a suite in every table.
func suiteRows(t *testing.T, db *sql.DB, suiteID string) map[string]int {
	t.Helper()
	queries := map[string]string{
		"suite":      "SELECT COUNT(*) FROM suite WHERE id = ?",
		"suite_step": "SELECT COUNT(*) FROM suite_step WHERE suite_id = ?",
		"run":        "SELECT COUNT(*) FROM run WHERE suite_id = ?",
		"snapshot":   "SELECT COUNT(*) FROM snapshot WHERE step_id IN (SELECT id FROM suite_step WHERE suite_id = ?) OR run_id IN (SELECT id FROM run WHERE suite_id = ?)",
		"diff":       "SELECT COUNT(*) FROM diff WHERE step_id IN (SELECT id FROM suite_step WHERE suite_id = ?) OR run_id IN (SELECT id FROM run WHERE suite_id = ?)",
	}
	counts := map[string]int{}
	for table, q := range queries {
		args := []any{suiteID}
		if table == "snapshot" || table == "diff" {
			args = append(args, suiteID)
		}
		var n int
		if err := db.QueryRow(q, args...).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		counts[table] = n
	}
	return counts
}

func TestDeleteSuiteRemovesEverything(t *testing.T) {
	for _, fk := range []bool{false, true} {
		name := "foreign keys off"
		if fk {
			name = "foreign keys on"
		}
		t.Run(name, func(t *testing.T) {
			f, db := newDeleteFlow(t, fk)
			upstream := jsonUpstream(t)

			doomed := f.suiteWithStep()
			kept := f.suiteWithStep()
			dual := map[string]any{"base_a": upstream, "base_b": upstream}
			dual["suite_id"] = doomed
			doomedRun := f.decodeRun(f.do(http.MethodPost, "/runs/dual", dual), http.StatusCreated)
			f.decodeRun(f.do(http.MethodPost, "/runs/single/start", map[string]any{"suite_id": doomed, "base": upstream}), http.StatusCreated)
			dual["suite_id"] = kept
			keptRun := f.decodeRun(f.do(http.MethodPost, "/runs/dual", dual), http.StatusCreated)

			before := suiteRows(t, db, doomed)
			if before["run"] != 2 || before["snapshot"] != 3 || before["diff"] != 1 {
				t.Fatalf("unexpected setup: %v", before)
			}
			keptBefore := suiteRows(t, db, kept)

			if w := f.do(http.MethodDelete, "/suites/"+doomed, nil); w.Code != http.StatusNoContent || w.Body.Len() != 0 {
				t.Fatalf("expected 204 with no body, got %d: %s", w.Code, w.Body.String())
			}

			for table, n := range suiteRows(t, db, doomed) {
				if n != 0 {
					t.Errorf("%s: %d rows left for the deleted suite", table, n)
				}
			}
			for table, n := range suiteRows(t, db, kept) {
				if n != keptBefore[table] {
					t.Errorf("%s: other suite went from %d to %d rows", table, keptBefore[table], n)
				}
			}

			if w := f.do(http.MethodGet, "/suites/"+doomed, nil); w.Code != http.StatusNotFound {
				t.Errorf("GET deleted suite: expected 404, got %d", w.Code)
			}
			if w := f.do(http.MethodGet, "/runs/"+doomedRun.ID, nil); w.Code != http.StatusNotFound {
				t.Errorf("GET run of deleted suite: expected 404, got %d", w.Code)
			}
			if w := f.do(http.MethodGet, "/runs/"+keptRun.ID+"/diffs", nil); w.Code != http.StatusOK {
				t.Errorf("GET diffs of other suite: expected 200, got %d", w.Code)
			}
			if w := f.do(http.MethodDelete, "/suites/"+doomed, nil); w.Code != http.StatusNotFound {
				t.Errorf("second delete: expected 404, got %d", w.Code)
			}
		})
	}
}

func TestDeleteSuiteNotFound(t *testing.T) {
	f := runFlow{t: t, h: newTestHandler(t)}
	w := f.do(http.MethodDelete, "/suites/does-not-exist", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
	if msg := assertJSONError(t, w); msg != "suite not found" {
		t.Fatalf("unexpected error message %q", msg)
	}
}

func TestDeleteSuiteWithRunningRunConflicts(t *testing.T) {
	db := testutil.OpenSQLite(t)
	if err := testutil.MigrateSQLite(t, db, 0, 0); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	repo := sqlrepo.New(db, "sqlite")
	f := runFlow{t: t, h: newTestHandlerWithRepo(repo)}

	suiteID := f.suiteWithStep()
	base := "http://example.test"
	if err := repo.CreateRun(context.Background(), &model.Run{
		ID: "running-run", SuiteID: suiteID, Mode: "SINGLE", Status: "RUNNING", BaseSingle: &base, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("create run: %v", err)
	}
	before := suiteRows(t, db, suiteID)

	w := f.do(http.MethodDelete, "/suites/"+suiteID, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", w.Code, w.Body.String())
	}
	if msg := assertJSONError(t, w); msg != "suite has a run in progress" {
		t.Fatalf("unexpected error message %q", msg)
	}
	after := suiteRows(t, db, suiteID)
	for table, n := range after {
		if n != before[table] {
			t.Errorf("%s: went from %d to %d rows after a refused delete", table, before[table], n)
		}
	}
}
