// Package testutil holds helpers shared by tests. It is not used by the API.
package testutil

import (
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// OpenSQLite opens an in-memory SQLite database limited to one connection,
// since every new connection to ":memory:" would be a separate, empty database.
func OpenSQLite(t testing.TB) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// MigrateSQLite applies the Up section of each migrations/sqlite file whose
// version is in [from, to], in order and each in its own transaction, the way
// goose does. A to of 0 means "through the latest migration".
func MigrateSQLite(t testing.TB, db *sql.DB, from, to int) error {
	t.Helper()
	for _, m := range sqliteMigrations(t) {
		if m.version < from || (to > 0 && m.version > to) {
			continue
		}
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(m.up); err != nil {
			_ = tx.Rollback()
			return &MigrationError{File: m.name, Err: err}
		}
		if err := tx.Commit(); err != nil {
			return &MigrationError{File: m.name, Err: err}
		}
	}
	return nil
}

// MigrationError says which migration file failed.
type MigrationError struct {
	File string
	Err  error
}

func (e *MigrationError) Error() string { return e.File + ": " + e.Err.Error() }
func (e *MigrationError) Unwrap() error { return e.Err }

type migration struct {
	version int
	name    string
	up      string
}

func sqliteMigrations(t testing.TB) []migration {
	t.Helper()
	_, here, _, _ := runtime.Caller(0)
	dir := filepath.Join(filepath.Dir(here), "..", "..", "migrations", "sqlite")
	files, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no sqlite migrations found in %s: %v", dir, err)
	}
	sort.Strings(files)

	out := make([]migration, 0, len(files))
	for _, f := range files {
		name := filepath.Base(f)
		version, err := strconv.Atoi(strings.SplitN(name, "_", 2)[0])
		if err != nil {
			t.Fatalf("migration %s has no numeric version prefix", name)
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		out = append(out, migration{version: version, name: name, up: upSection(t, name, string(raw))})
	}
	return out
}

func upSection(t testing.TB, name, src string) string {
	t.Helper()
	const upMarker, downMarker = "-- +goose Up", "-- +goose Down"
	start := strings.Index(src, upMarker)
	end := strings.Index(src, downMarker)
	if start < 0 || end < start {
		t.Fatalf("%s: missing %q / %q markers", name, upMarker, downMarker)
	}
	if strings.Contains(src, "+goose NO TRANSACTION") || strings.Contains(src, "+goose StatementBegin") {
		t.Fatalf("%s: goose annotation not supported by this test helper", name)
	}
	return src[start+len(upMarker) : end]
}
